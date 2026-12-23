// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

var _ source.WebhookSource = &Source{}

// errMissingWebhookSecret is returned when the webhook is set up without a secret: the signature is
// the only authentication of the route.
var errMissingWebhookSecret = fmt.Errorf("%w: P4SAMD_WEBHOOK_SECRET", ErrMissingEnvVariable)

// entityDataTypes maps the entity types of the events to the data types they can change.
var entityDataTypes = map[string][]string{
	entityProject: {productType},
	// The version is on every item.
	entityVersion:        slices.Collect(maps.Keys(dataTypes)),
	entityRequirement:    {requirementType, requirementParentType, traceLinkType},
	entityRisk:           {riskType, controlMeasureType},
	entityControlMeasure: {controlMeasureType},
	entityTest:           {testCaseType, traceLinkType},
	// Whether a software item is a SOUP decides the type of its relationships with the findings.
	entitySoftwareItem: {softwareItemType, traceLinkType},
	entityFinding:      {findingType},
	entitySbom:         {sbomType},
	entityDocument:     {documentType},
	// A software item counts its design files.
	entityDesignFile: {documentType, softwareItemType},
	// A link can bring a test case into scope, or take it out.
	entityLink: {traceLinkType, testCaseType},
}

// GetWebhook implements [source.WebhookSource]. It checks that P4SaMD can be read, then returns the
// webhook that P4SaMD calls on every change.
//
// A delivery is refused, and so retried by P4SaMD, unless it is signed with the webhook secret. An
// accepted one is answered at once and handled in the background, where what changed is read again:
// the event carries only identifiers. The order of the deliveries, and a delivery that comes twice,
// therefore make no difference.
//
// When ctx ends, the changes already accepted are read and emitted without waiting any longer, and
// the operations on many items, which would not end in time, are dropped.
func (s *Source) GetWebhook(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) (source.Webhook, error) {
	stream, err := s.newWebhookStream(ctx, typesToStream, results)
	if err != nil {
		return source.Webhook{}, err
	}
	return source.Webhook{Method: http.MethodPost, Path: s.config.WebhookPath, Handler: stream.handle}, nil
}

// newWebhookStream checks the settings and the connection, and returns the state of the webhook.
func (s *Source) newWebhookStream(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) (*webhookStream, error) {
	if s.config.WebhookSecret == "" {
		return nil, fmt.Errorf("%w: %w", ErrP4SaMDSource, errMissingWebhookSecret)
	}
	key, err := signingKey(s.config.WebhookSecret)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrP4SaMDSource, err)
	}

	log := logger.FromContext(ctx).WithName(loggerName)
	stream := &webhookStream{
		client:     s.client,
		background: s.client.inBackground(),
		config:     s.config,
		key:        key,
		types:      knownTypes(log, typesToStream),
		send:       sendTo(results),
		stopping:   ctx.Done(),
		writer:     make(chan struct{}, 1),
		products:   make(map[string]*productQueue),
	}
	if len(stream.types) == 0 {
		return stream, nil
	}

	// Once a delivery is accepted P4SaMD does not send it again, so credentials that do not work
	// must be found before.
	ids, err := s.client.listProjectIDs(ctx)
	if ctx.Err() != nil {
		// Unlike handleErr this keeps the cancellation: a webhook that did not start must not look
		// set up.
		return nil, fmt.Errorf("%w: the webhook was not set up: %w", ErrP4SaMDSource, ctx.Err())
	}
	if err != nil {
		return nil, fmt.Errorf("%w: listing the products: %w", ErrP4SaMDSource, err)
	}
	if len(ids) == 0 {
		log.Warn("the service account can read no active product")
	}
	return stream, nil
}

// webhookStream is the state of the webhook.
type webhookStream struct {
	client *client
	// background is the client of the resyncs.
	background *client
	config     config
	key        []byte
	types      map[string]struct{}
	send       emitFunc
	// stopping is closed when ibdm starts stopping.
	stopping <-chan struct{}

	// writer is held while something is emitted, so that what a resync must not overwrite is
	// checked and emitted in one step. It is a channel so that waiting for it ends with the context.
	writer chan struct{}

	// mu guards products, the queue of every product that had an event.
	mu       sync.Mutex
	products map[string]*productQueue
}

// handle implements [source.WebhookHandler].
func (w *webhookStream) handle(ctx context.Context, headers http.Header, body []byte) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	if err := verifyDelivery(w.key, headers, body, timeSource()); err != nil {
		log.Error("a webhook delivery is refused", "error", err.Error())
		return fmt.Errorf("%w: %w", ErrP4SaMDSource, err)
	}
	received, err := decodeEvent(body)
	if err != nil {
		log.Error("a webhook delivery cannot be decoded, it is refused", "error", err.Error())
		return fmt.Errorf("%w: %w", ErrP4SaMDSource, err)
	}
	log = log.With("event", received.Type, "delivery", headers.Get(webhookIDHeader))

	if received.Type == pingEventType {
		log.Info("P4SaMD tested the webhook")
		return nil
	}
	productID := received.Data.ProjectID.String()
	if len(w.config.ProjectIDs) > 0 && !slices.Contains(w.config.ProjectIDs, productID) {
		log.Debug("ignoring the event of a product that is not configured", "product", productID)
		return nil
	}

	if received.Data.Operation == operationDeleted {
		w.queueOf(productID).noteDeletion(received.Data.EntityType, received.Data.EntityID.String())
	}
	work, err := w.workOf(received.Data)
	if err != nil {
		// A later version of P4SaMD can add events: refusing them would only have them sent again.
		log.Info("ignoring an event", "product", productID, "reason", err.Error())
		return nil
	}
	w.accept(ctx, productID, work)
	return nil
}

// work is what one event asks for: one of its fields is set, or none when nothing requested can
// have changed.
type work struct {
	changes changeSet
	resync  resync
}

var (
	errUnknownEvent    = errors.New("unknown entity type or operation")
	errUnknownLinkType = errors.New("unknown link type")
)

// workOf translates an event into the work it asks for.
func (w *webhookStream) workOf(data eventData) (work, error) {
	if data.EntityType == entityChangeRequest {
		return work{}, nil
	}
	dataTypes, known := entityDataTypes[data.EntityType]
	if !known {
		return work{}, errUnknownEvent
	}
	if data.Operation == operationBulkChanged {
		// The event is on the product, whatever changed in it.
		return work{resync: w.resyncOf(data.Scope.EntityTypes)}, nil
	}
	// The deletion of an item can take others with it, whatever its type is.
	if len(w.types) == 0 || data.Operation != operationDeleted && !w.wants(dataTypes...) {
		return work{}, nil
	}
	// Without test cases, neither they nor their links are written.
	withoutTests := w.config.TestScope == testScopeNone
	if withoutTests && data.EntityType == entityTest {
		return work{}, nil
	}

	id := entity{kind: data.EntityType, id: data.EntityID.String()}
	switch data.Operation {
	case operationCreated, operationUpdated:
		return work{changes: changeSet{changed: map[entity]string{id: data.versionID()}}}, nil
	case operationDeleted:
		return work{changes: changeSet{deleted: map[entity]string{id: data.versionID()}}}, nil
	case operationLinked, operationUnlinked:
		if withoutTests && (data.Link.SourceType == entityTest || data.Link.TargetType == entityTest) {
			return work{}, nil
		}
		return linkWork(data.Link.stored())
	default:
		return work{}, errUnknownEvent
	}
}

// linkWork returns the work of an event on a trace link.
func linkWork(stored traceabilityLink) (work, error) {
	link, known := canonicalForm(stored)
	if !known {
		return work{}, errUnknownLinkType
	}
	if link.source.kind == "" || link.target.kind == "" {
		// One end is a change request.
		return work{}, nil
	}
	return work{changes: changeSet{links: map[traceLink]struct{}{link: {}}}}, nil
}

// wants reports whether any of dataTypes is requested.
func (w *webhookStream) wants(dataTypes ...string) bool {
	return slices.ContainsFunc(dataTypes, func(dataType string) bool {
		_, wanted := w.types[dataType]
		return wanted
	})
}
