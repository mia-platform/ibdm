// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	asset "cloud.google.com/go/asset/apiv1"
	"cloud.google.com/go/asset/apiv1/assetpb"
	"cloud.google.com/go/pubsub/v2"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	loggerName = "ibdm:source:gcp"
)

var (
	// ErrGCPSource wraps errors emitted by the GCP source implementation.
	ErrGCPSource = errors.New("gcp source")
)

var _ source.SyncableSource = &Source{}
var _ source.EventSource = &Source{}
var _ source.ClosableSource = &Source{}

// NewSource returns a ready-to-use Source from cfg, which it validates first (see
// Config.Validate). The secrets of cfg must be resolved. The Cloud Asset and Pub/Sub clients are
// created when a sync or the event stream starts, authenticated with the credentials of the
// connection. It returns ErrGCPSource if the configuration is invalid.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, handleError(err)
	}
	return newSource(cfg.resolve()), nil
}

// newSource returns a Source from settings, with the client constructors of the Google Cloud
// libraries.
func newSource(cfg sourceSettings) *Source {
	return &Source{
		a: &assetClient{
			settings:    cfg.asset,
			credentials: cfg.credentials,
			newClient:   asset.NewClient,
			tokenSource: impersonate.CredentialsTokenSource,
		},
		p: &pubSubClient{
			settings:    cfg.pubSub,
			credentials: cfg.credentials,
			newClient:   pubsub.NewClient,
			tokenSource: impersonate.CredentialsTokenSource,
		},
	}
}

// initPubSubClient initializes the Pub/Sub client once and reuses it afterwards.
func (p *pubSubClient) initPubSubClient(ctx context.Context) (*pubsub.Client, error) {
	client := p.c.Load()
	if client != nil {
		return client, nil
	}

	if p.settings.streamError != nil {
		return nil, p.settings.streamError
	}

	opts, err := p.credentials.clientOptions(ctx, p.tokenSource)
	if err != nil {
		return nil, err
	}
	client, err = p.newClient(ctx, p.settings.ProjectID, opts...)
	if err != nil {
		return nil, err
	}

	p.c.Store(client)
	return client, nil
}

// initAssetClient initializes the Cloud Asset client once and reuses it afterwards.
func (a *assetClient) initAssetClient(ctx context.Context) (*asset.Client, error) {
	client := a.c.Load()
	if client != nil {
		return client, nil
	}

	if a.settings.syncError != nil {
		return nil, a.settings.syncError
	}

	opts, err := a.credentials.clientOptions(ctx, a.tokenSource)
	if err != nil {
		return nil, err
	}
	client, err = a.newClient(ctx, opts...)
	if err != nil {
		return nil, err
	}

	a.c.Store(client)
	return client, nil
}

// closePubSubClient closes the Pub/Sub client when it was previously initialized.
func (p *pubSubClient) closePubSubClient(log logger.Logger) error {
	log.Debug("closing GCP pub/sub client")
	client := p.c.Swap(nil)
	if client != nil {
		if err := handleError(client.Close()); err != nil {
			return err
		}
	}

	log.Debug("closed GCP pub/sub client")
	return nil
}

// closeAssetClient closes the Cloud Asset client when it was previously initialized.
func (a *assetClient) closeAssetClient(log logger.Logger) error {
	log.Debug("closing GCP asset client")
	client := a.c.Swap(nil)
	if client != nil {
		if err := client.Close(); err != nil {
			return err
		}
	}

	log.Debug("closed GCP asset client")
	return nil
}

// Close shuts down the underlying GCP clients.
func (g *Source) Close(ctx context.Context, _ time.Duration) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	log.Debug("closing GCP source clients")
	errorsList := make([]error, 0)
	err := g.p.closePubSubClient(log)
	if err != nil {
		errorsList = append(errorsList, err)
	}
	err = g.a.closeAssetClient(log)
	if err != nil {
		errorsList = append(errorsList, err)
	}

	if len(errorsList) > 0 {
		return handleError(errors.Join(errorsList...))
	}

	log.Trace("closed GCP source clients")
	return nil
}

// assetToMap converts a Cloud Asset message to a generic map.
func assetToMap(asset *assetpb.Asset) map[string]any {
	if asset == nil {
		return nil
	}
	b, err := protojson.Marshal(asset)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

// getListAssetsRequest builds a ListAssets request for the configured parent.
func (a *assetClient) getListAssetsRequest(typesToSync map[string]source.MappingExtras) *assetpb.ListAssetsRequest {
	return &assetpb.ListAssetsRequest{
		Parent:      a.settings.Parent,
		AssetTypes:  slices.Sorted(maps.Keys(typesToSync)),
		ContentType: assetpb.ContentType_RESOURCE,
	}
}

// StartSyncProcess iterates Cloud Asset listings and emits upsert events.
func (g *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	if !g.a.startMutex.TryLock() {
		log.Debug("sync process already running")
		return nil
	}

	defer g.a.startMutex.Unlock()

	client, err := g.a.initAssetClient(ctx)
	if err := handleError(err); err != nil {
		return err
	}

	defer func() {
		if err := handleError(g.a.closeAssetClient(log)); err != nil {
			log.Error("error", err)
		}
	}()

	req := g.a.getListAssetsRequest(typesToSync)
	it := client.ListAssets(ctx, req)

	for {
		asset, err := it.Next()
		if err != nil {
			if errors.Is(err, iterator.Done) {
				break
			} else {
				return handleError(err)
			}
		}

		data := source.Data{
			Type:      asset.GetAssetType(),
			Operation: source.DataOperationUpsert,
			Values:    assetToMap(asset),
			Time:      asset.GetUpdateTime().AsTime(),
		}
		if err := send(ctx, results, data); err != nil {
			return handleError(err)
		}
	}
	return nil
}

// send writes data on results, or returns the context error when ctx is done before anybody
// reads it.
func send(ctx context.Context, results chan<- source.Data, data source.Data) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case results <- data:
		return nil
	}
}

// StartEventStream subscribes to Pub/Sub updates and forwards them as source.Data.
func (g *Source) StartEventStream(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	types := slices.Sorted(maps.Keys(typesToStream))
	client, err := g.p.initPubSubClient(ctx)
	if err := handleError(err); err != nil {
		return err
	}

	defer func() {
		if err := handleError(g.p.closePubSubClient(log)); err != nil {
			log.Error("error", err)
		}
	}()

	log.Debug("starting pubsub subscriber",
		"projectId", g.p.settings.ProjectID,
		"subscriptionId", g.p.settings.SubscriptionID,
	)

	subscriber := client.Subscriber(g.p.settings.SubscriptionID)
	err = subscriber.Receive(ctx, func(ctx context.Context, msg *pubsub.Message) {
		if handleMessage(ctx, log, msg, types, results) {
			msg.Ack()
			return
		}
		msg.Nack()
	})

	return handleError(err)
}

// handleMessage sends the item of msg on results when its type is one of types, and reports
// whether msg is to be acknowledged. A message that cannot be read, or whose item is not sent
// because ctx is done first, is not acknowledged, so Pub/Sub delivers it again.
func handleMessage(ctx context.Context, log logger.Logger, msg *pubsub.Message, types []string, results chan<- source.Data) bool {
	event, err := gcpListenerHandler(msg.Data)
	if err != nil {
		// TODO: create the subscription if it does not exist.
		log.Error("failed to handle Pub/Sub message", "messageId", msg.ID, "error", err)
		return false
	}

	if !event.IsTypeIn(types) {
		log.Debug("skipping event of unrequested type",
			"messageId", msg.ID,
			"eventType", event.GetAssetType(),
		)
		return true
	}

	valuesMap := event.GetAsset()
	if valuesMap == nil {
		log.Error("failed to convert asset to map",
			"messageId", msg.ID,
			"eventType", event.GetAssetType(),
		)
		return false
	}

	data := source.Data{
		Type:      event.GetAssetType(),
		Operation: event.Operation(),
		Values:    valuesMap,
		Time:      event.GetEventTime(),
	}
	if err := send(ctx, results, data); err != nil {
		log.Debug("stopping before sending the event, it will be delivered again",
			"messageId", msg.ID,
			"eventType", event.GetAssetType(),
		)
		return false
	}

	return true
}

// gcpListenerHandler decodes Pub/Sub payloads into GCPEvent instances.
func gcpListenerHandler(data []byte) (*GCPEvent, error) {
	var event *GCPEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return nil, err
	}

	return event, nil
}

// handleError unwraps known errors and wraps them with ErrGCPSource.
func handleError(err error) error {
	if err == nil {
		return nil
	}

	switch u := errors.Unwrap(err); u != nil {
	case errors.Is(u, ErrMissingEnvVariable):
	case errors.Is(u, ErrInvalidEnvVariable):
	default:
		err = u
	}

	if statusErr, ok := status.FromError(err); ok {
		err = errors.New(statusErr.Message())
	}

	return fmt.Errorf("%w: %w", ErrGCPSource, err)
}
