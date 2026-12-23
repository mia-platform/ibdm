// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

var (
	// entityItemTypes maps the entity types of the events to the data type of their item.
	entityItemTypes = map[string]string{
		entityProject:        productType,
		entityRequirement:    requirementType,
		entityRisk:           riskType,
		entityControlMeasure: controlMeasureType,
		entityTest:           testCaseType,
		entitySoftwareItem:   softwareItemType,
		entityFinding:        findingType,
		entitySbom:           sbomType,
		entityDocument:       documentType,
		entityDesignFile:     documentType,
	}

	// projectEntities holds the entity types that are synced whatever their version is.
	projectEntities = []string{entityProject, entityVersion, entitySoftwareItem, entityDesignFile}
)

// changeRun applies one batch of changes of a product.
type changeRun struct {
	*itemReader

	emitData emitFunc
	wants    func(dataTypes ...string) bool
	product  productContext
	changes  changeSet
	// relinked holds the test cases whose trace links changed, when their scope depends on them.
	relinked map[string]struct{}
	startAt  time.Time
}

// applyChanges reads what changed in a product and emits it. What cannot be read is logged and left
// to the next sync: nothing is deleted because of a failure.
func (w *webhookStream) applyChanges(ctx context.Context, queue *productQueue, changes changeSet) {
	run := &changeRun{
		itemReader: &itemReader{client: w.client, testScope: w.config.TestScope, projectID: queue.productID},
		emitData:   w.emitChange(queue),
		wants:      w.wants,
		changes:    changes,
		relinked:   make(map[string]struct{}),
		startAt:    timeSource(),
	}

	// The deletions need nothing from P4SaMD, so they go first.
	for deleted := range changes.deleted {
		if dataType, isItem := entityItemTypes[deleted.kind]; isItem {
			run.report(ctx, deleted, run.delete(ctx, dataType, itemIDValues(dataType, deleted.id)))
		}
	}

	current, readable := w.readProduct(ctx, queue.productID)
	if !readable {
		return
	}
	run.product = productContext{project: current, publicURL: w.config.PublicURL}
	hasVersionEvent := changes.hasChanged(entityVersion)
	if hasVersionEvent || changes.hasChanged(entityProject) {
		// The product holds the status of its active version.
		run.report(ctx, entity{kind: entityProject, id: queue.productID}, run.upsert(ctx, productType, run.product.productValues()))
	}
	if current.ActiveVersion == nil {
		logger.FromContext(ctx).WithName(loggerName).Warn("the product has no active version, only the product itself is synced", "product", queue.productID)
		return
	}
	run.product.version = *current.ActiveVersion
	run.versionID = current.ActiveVersion.ID

	if queue.versionChanged(*current.ActiveVersion, hasVersionEvent) {
		w.accept(ctx, queue.productID, work{resync: w.resyncOf([]string{entityProject, entityVersion})})
	}

	run.applyItems(ctx)
	run.applyLinks(ctx)
}

// versionChanged records the active version of the product and reports whether its items must be
// read again: they belong to the version, and carry its name. What changed while ibdm did not run is
// unknown, so the first event on a version always counts.
func (q *productQueue) versionChanged(current projectVersion, hasVersionEvent bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	previous := q.version
	q.version = &current
	changed := hasVersionEvent && !q.versionRead ||
		previous != nil && (previous.ID != current.ID || previous.Name != current.Name)
	q.versionRead = q.versionRead || changed
	return changed
}

// report logs that a change could not be applied. A change interrupted by the shutdown deadline is
// reported by the pipeline.
func (r *changeRun) report(ctx context.Context, changed entity, err error) {
	if err == nil || ctx.Err() != nil {
		return
	}
	logger.FromContext(ctx).WithName(loggerName).Error("error applying a change, it is left to the next sync",
		"product", r.projectID, "entity", changed.kind, "id", changed.id, "error", err.Error())
}

// upsert emits the creation or the update of an item or of a relationship.
func (r *changeRun) upsert(ctx context.Context, dataType string, values map[string]any) error {
	return r.emit(ctx, source.DataOperationUpsert, dataType, values)
}

// delete emits the deletion of an item or of a relationship. The values hold only its ids.
func (r *changeRun) delete(ctx context.Context, dataType string, values map[string]any) error {
	return r.emit(ctx, source.DataOperationDelete, dataType, values)
}

// emit sends one item or relationship when its type is requested.
func (r *changeRun) emit(ctx context.Context, operation source.DataOperation, dataType string, values map[string]any) error {
	if !r.wants(dataType) {
		return nil
	}
	generic, err := genericValues(values)
	if err != nil {
		return err
	}
	return r.emitData(ctx, source.Data{Type: dataType, Operation: operation, Values: generic, Time: r.startAt})
}

// itemIDValues returns the values that identify the item of dataType with id.
func itemIDValues(dataType, id string) map[string]any {
	return map[string]any{itemKeys[dataType]: map[string]any{keyID: id}}
}

// applyItems reads and emits the items that changed.
func (r *changeRun) applyItems(ctx context.Context) {
	for link := range r.changes.links {
		r.relink(link)
	}
	for deleted, versionID := range r.changes.deleted {
		if deleted.kind == entityRisk {
			r.report(ctx, deleted, r.deleteControlMeasures(ctx, deleted.id, versionID))
		}
	}

	var items sync.WaitGroup
	for changed, versionID := range r.changes.changed {
		if versionID != "" && versionID != r.versionID && !slices.Contains(projectEntities, changed.kind) {
			continue
		}
		items.Go(func() { r.report(ctx, changed, r.applyItem(ctx, changed)) })
	}
	items.Wait()
}

// relink adds the test case at an end of link, if any, to those to evaluate again: its scope can
// depend on the link.
func (r *changeRun) relink(link traceLink) {
	if r.testScope != testScopeLinked {
		return
	}
	for _, end := range []itemRef{link.source, link.target} {
		test := entity{kind: entityTest, id: end.id}
		if _, deleted := r.changes.deleted[test]; end.kind == kindTestCase && !deleted {
			r.relinked[end.id] = struct{}{}
			r.changes.changed[test] = ""
		}
	}
}

// deleteControlMeasures emits the deletion of the control measures of a deleted risk, and evaluates
// again the test cases linked to them: P4SaMD sends no event for either.
func (r *changeRun) deleteControlMeasures(ctx context.Context, riskID, versionID string) error {
	evaluateTests := r.testScope == testScopeLinked && r.wants(testCaseType, traceLinkType)
	if !r.wants(controlMeasureType) && !evaluateTests {
		return nil
	}
	if versionID == "" {
		versionID = r.versionID
	}

	items, err := r.client.listRiskControlMeasures(ctx, r.projectID, versionID, riskID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.RiskID != riskID {
			continue
		}
		if err := r.delete(ctx, controlMeasureType, itemIDValues(controlMeasureType, item.ID)); err != nil {
			return err
		}
		if !evaluateTests {
			continue
		}
		stored, err := r.links(ctx, itemRef{kind: kindControlMeasure, id: item.ID})
		if err != nil {
			return err
		}
		for _, candidate := range stored {
			if link, known := canonicalForm(candidate); known {
				r.relink(link)
			}
		}
	}
	return nil
}

// applyItem reads one entity and emits its item.
func (r *changeRun) applyItem(ctx context.Context, changed entity) error {
	id := changed.id
	switch changed.kind {
	case entityRequirement:
		return r.applyRequirement(ctx, id)
	case entityRisk:
		item, err := r.risk(ctx, id)
		return applyRead(ctx, r, riskType, id, item, err, r.product.riskValues)
	case entityControlMeasure:
		return r.applyControlMeasure(ctx, id)
	case entityTest:
		return r.applyTestCase(ctx, id)
	case entitySoftwareItem:
		return r.applySoftwareItem(ctx, id)
	case entityFinding:
		return r.applyFinding(ctx, id)
	case entitySbom:
		item, err := r.sbom(ctx, id)
		if err == nil && item == nil {
			// P4SaMD sends the event just before it completes the SBOM, and never deletes one.
			logger.FromContext(ctx).WithName(loggerName).Info("the SBOM is not the latest completed one, it is skipped", "product", r.projectID, "id", id)
			return nil
		}
		return applyRead(ctx, r, sbomType, id, item, err, func(sbom owned[sbomScan]) map[string]any {
			return r.product.sbomValues(sbom.item, sbom.owner)
		})
	case entityDocument:
		item, err := r.document(ctx, id)
		return applyRead(ctx, r, documentType, id, item, err, r.product.generatedDocumentValues)
	case entityDesignFile:
		item, err := r.designFile(ctx, id)
		if err == nil && item != nil {
			if err := r.applySoftwareItem(ctx, item.owner.ID); err != nil {
				return err
			}
		}
		return applyRead(ctx, r, documentType, id, item, err, func(file owned[designFile]) map[string]any {
			return r.product.designFileValues(file.item, file.owner)
		})
	default:
		return nil
	}
}

// applyRead emits the outcome of a read of [itemReader]: the item, its deletion when it is not in
// P4SaMD any more, or nothing when it is not synced.
func applyRead[T any](ctx context.Context, r *changeRun, dataType, id string, item *T, err error, valuesOf func(T) map[string]any) error {
	switch {
	case errors.Is(err, errNotSynced):
		return nil
	case err != nil:
		return err
	case item == nil:
		return r.delete(ctx, dataType, itemIDValues(dataType, id))
	default:
		return r.upsert(ctx, dataType, valuesOf(*item))
	}
}

// applyRequirement emits a requirement and the relationship with its parent.
func (r *changeRun) applyRequirement(ctx context.Context, id string) error {
	item, err := r.requirement(ctx, id)
	if err := applyRead(ctx, r, requirementType, id, item, err, r.product.requirementValues); err != nil {
		return err
	}
	if item == nil || !r.wants(requirementParentType) {
		return nil
	}

	hasParent := false
	if item.ParentID != nil {
		if hasParent, err = r.has(ctx, itemRef{kind: kindRequirement, id: *item.ParentID}); err != nil {
			return err
		}
	}
	if !hasParent {
		return r.delete(ctx, requirementParentType, itemIDValues(requirementType, id))
	}
	return r.upsert(ctx, requirementParentType, requirementParentValues(id, *item.ParentID))
}

// applyControlMeasure emits a control measure, part of its risk.
func (r *changeRun) applyControlMeasure(ctx context.Context, id string) error {
	if !r.wants(controlMeasureType) {
		return nil
	}
	item, err := r.controlMeasure(ctx, id)
	if err != nil {
		return err
	}
	var owner *risk
	if item != nil {
		if owner, err = r.risk(ctx, item.RiskID); err != nil {
			return err
		}
	}
	return applyRead(ctx, r, controlMeasureType, id, item, nil, func(item controlMeasure) map[string]any {
		return r.product.controlMeasureValues(item, *owner)
	})
}

// applyTestCase emits a test case. One that is out of scope is deleted only when its trace links
// changed: otherwise it was out of scope before, and was never written.
func (r *changeRun) applyTestCase(ctx context.Context, id string) error {
	item, err := r.testCase(ctx, id)
	if _, relinked := r.relinked[id]; relinked && errors.Is(err, errOutOfScope) {
		err = nil
	}
	return applyRead(ctx, r, testCaseType, id, item, err, func(item testCase) map[string]any {
		return r.product.testCaseValues(testCaseRow{testCase: item})
	})
}

// applySoftwareItem emits a software item, part of its parent or, at the root, of the product.
func (r *changeRun) applySoftwareItem(ctx context.Context, id string) error {
	item, err := r.softwareItem(ctx, id)
	container := r.product.productRef()
	if err == nil && item != nil && item.ParentID != nil {
		if container, err = r.softwareItemRef(ctx, *item.ParentID); err != nil {
			return err
		}
	}
	return applyRead(ctx, r, softwareItemType, id, item, err, func(item softwareItem) map[string]any {
		return r.product.softwareItemValues(item, container)
	})
}

// applyFinding emits a finding, with the software item it was found in.
func (r *changeRun) applyFinding(ctx context.Context, id string) error {
	item, err := r.finding(ctx, id)
	var container *itemRef
	if err == nil && item != nil {
		if container, err = r.softwareItemRef(ctx, item.SoftwareItemID); err != nil {
			return err
		}
	}
	return applyRead(ctx, r, findingType, id, item, err, func(item finding) map[string]any {
		return r.product.findingValues(item, container)
	})
}

// softwareItemRef returns the reference to the software item with id, nil when it is not in P4SaMD.
func (r *changeRun) softwareItemRef(ctx context.Context, id string) (*itemRef, error) {
	ref := itemRef{kind: kindSoftwareItem, id: id}
	if synced, err := r.has(ctx, ref); err != nil || !synced {
		return nil, err
	}
	return &ref, nil
}

// applyLinks emits the relationships of the trace links that changed, and of those whose
// relationship depends on an item that changed.
func (r *changeRun) applyLinks(ctx context.Context) {
	if !r.wants(traceLinkType) {
		return
	}

	links := maps.Clone(r.changes.links)
	for id := range r.relinked {
		// A test case that enters the scope brings all its links.
		r.addLinks(ctx, links, itemRef{kind: kindTestCase, id: id}, func(traceLink) bool { return true })
	}
	for changed, versionID := range r.changes.changed {
		if changed.kind == entitySoftwareItem {
			// A finding affects a SOUP, and is associated with any other software item.
			r.addLinks(ctx, links, itemRef{kind: kindSoftwareItem, id: changed.id}, func(link traceLink) bool {
				return len(link.variants()) > 1
			})
		}
		if changed.kind == entityRequirement && (versionID == "" || versionID == r.versionID) {
			// A link that repeats the parent is not written, and the parent can have changed.
			child := itemRef{kind: kindRequirement, id: changed.id}
			r.addLinks(ctx, links, child, func(link traceLink) bool {
				return link.linkType == linkSatisfies && link.source == child && link.target.kind == kindRequirement
			})
		}
	}

	var applied sync.WaitGroup
	for link := range links {
		applied.Go(func() {
			r.report(ctx, entity{kind: entityLink, id: link.source.id + " " + link.linkType + " " + link.target.id}, r.applyLink(ctx, link))
		})
	}
	applied.Wait()
}

// addLinks adds to links those of an item that selected accepts, when the item is synced.
func (r *changeRun) addLinks(ctx context.Context, links map[traceLink]struct{}, ref itemRef, selected func(traceLink) bool) {
	synced, err := r.has(ctx, ref)
	if err != nil || !synced {
		// The failure was reported with the item.
		return
	}
	stored, err := r.links(ctx, ref)
	if err != nil {
		r.report(ctx, entity{kind: linkItemTypes[ref.kind], id: ref.id}, err)
		return
	}
	for _, candidate := range stored {
		link, known := canonicalForm(candidate)
		if known && candidate.Origin != parentLinkOrigin && link.source.kind != "" && link.target.kind != "" && selected(link) {
			links[link] = struct{}{}
		}
	}
}

// applyLink emits the relationship of a trace link, given in its canonical form, when P4SaMD still
// has the link and both its ends are synced, or its deletion. The link is read again because P4SaMD
// can store the same fact twice: deleting one of the two leaves the other.
func (r *changeRun) applyLink(ctx context.Context, link traceLink) error {
	from := link.source
	if from.kind == kindSoftwareItem {
		// A software item can have thousands of links.
		from = link.target
	}
	stored, err := r.links(ctx, from)
	if err != nil {
		return err
	}

	stored = slices.DeleteFunc(slices.Clone(stored), func(candidate traceabilityLink) bool {
		canonical, known := canonicalForm(candidate)
		return !known || canonical != link
	})
	var resolved []traceLink
	if len(stored) > 0 {
		index := newInventory()
		for _, end := range []itemRef{link.source, link.target} {
			if err := r.addTo(ctx, index, end); err != nil {
				return err
			}
		}
		resolved, _ = index.resolveLinks(stored)
	}

	for _, variant := range link.variants() {
		if slices.Contains(resolved, variant) {
			if err := r.upsert(ctx, traceLinkType, traceLinkValues(variant)); err != nil {
				return err
			}
			continue
		}
		if err := r.delete(ctx, traceLinkType, traceLinkValues(variant)); err != nil {
			return err
		}
	}
	return nil
}
