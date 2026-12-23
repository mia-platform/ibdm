// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// StartSyncProcess implements [source.SyncableSource]. For every active product the service
// account can read, or for those listed in P4SAMD_PROJECT_IDS, it emits the product, its software
// items, the items of its active version and the relationships between them.
//
// A failure does not stop the sync: what could not be read is logged, the rest is emitted, and the
// failures are returned together, wrapped in [ErrP4SaMDSource], when every product has been read.
// Failing to list the products stops the sync at once. A cancelled sync stops and returns, in the
// same way, the failures met before the cancellation, or nil when there are none: the cancellation
// itself is not a failure.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	types := knownTypes(log, typesToSync)
	if len(types) == 0 {
		log.Debug("no known types requested, nothing to do")
		return nil
	}

	projectIDs := s.config.ProjectIDs
	listed := len(projectIDs) == 0
	if listed {
		var err error
		projectIDs, err = s.client.listProjectIDs(ctx)
		if ctx.Err() != nil {
			// An interrupted request can fail in other ways than with the cancellation.
			return handleErr(ctx.Err())
		}
		if err != nil {
			return handleErr(fmt.Errorf("listing the products: %w", err))
		}
		if len(projectIDs) == 0 {
			log.Warn("the service account can read no product, nothing to sync")
		}
	}

	var errs []error
	for _, id := range projectIDs {
		run := &productSync{
			client:    s.client,
			testScope: s.config.TestScope,
			types:     types,
			emitData:  sendTo(results),
			product:   productContext{publicURL: s.config.PublicURL},
			inventory: newInventory(),
			listed:    listed,
		}
		run.sync(ctx, id)
		for _, err := range run.errs {
			errs = append(errs, fmt.Errorf("product %s: %w", id, err))
		}
		if ctx.Err() != nil {
			break
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrP4SaMDSource, errors.Join(errs...))
	}
	return nil
}

// knownTypes returns the requested data types that the source emits.
func knownTypes(log logger.Logger, requested map[string]source.MappingExtras) map[string]struct{} {
	types := make(map[string]struct{}, len(requested))
	for dataType := range requested {
		if _, known := dataTypes[dataType]; !known {
			log.Debug("skipping unknown data type", "type", dataType)
			continue
		}
		types[dataType] = struct{}{}
	}
	return types
}

// productSync syncs one product. It reads everything the requested types need before emitting
// anything, because a relationship is emitted only when both its ends were read.
type productSync struct {
	client    *client
	testScope string
	types     map[string]struct{}
	// emitData passes on what the sync emits.
	emitData emitFunc
	// testLinksOnly leaves out the trace links that do not have a test case at one end.
	testLinksOnly bool
	// listed reports that P4SaMD returned the product, rather than the configuration naming it.
	listed bool

	product   productContext
	inventory *inventory
	// readAt is when the reading started. The items carry it, so that a change notified while the
	// sync runs is never older than what the sync read.
	readAt time.Time

	requirements    []requirement
	risks           []risk
	controlMeasures []controlMeasure
	testCases       []testCaseRow
	softwareItems   []softwareItem
	findings        []finding
	sboms           []owned[sbomScan]
	documents       []generatedDocument
	designFiles     []owned[designFile]
	links           []traceabilityLink

	// mu guards errs, which concurrent reads append to.
	mu   sync.Mutex
	errs []error
}

// owned is something read through the software item it belongs to.
type owned[T any] struct {
	owner softwareItem
	item  T
}

// sync reads and emits the product with id. The failures are left in errs.
func (p *productSync) sync(ctx context.Context, id string) {
	log := logger.FromContext(ctx).WithName(loggerName)
	p.readAt = timeSource()
	p.product.project.ID = id

	current, err := p.client.getProject(ctx, id)
	if p.listed && isNotFound(err) {
		log.Debug("the product was deleted after it was listed", "product", id)
		return
	}
	if err != nil {
		p.fail(ctx, "the product", err)
		return
	}
	p.product.project = current

	if current.ActiveVersion == nil {
		log.Warn("the product has no active version, only the product itself is synced", "product", id)
	} else {
		p.product.version = *current.ActiveVersion
		p.read(ctx)
		p.indexItems()
	}

	if err := p.emit(ctx); err != nil {
		p.fail(ctx, "the items to emit", err)
	}
}

// fail logs and records that part of the product could not be synced. A sync interrupted by a
// shutdown has not failed.
func (p *productSync) fail(ctx context.Context, part string, err error) {
	if ctx.Err() != nil {
		return
	}
	logger.FromContext(ctx).WithName(loggerName).Error("error syncing "+part, "product", p.productID(), "error", err.Error())

	p.mu.Lock()
	defer p.mu.Unlock()
	p.errs = append(p.errs, fmt.Errorf("syncing %s: %w", part, err))
}

// productID returns the id of the product.
func (p *productSync) productID() string {
	return p.product.project.ID
}

// wants reports whether any of dataTypes is requested.
func (p *productSync) wants(dataTypes ...string) bool {
	for _, dataType := range dataTypes {
		if _, wanted := p.types[dataType]; wanted {
			return true
		}
	}
	return false
}

// read fetches what the requested types need, first the lists of the version and then the details
// that are read item by item. The client bounds the requests in flight.
func (p *productSync) read(ctx context.Context) {
	projectID, versionID := p.productID(), p.product.version.ID
	tests := p.testScope != testScopeNone && p.wants(testCaseType, traceLinkType)
	// The scope of the test cases depends on what they trace to.
	scopeItems := tests && p.testScope == testScopeLinked

	var lists sync.WaitGroup
	if scopeItems || p.wants(requirementType, requirementParentType, traceLinkType) {
		lists.Go(func() {
			p.requirements = readList(ctx, p, "the requirements", func() ([]requirement, error) {
				return p.client.listRequirements(ctx, projectID, versionID)
			})
		})
	}
	if scopeItems || p.wants(riskType, controlMeasureType, traceLinkType) {
		lists.Go(func() {
			p.risks = readList(ctx, p, "the risks", func() ([]risk, error) {
				return p.client.listRisks(ctx, projectID, versionID)
			})
		})
	}
	if scopeItems || p.wants(controlMeasureType, traceLinkType) {
		lists.Go(func() {
			p.controlMeasures = readList(ctx, p, "the control measures", func() ([]controlMeasure, error) {
				return p.client.listControlMeasures(ctx, projectID, versionID)
			})
		})
	}
	if tests {
		lists.Go(func() {
			p.testCases = readList(ctx, p, "the test cases", func() ([]testCaseRow, error) {
				return p.client.listTestCases(ctx, projectID, versionID)
			})
		})
	}
	if p.wants(softwareItemType, findingType, sbomType, documentType, traceLinkType) {
		lists.Go(func() {
			p.softwareItems = readList(ctx, p, "the software items", func() ([]softwareItem, error) {
				return p.client.listSoftwareItems(ctx, projectID)
			})
		})
	}
	if p.wants(findingType, traceLinkType) {
		lists.Go(func() {
			p.findings = readList(ctx, p, "the vulnerability findings", func() ([]finding, error) {
				return p.client.listFindings(ctx, projectID, versionID)
			})
		})
	}
	if p.wants(documentType) {
		lists.Go(func() {
			p.documents = readList(ctx, p, "the generated documents", func() ([]generatedDocument, error) {
				return p.client.listGeneratedDocuments(ctx, projectID, versionID)
			})
		})
	}
	if p.wants(traceLinkType) {
		lists.Go(func() {
			p.links = readList(ctx, p, "the trace links", func() ([]traceabilityLink, error) {
				return p.client.listLinks(ctx, projectID, versionID)
			})
		})
	}
	lists.Wait()

	p.readDetails(ctx)
}

// readDetails fetches what P4SaMD returns only item by item.
func (p *productSync) readDetails(ctx context.Context) {
	projectID, versionID := p.productID(), p.product.version.ID

	if p.wants(riskType) {
		p.risks = readEach(ctx, p, "a risk", p.risks, func(listed risk) ([]risk, error) {
			detail, err := p.client.getRisk(ctx, projectID, listed.ID)
			return []risk{detail.item}, err
		})
	}
	if p.wants(sbomType) {
		p.sboms = readEach(ctx, p, "the SBOMs of a software item", scannableItems(p.softwareItems), func(owner softwareItem) ([]owned[sbomScan], error) {
			scans, err := p.client.listSboms(ctx, projectID, versionID, owner.ID)
			return ownedBy(owner, scans), err
		})
	}
	if p.wants(documentType) {
		p.designFiles = readEach(ctx, p, "the design files of a software item", itemsWithDesignFiles(p.softwareItems), func(owner softwareItem) ([]owned[designFile], error) {
			files, err := p.client.listDesignFiles(ctx, projectID, owner.ID)
			return ownedBy(owner, files), err
		})
	}
}

// readList returns the result of read, or nothing when it fails: the failure is recorded in p.
func readList[T any](ctx context.Context, p *productSync, part string, read func() ([]T, error)) []T {
	items, err := read()
	if err != nil {
		p.fail(ctx, part, err)
		return nil
	}
	return items
}

// readEach calls read for every input at once and returns the results in the order of the inputs.
// An input that is no longer in P4SaMD has no result, and one that fails is recorded in p.
func readEach[In, Out any](ctx context.Context, p *productSync, part string, inputs []In, read func(In) ([]Out, error)) []Out {
	results := make([][]Out, len(inputs))
	var reads sync.WaitGroup
	for i, input := range inputs {
		reads.Go(func() {
			result, err := read(input)
			switch {
			case err == nil:
				results[i] = result
			case !isNotFound(err):
				p.fail(ctx, part, err)
			}
		})
	}
	reads.Wait()

	out := make([]Out, 0, len(inputs))
	for _, result := range results {
		out = append(out, result...)
	}
	return out
}

// ownedBy binds every item to the software item it was read through.
func ownedBy[T any](owner softwareItem, items []T) []owned[T] {
	bound := make([]owned[T], 0, len(items))
	for _, item := range items {
		bound = append(bound, owned[T]{owner: owner, item: item})
	}
	return bound
}

// scannableItems returns the software items that can have an SBOM of their own: a SOUP is a
// component of the SBOM of another item.
func scannableItems(items []softwareItem) []softwareItem {
	scannable := make([]softwareItem, 0, len(items))
	for _, item := range items {
		if item.ItemType != soupItemType {
			scannable = append(scannable, item)
		}
	}
	return scannable
}

// itemsWithDesignFiles returns the software items that have design files.
func itemsWithDesignFiles(items []softwareItem) []softwareItem {
	withFiles := make([]softwareItem, 0, len(items))
	for _, item := range items {
		if item.DesignFileCount > 0 {
			withFiles = append(withFiles, item)
		}
	}
	return withFiles
}

// indexItems fills the inventory, and leaves in the lists only the control measures and the test
// cases that are in scope.
func (p *productSync) indexItems() {
	index := p.inventory

	for _, item := range p.requirements {
		index.add(kindRequirement, item.ID)
	}
	for _, item := range p.requirements {
		// The parent can be a section, which is not an item of the Catalog.
		if item.ParentID != nil && index.has(itemRef{kind: kindRequirement, id: *item.ParentID}) {
			index.parents[item.ID] = *item.ParentID
		}
	}
	for _, item := range p.risks {
		index.add(kindRisk, item.ID)
	}

	// P4SaMD still lists the control measures of the deleted risks.
	controlMeasures := make([]controlMeasure, 0, len(p.controlMeasures))
	for _, item := range p.controlMeasures {
		if index.has(itemRef{kind: kindRisk, id: item.RiskID}) {
			controlMeasures = append(controlMeasures, item)
			index.add(kindControlMeasure, item.ID)
		}
	}
	p.controlMeasures = controlMeasures

	for _, item := range p.softwareItems {
		index.add(kindSoftwareItem, item.ID)
		if item.ItemType == soupItemType {
			index.soups[item.ID] = struct{}{}
		}
	}
	for _, item := range p.findings {
		index.add(kindFinding, item.ID)
		index.scanned[item.ID] = item.SoftwareItemID
	}

	testCases := make([]testCaseRow, 0, len(p.testCases))
	for _, item := range p.testCases {
		if p.testScope == testScopeAll || p.tracesToItem(item) {
			testCases = append(testCases, item)
			index.add(kindTestCase, item.ID)
		}
	}
	p.testCases = testCases
}

// tracesToItem reports whether a test case has a link to a synced requirement, risk or control
// measure. Unit tests link to the software item they belong to, so that link alone would select
// them all.
func (p *productSync) tracesToItem(test testCaseRow) bool {
	for _, link := range test.Links {
		switch kind := linkItemKinds[link.TargetType]; kind {
		case kindRequirement, kindRisk, kindControlMeasure:
			if p.inventory.has(itemRef{kind: kind, id: link.TargetID}) {
				return true
			}
		default:
		}
	}
	return false
}
