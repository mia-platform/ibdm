// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// entity identifies what an event is about. Its kind is one of the entity types of the events.
type entity struct {
	kind string
	id   string
}

// changeSet collects what the events of a product say has changed, so that a burst of events on an
// item costs one read. The changed and deleted entities map to the id of the version the event
// names, empty when it names none.
type changeSet struct {
	changed map[entity]string
	deleted map[entity]string
	// links holds the trace links that were created or deleted, in their canonical form.
	links map[traceLink]struct{}
}

// newChangeSet returns an empty set.
func newChangeSet() changeSet {
	return changeSet{
		changed: make(map[entity]string),
		deleted: make(map[entity]string),
		links:   make(map[traceLink]struct{}),
	}
}

// isEmpty reports whether nothing has changed.
func (c changeSet) isEmpty() bool {
	return len(c.changed) == 0 && len(c.deleted) == 0 && len(c.links) == 0
}

// hasChanged reports whether an entity of the given kind was created or updated.
func (c changeSet) hasChanged(kind string) bool {
	for changed := range c.changed {
		if changed.kind == kind {
			return true
		}
	}
	return false
}

// merge adds other to c. A deletion wins over a change, whatever comes first: the deliveries have no
// order, and P4SaMD does not bring a deleted item back.
func (c changeSet) merge(other changeSet) {
	for deleted, versionID := range other.deleted {
		c.deleted[deleted] = versionID
		delete(c.changed, deleted)
	}
	for changed, versionID := range other.changed {
		if _, deleted := c.deleted[changed]; !deleted {
			c.changed[changed] = versionID
		}
	}
	maps.Copy(c.links, other.links)
}

// resync asks to read again every item of some data types, after an operation on many of them that
// P4SaMD reports with one event. It only updates: P4SaMD reports every deletion with its own event.
type resync struct {
	types map[string]struct{}
	// allLinks asks for every trace link. Otherwise only those of the test cases are written: a
	// test report creates them without an event.
	allLinks bool
}

// resyncOf returns the resync for an operation that changed entityTypes. What the source does not
// know, and what is not requested, is left out.
func (w *webhookStream) resyncOf(entityTypes []string) resync {
	asked := resync{types: make(map[string]struct{})}
	for _, entityType := range entityTypes {
		if entityType == entityTest && w.config.TestScope == testScopeNone {
			continue
		}
		for _, dataType := range entityDataTypes[entityType] {
			// The links that depend on a requirement or on a software item are left to the next sync.
			dependentLinks := dataType == traceLinkType && (entityType == entityRequirement || entityType == entitySoftwareItem)
			if w.wants(dataType) && !dependentLinks {
				asked.types[dataType] = struct{}{}
			}
		}
		asked.allLinks = asked.allLinks || entityType == entityLink || entityType == entityVersion
	}
	return asked
}

// isEmpty reports whether there is nothing to read.
func (r resync) isEmpty() bool {
	return len(r.types) == 0
}

// merge returns a resync that covers both r and other.
func (r resync) merge(other resync) resync {
	merged := resync{types: make(map[string]struct{}), allLinks: r.allLinks || other.allLinks}
	maps.Copy(merged.types, r.types)
	maps.Copy(merged.types, other.types)
	return merged
}

// productQueue holds the work waiting for one product. The changes are handled in batches, one at a
// time, so two reads of an item never overlap and the last one emitted is the last one read. A
// resync can take minutes, so it runs beside the batches; two rules keep it from overwriting what
// is newer:
//
//   - it starts between two batches, so everything a batch emits while it runs was read after it
//     started;
//   - it leaves out what a batch emitted, or what was deleted, since it started: see
//     [emittedChanges].
type productQueue struct {
	productID string

	// batch is held while a batch is handled, and while a resync starts. It is a channel so that
	// waiting for it ends with the context.
	batch chan struct{}

	// mu guards the fields below.
	mu             sync.Mutex
	changes        changeSet
	changesRunning bool
	resync         resync
	resyncRunning  bool
	// version is the active version of the product at the last batch.
	version *projectVersion
	// versionRead tells that a resync for the version was asked since ibdm started.
	versionRead bool
	// emitted is set while a resync runs.
	emitted *emittedChanges
}

// queueOf returns the queue of a product.
func (w *webhookStream) queueOf(productID string) *productQueue {
	w.mu.Lock()
	defer w.mu.Unlock()

	queue, found := w.products[productID]
	if !found {
		queue = &productQueue{productID: productID, batch: make(chan struct{}, 1), changes: newChangeSet()}
		w.products[productID] = queue
	}
	return queue
}

// noteDeletion keeps a running resync from writing a deleted item, and the relationships with it. It
// is called for every deletion, whatever types are requested: a relationship can be requested
// without the items at its ends.
func (q *productQueue) noteDeletion(entityType, id string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if dataType, isItem := entityItemTypes[entityType]; isItem && q.emitted != nil {
		q.emitted.add(source.Data{Type: dataType, Operation: source.DataOperationDelete, Values: itemIDValues(dataType, id)})
	}
}

// accept queues asked for a product and starts what handles it, unless it is already running. The
// work is started now, and not when its delay ends, so that the server waits for it when it stops:
// P4SaMD does not send an accepted delivery again. ctx is the context of the webhook handler.
func (w *webhookStream) accept(ctx context.Context, productID string, asked work) {
	queue := w.queueOf(productID)
	queue.mu.Lock()
	defer queue.mu.Unlock()

	queue.changes.merge(asked.changes)
	if !queue.changes.isEmpty() && !queue.changesRunning {
		queue.changesRunning = true
		inflight.Go(ctx, func(ctx context.Context) { w.runChanges(ctx, queue) })
	}

	queue.resync = queue.resync.merge(asked.resync)
	if !queue.resync.isEmpty() && !queue.resyncRunning {
		queue.resyncRunning = true
		inflight.Go(ctx, func(ctx context.Context) { w.runResyncs(ctx, queue) })
	}
}

// waitMore waits for the events that follow the first one, or until ibdm starts stopping.
func (w *webhookStream) waitMore(ctx context.Context) {
	timer := time.NewTimer(w.config.WebhookDebounce)
	defer timer.Stop()

	select {
	case <-timer.C:
	case <-w.stopping:
	case <-ctx.Done():
	}
}

// acquire takes a one-slot semaphore, and returns the function that gives it back.
func acquire(ctx context.Context, semaphore chan struct{}) (func(), error) {
	select {
	case semaphore <- struct{}{}:
		return func() { <-semaphore }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// runChanges handles the changes of a product, batch after batch, until none is left.
func (w *webhookStream) runChanges(ctx context.Context, queue *productQueue) {
	for {
		w.waitMore(ctx)
		w.runBatch(ctx, queue)

		queue.mu.Lock()
		if queue.changes.isEmpty() {
			queue.changesRunning = false
			queue.mu.Unlock()
			return
		}
		queue.mu.Unlock()
	}
}

// runBatch handles the changes waiting for a product.
func (w *webhookStream) runBatch(ctx context.Context, queue *productQueue) {
	log := logger.FromContext(ctx).WithName(loggerName)
	release, err := acquire(ctx, queue.batch)
	defer func() {
		if release != nil {
			release()
		}
	}()

	queue.mu.Lock()
	changes := queue.changes
	queue.changes = newChangeSet()
	queue.mu.Unlock()
	if err != nil {
		log.Error("the changes of a product were not read before the shutdown deadline", "product", queue.productID)
		return
	}

	w.applyChanges(ctx, queue, changes)
}

// runResyncs runs the resyncs of a product, one after the other, until none is left. The ones not
// finished when ibdm starts stopping are dropped.
func (w *webhookStream) runResyncs(ctx context.Context, queue *productQueue) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-w.stopping:
			cancel()
		case <-ctx.Done():
		}
	}()

	for {
		w.waitMore(ctx)
		w.runResync(ctx, queue)

		queue.mu.Lock()
		queue.emitted = nil
		if queue.resync.isEmpty() {
			queue.resyncRunning = false
			queue.mu.Unlock()
			return
		}
		queue.mu.Unlock()
	}
}

// runResync runs the resync waiting for a product.
func (w *webhookStream) runResync(ctx context.Context, queue *productQueue) {
	log := logger.FromContext(ctx).WithName(loggerName)

	release, err := acquire(ctx, queue.batch)
	queue.mu.Lock()
	asked := queue.resync
	queue.resync = resync{}
	queue.emitted = newEmittedChanges()
	queue.mu.Unlock()
	if err == nil {
		release()
	}

	names := slices.Sorted(maps.Keys(asked.types))
	if ctx.Err() == nil {
		if _, readable := w.readProduct(ctx, queue.productID); !readable && ctx.Err() == nil {
			return
		}
		log.Info("reading a product again after an operation on many items", "product", queue.productID, "types", names)
		run := &productSync{
			client:        w.background,
			testScope:     w.config.TestScope,
			types:         asked.types,
			emitData:      w.emitUnlessNewer(queue),
			testLinksOnly: !asked.allLinks,
			product:       productContext{publicURL: w.config.PublicURL},
			inventory:     newInventory(),
			listed:        true,
		}
		run.sync(ctx, queue.productID)
	}
	if ctx.Err() != nil {
		log.Warn("the webhook is stopping, an operation on many items is left to the next sync", "product", queue.productID, "types", names)
	}
}

// readProduct returns the product with id, and false when it cannot be read: the reason is logged.
func (w *webhookStream) readProduct(ctx context.Context, id string) (project, bool) {
	log := logger.FromContext(ctx).WithName(loggerName)

	current, err := w.client.getProject(ctx, id)
	switch {
	case err == nil:
		return current, true
	case ctx.Err() != nil:
	case isNotFound(err):
		log.Info("ignoring the changes of a product that is not in P4SaMD any more", "product", id)
	case isForbidden(err):
		log.Info("ignoring the changes of a product that the service account cannot read", "product", id)
	default:
		log.Error("error reading a product, its changes are left to the next sync", "product", id, "error", err.Error())
	}
	return project{}, false
}

// emitChange returns the function that emits what a batch read.
func (w *webhookStream) emitChange(queue *productQueue) emitFunc {
	return func(ctx context.Context, data source.Data) error {
		release, err := acquire(ctx, w.writer)
		if err != nil {
			return err
		}
		defer release()

		queue.mu.Lock()
		if queue.emitted != nil {
			queue.emitted.add(data)
		}
		queue.mu.Unlock()
		return w.send(ctx, data)
	}
}

// emitUnlessNewer returns the function that emits what a resync read, unless a batch emitted
// something newer since the resync started.
func (w *webhookStream) emitUnlessNewer(queue *productQueue) emitFunc {
	return func(ctx context.Context, data source.Data) error {
		release, err := acquire(ctx, w.writer)
		if err != nil {
			return err
		}
		defer release()

		queue.mu.Lock()
		newer := queue.emitted.supersedes(data)
		queue.mu.Unlock()
		if newer {
			return nil
		}
		return w.send(ctx, data)
	}
}

// itemKeys maps the data types of the items to the key that holds the item in their values.
var itemKeys = map[string]string{
	productType:        keyProduct,
	requirementType:    "requirement",
	riskType:           "risk",
	controlMeasureType: "controlMeasure",
	testCaseType:       "testCase",
	softwareItemType:   "softwareItem",
	findingType:        "finding",
	sbomType:           "sbom",
	documentType:       "document",
}

// kindDataTypes maps the kinds a relationship can point at to their data type.
var kindDataTypes = map[string]string{
	string(kindRequirement):    requirementType,
	string(kindRisk):           riskType,
	string(kindControlMeasure): controlMeasureType,
	string(kindTestCase):       testCaseType,
	string(kindSoftwareItem):   softwareItemType,
	string(kindFinding):        findingType,
}

// emittedChanges records what the batches emitted, and what was deleted, since a resync started. The
// keys are those of [emissionKeys].
type emittedChanges struct {
	keys    map[string]struct{}
	deleted map[string]struct{}
}

// newEmittedChanges returns an empty record.
func newEmittedChanges() *emittedChanges {
	return &emittedChanges{keys: make(map[string]struct{}), deleted: make(map[string]struct{})}
}

// add records data.
func (e *emittedChanges) add(data source.Data) {
	key, _ := emissionKeys(data)
	e.keys[key] = struct{}{}
	if data.Operation == source.DataOperationDelete {
		e.deleted[key] = struct{}{}
	} else {
		delete(e.deleted, key)
	}
}

// supersedes reports whether data, read by the resync, is older than what was emitted: the same
// item or relationship was, or what it refers to was deleted.
func (e *emittedChanges) supersedes(data source.Data) bool {
	key, ends := emissionKeys(data)
	if _, emitted := e.keys[key]; emitted {
		return true
	}
	return slices.ContainsFunc(ends, func(end string) bool {
		_, deleted := e.deleted[end]
		return deleted
	})
}

// emissionKeys returns the key of an item or of a relationship, and the keys of the items it refers
// to: the container of an item, or the ends of a relationship.
func emissionKeys(data source.Data) (string, []string) {
	id := func(key string) string {
		values, _ := data.Values[key].(map[string]any)
		text, _ := values[keyID].(string)
		return text
	}

	ref := func(key string) string {
		values, _ := data.Values[key].(map[string]any)
		kind, _ := values[keyKind].(string)
		return kindDataTypes[kind] + "/" + id(key)
	}

	switch data.Type {
	case requirementParentType:
		child, parent := id("requirement"), id("parent")
		return requirementParentType + "/" + child, []string{requirementType + "/" + child, requirementType + "/" + parent}
	case traceLinkType:
		relationshipType, _ := data.Values["relationshipType"].(string)
		from, to := ref("source"), ref("target")
		return from + " " + relationshipType + " " + to, []string{from, to}
	default:
		return data.Type + "/" + id(itemKeys[data.Type]), []string{ref(keyContainer)}
	}
}
