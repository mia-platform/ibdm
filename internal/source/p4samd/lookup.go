// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/sync/errgroup"
)

var (
	// errNotSynced reports an item that is in P4SaMD but that the source does not sync, such as a
	// section or an item of another version.
	errNotSynced = errors.New("the item is not synced")
	// errOutOfScope reports a test case that P4SAMD_TEST_SCOPE leaves out.
	errOutOfScope = fmt.Errorf("%w: the test case is out of scope", errNotSynced)

	// linkItemTypes maps the kind of an item to its type in the trace links.
	linkItemTypes = map[itemKind]string{
		kindRequirement:    entityRequirement,
		kindRisk:           entityRisk,
		kindControlMeasure: entityControlMeasure,
		kindTestCase:       entityTest,
		kindSoftwareItem:   entitySoftwareItem,
		kindFinding:        entityFinding,
	}
)

// memo keeps the outcome of the reads of one batch, so that what several changes need is read once.
type memo[T any] struct {
	mu    sync.Mutex
	reads map[string]func() (T, error)
}

// get returns the outcome kept under key, or that of read when there is none. Concurrent calls for
// a key share one read.
func (m *memo[T]) get(key string, read func() (T, error)) (T, error) {
	m.mu.Lock()
	kept, found := m.reads[key]
	if !found {
		if m.reads == nil {
			m.reads = make(map[string]func() (T, error))
		}
		kept = sync.OnceValues(read)
		m.reads[key] = kept
	}
	m.mu.Unlock()
	return kept()
}

// itemReader reads single items of the active version of a product, as they would be synced. Its
// methods return nil for an item that is not in P4SaMD any more, and [errNotSynced] for one that
// exists but is not synced. An item that could not be read is neither: nothing can be said of it.
type itemReader struct {
	client    *client
	testScope string
	projectID string
	versionID string

	requirements memo[*requirement]
	risks        memo[*risk]
	testCases    memo[*testCase]
	items        memo[*softwareItem]
	itemLinks    memo[[]traceabilityLink]

	// P4SaMD returns the entities below only in lists. Each list is kept under an empty key.
	controlMeasures memo[map[string]controlMeasure]
	findings        memo[map[string]finding]
	documents       memo[map[string]generatedDocument]
	softwareItems   memo[[]softwareItem]
	sboms           memo[map[string]owned[sbomScan]]
	designFiles     memo[map[string]owned[designFile]]
}

// versionedItem returns the item of a read by id.
func versionedItem[T any](r *itemReader, found versioned[T], err error) (*T, error) {
	switch {
	case isNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	case found.versionID != r.versionID:
		return nil, errNotSynced
	default:
		return &found.item, nil
	}
}

// requirement returns the requirement with id.
func (r *itemReader) requirement(ctx context.Context, id string) (*requirement, error) {
	return r.requirements.get(id, func() (*requirement, error) {
		found, err := r.client.getRequirement(ctx, r.projectID, id)
		item, err := versionedItem(r, found, err)
		if item != nil && item.ItemType != requirementItemType {
			return nil, errNotSynced
		}
		return item, err
	})
}

// risk returns the risk with id.
func (r *itemReader) risk(ctx context.Context, id string) (*risk, error) {
	return r.risks.get(id, func() (*risk, error) {
		found, err := r.client.getRisk(ctx, r.projectID, id)
		return versionedItem(r, found, err)
	})
}

// controlMeasure returns the control measure with id. P4SaMD still lists those of a deleted risk.
func (r *itemReader) controlMeasure(ctx context.Context, id string) (*controlMeasure, error) {
	listed, err := r.controlMeasures.get("", func() (map[string]controlMeasure, error) {
		items, err := r.client.listControlMeasures(ctx, r.projectID, r.versionID)
		return byID(items, func(item controlMeasure) string { return item.ID }), err
	})
	item, err := listedItem(listed, id, err)
	if item == nil {
		return nil, err
	}
	if synced, err := isSynced(r.risk(ctx, item.RiskID)); err != nil || !synced {
		return nil, err
	}
	return item, nil
}

// testCase returns the test case with id.
func (r *itemReader) testCase(ctx context.Context, id string) (*testCase, error) {
	if r.testScope == testScopeNone {
		return nil, errOutOfScope
	}
	return r.testCases.get(id, func() (*testCase, error) {
		found, err := r.client.getTestCase(ctx, r.projectID, id)
		item, err := versionedItem(r, found, err)
		if item == nil || r.testScope == testScopeAll {
			return item, err
		}

		switch traces, err := r.tracesToItem(ctx, id); {
		case err != nil:
			return nil, err
		case !traces:
			return nil, errOutOfScope
		default:
			return item, nil
		}
	})
}

// tracesToItem reports whether the test case with id has a link to a synced requirement, risk or
// control measure, as [productSync.tracesToItem] does.
func (r *itemReader) tracesToItem(ctx context.Context, id string) (bool, error) {
	test := itemRef{kind: kindTestCase, id: id}
	links, err := r.links(ctx, test)
	if err != nil {
		return false, err
	}

	var failed error
	for _, link := range links {
		target := itemRef{kind: linkItemKinds[link.TargetType], id: link.TargetID}
		if target == test {
			target = itemRef{kind: linkItemKinds[link.ItemType], id: link.ItemID}
		}
		switch target.kind {
		case kindRequirement, kindRisk, kindControlMeasure:
			synced, err := r.has(ctx, target)
			if synced {
				return true, nil
			}
			failed = errors.Join(failed, err)
		default:
		}
	}
	return false, failed
}

// softwareItem returns the software item with id.
func (r *itemReader) softwareItem(ctx context.Context, id string) (*softwareItem, error) {
	return r.items.get(id, func() (*softwareItem, error) {
		item, err := r.client.getSoftwareItem(ctx, r.projectID, id)
		if isNotFound(err) {
			return nil, nil
		}
		return &item, err
	})
}

// finding returns the vulnerability finding with id. The list is read, and not the finding, because
// it tells which findings are of the active git ref.
func (r *itemReader) finding(ctx context.Context, id string) (*finding, error) {
	listed, err := r.findings.get("", func() (map[string]finding, error) {
		items, err := r.client.listFindings(ctx, r.projectID, r.versionID)
		return byID(items, finding.entityID), err
	})
	return listedItem(listed, id, err)
}

// document returns the generated document with id.
func (r *itemReader) document(ctx context.Context, id string) (*generatedDocument, error) {
	listed, err := r.documents.get("", func() (map[string]generatedDocument, error) {
		items, err := r.client.listGeneratedDocuments(ctx, r.projectID, r.versionID)
		return byID(items, generatedDocument.entityID), err
	})
	return listedItem(listed, id, err)
}

// sbom returns the SBOM with id. The events do not tell which software item it belongs to, so every
// one is read.
func (r *itemReader) sbom(ctx context.Context, id string) (*owned[sbomScan], error) {
	listed, err := r.sboms.get("", func() (map[string]owned[sbomScan], error) {
		return readOwned(ctx, r, scannableItems, func(owner softwareItem) ([]sbomScan, error) {
			return r.client.listSboms(ctx, r.projectID, r.versionID, owner.ID)
		}, func(item sbomScan) string { return item.ID })
	})
	return listedItem(listed, id, err)
}

// designFile returns the design file with id, found as [itemReader.sbom] does.
func (r *itemReader) designFile(ctx context.Context, id string) (*owned[designFile], error) {
	listed, err := r.designFiles.get("", func() (map[string]owned[designFile], error) {
		return readOwned(ctx, r, itemsWithDesignFiles, func(owner softwareItem) ([]designFile, error) {
			return r.client.listDesignFiles(ctx, r.projectID, owner.ID)
		}, func(item designFile) string { return item.ID })
	})
	return listedItem(listed, id, err)
}

// readOwned reads the entities of every software item that owners selects. One failed read fails
// them all: an entity that is missing could be among those not read.
func readOwned[T any](ctx context.Context, r *itemReader, owners func([]softwareItem) []softwareItem, read func(softwareItem) ([]T, error), idOf func(T) string) (map[string]owned[T], error) {
	items, err := r.softwareItems.get("", func() ([]softwareItem, error) {
		return r.client.listSoftwareItems(ctx, r.projectID)
	})
	if err != nil {
		return nil, err
	}

	selected := owners(items)
	results := make([][]T, len(selected))
	var reads errgroup.Group
	for i, owner := range selected {
		reads.Go(func() error {
			result, err := read(owner)
			if isNotFound(err) {
				return nil
			}
			results[i] = result
			return err
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}

	found := make(map[string]owned[T])
	for i, owner := range selected {
		for _, item := range results[i] {
			found[idOf(item)] = owned[T]{owner: owner, item: item}
		}
	}
	return found, nil
}

// links returns the stored trace links with ref at one end.
func (r *itemReader) links(ctx context.Context, ref itemRef) ([]traceabilityLink, error) {
	itemType := linkItemTypes[ref.kind]
	return r.itemLinks.get(itemType+"/"+ref.id, func() ([]traceabilityLink, error) {
		return r.client.listItemLinks(ctx, r.projectID, itemType, ref.id)
	})
}

// has reports whether the item ref points at is synced.
func (r *itemReader) has(ctx context.Context, ref itemRef) (bool, error) {
	switch ref.kind {
	case kindRequirement:
		return isSynced(r.requirement(ctx, ref.id))
	case kindRisk:
		return isSynced(r.risk(ctx, ref.id))
	case kindControlMeasure:
		return isSynced(r.controlMeasure(ctx, ref.id))
	case kindTestCase:
		return isSynced(r.testCase(ctx, ref.id))
	case kindSoftwareItem:
		return isSynced(r.softwareItem(ctx, ref.id))
	case kindFinding:
		return isSynced(r.finding(ctx, ref.id))
	default:
		return false, nil
	}
}

// addTo adds the item ref points at to index, with what [inventory.resolveLinks] needs to know of
// it, when it is synced.
func (r *itemReader) addTo(ctx context.Context, index *inventory, ref itemRef) error {
	synced, err := r.has(ctx, ref)
	if err != nil || !synced {
		return err
	}
	index.add(ref.kind, ref.id)

	switch ref.kind {
	case kindRequirement:
		item, err := r.requirement(ctx, ref.id)
		if err != nil {
			return err
		}
		if item.ParentID != nil {
			index.parents[ref.id] = *item.ParentID
		}
	case kindSoftwareItem:
		item, err := r.softwareItem(ctx, ref.id)
		if err != nil {
			return err
		}
		if item.ItemType == soupItemType {
			index.soups[ref.id] = struct{}{}
		}
	case kindFinding:
		item, err := r.finding(ctx, ref.id)
		if err != nil {
			return err
		}
		index.scanned[ref.id] = item.SoftwareItemID
	default:
	}
	return nil
}

// isSynced turns the outcome of a read of [itemReader] into whether the item is synced.
func isSynced[T any](item *T, err error) (bool, error) {
	if errors.Is(err, errNotSynced) {
		return false, nil
	}
	return item != nil && err == nil, err
}

// byID indexes items by id.
func byID[T any](items []T, idOf func(T) string) map[string]T {
	index := make(map[string]T, len(items))
	for _, item := range items {
		index[idOf(item)] = item
	}
	return index
}

// listedItem returns the item with id of a list, or nil when it is not there.
func listedItem[T any](listed map[string]T, id string, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	if item, found := listed[id]; found {
		return &item, nil
	}
	return nil, nil
}
