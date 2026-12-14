// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/messaging"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/eventgrid/azsystemevents"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources/v3"
	"github.com/caarlos0/env/v11"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// eventHandler handles one event received from the Event Hub. It returns an error when it stopped
// before sending every item of the event, and nil when the event is handled and can be
// checkpointed, also when the event cannot be read and is skipped.
type eventHandler func(context.Context, *azeventhubs.ReceivedEventData) error

// partitionClient is the part of a partition client of the Event Hub processor that the event
// stream uses.
type partitionClient interface {
	PartitionID() string
	ReceiveEvents(ctx context.Context, count int, options *azeventhubs.ReceiveEventsOptions) ([]*azeventhubs.ReceivedEventData, error)
	UpdateCheckpoint(ctx context.Context, latestEvent *azeventhubs.ReceivedEventData, options *azeventhubs.UpdateCheckpointOptions) error
	Close(ctx context.Context) error
}

// nextPartitionClientFunc returns the next partition client assigned to the event stream, or nil
// when the event stream is stopping.
type nextPartitionClientFunc func(context.Context) partitionClient

var _ partitionClient = &azeventhubs.ProcessorPartitionClient{}

var (
	// ErrAzureSource is the sentinel error for all Azure Source errors.
	ErrAzureSource = errors.New("azure source")
	timeProvider   = time.Now
)

const (
	logName = "ibdm:source:azure"

	resourceGraphQueryTemplate = `resources |
	where type =~ '%s' |
	project extendedLocation,identity,kind,location,managedBy,plan,properties,sku,tags,id,name,type
	`
	resourceContainerGraphQueryTemplate = `resourcecontainers |
	where type =~ '%s' |
	project extendedLocation,identity,kind,location,managedBy,plan,properties,sku,tags,id,name,type
	`
)

var _ source.SyncableSource = &Source{}
var _ source.EventSource = &Source{}
var _ source.ClosableSource = &Source{}

// Source implement both source.StreamableSource and source.SyncableSource for Azure.
type Source struct {
	config

	eventStreamContext atomic.Pointer[processContext]

	syncLock    sync.Mutex
	syncContext atomic.Pointer[processContext]
}

// processContext holds references needed for a sync process lifecycle.
type processContext struct {
	cancel context.CancelFunc
}

// NewSource creates a new Azure Source reading the needed configuration from the env variables.
func NewSource() (*Source, error) {
	config, err := env.ParseAs[config]()
	if err != nil {
		return nil, handleError(err)
	}

	azureCredentials, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, handleError(err)
	}
	config.azureCredentials = azureCredentials

	return &Source{
		config: config,
	}, nil
}

// StartSyncProcess implement source.SyncableSource.
//
// Every requested resource type is read with its own Resource Graph query, in lexical order. A
// failing query skips only its type: the pages read before the failure are kept, the remaining
// pages are not read, and the next type runs. Every failure is logged and the failures are
// returned together, wrapped in [ErrAzureSource], when the sync ends. A cancelled sync stops and
// returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToFilter map[string]source.MappingExtras, dataChannel chan<- source.Data) error {
	logger := logger.FromContext(ctx).WithName(logName)
	if !s.syncLock.TryLock() {
		logger.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	if err := s.validateForSync(); err != nil {
		return handleError(err)
	}
	warnOrphanSubTypes(logger, typesToFilter)

	client, err := s.azureGraphClient()
	if err != nil {
		return handleError(err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.syncContext.Store(&processContext{
		cancel: cancel,
	})
	defer s.syncContext.Swap(nil)

	var errs []error
	for _, resType := range slices.Sorted(maps.Keys(typesToFilter)) {
		// a sub-type is emitted while handling its parent resource, and its type key is an internal
		// dispatch key: querying Azure for it would only ask for a type that does not exist.
		if isSubTypeKey(resType) {
			logger.Debug("skipping sub-type mapping, it is emitted with its parent type", "type", resType)
			continue
		}

		if err := s.syncResourceType(ctx, client, resType, typesToFilter, dataChannel); err != nil {
			err = fmt.Errorf("resource type %s: %w", resType, err)
			logger.Error("error querying resource type, skipping its remaining resources", "type", resType, "error", err.Error())
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			logger.Debug("stopping sync process due to context cancellation")
			return nil
		}
	}

	if len(errs) > 0 {
		logger.Trace("sync completed", "failures", len(errs))
		return fmt.Errorf("%w: %w", ErrAzureSource, errors.Join(errs...))
	}
	return nil
}

// send writes data on dataChannel, or returns the context error when ctx is done before anyone
// reads it.
func send(ctx context.Context, dataChannel chan<- source.Data, data source.Data) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case dataChannel <- data:
		return nil
	}
}

// syncResourceType pages through every resource of resType the Resource Graph returns and emits
// the item of each one of them, together with the ones of the sub-types they additionally produce.
// A failed page ends the type and is returned; the items of the earlier pages are kept. It returns
// nil when ctx is done.
func (s *Source) syncResourceType(ctx context.Context, client *armresourcegraph.Client, resType string, typesToFilter map[string]source.MappingExtras, dataChannel chan<- source.Data) error {
	logger := logger.FromContext(ctx).WithName(logName)
	queryRequest := armresourcegraph.QueryRequest{
		Subscriptions: []*string{to.Ptr(s.SubscriptionID)},
		Query:         resourceGraphQuery(resType),
	}

	for {
		timestamp := timeProvider()
		response, err := client.Resources(ctx, queryRequest, nil)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}

		if data, ok := response.Data.([]any); ok {
			for _, item := range data {
				if values, ok := item.(map[string]any); ok {
					normalizeResourceValues(logger, values, resType)
					for _, resourceData := range resourceDataToEmit(resType, values, typesToFilter, source.DataOperationUpsert, timestamp) {
						if err := send(ctx, dataChannel, resourceData); err != nil {
							return nil
						}
					}
				} else {
					// something very wrong is going on, print an error and continue
					logger.Debug("retrieve data item is not a valid map")
				}
			}
		} else {
			// something very wrong is going on, print an error and continue
			logger.Debug("response data is not a valid type")
		}

		if response.ResultTruncated == nil || *response.ResultTruncated == armresourcegraph.ResultTruncatedFalse {
			return nil
		}

		queryRequest.Options = &armresourcegraph.QueryRequestOptions{
			SkipToken: response.SkipToken,
		}
	}
}

// resourceGraphQuery returns the Resource Graph query retrieving every resource of resType, taken
// from the container table for the types that live in it.
func resourceGraphQuery(resType string) *string {
	switch resType {
	case arm.ResourceGroupResourceType.String():
		graphResourceType := arm.SubscriptionResourceType.String() + "/resourceGroups"
		return to.Ptr(fmt.Sprintf(resourceContainerGraphQueryTemplate, graphResourceType))
	case arm.SubscriptionResourceType.String():
		return to.Ptr(fmt.Sprintf(resourceContainerGraphQueryTemplate, resType))
	default:
		return to.Ptr(fmt.Sprintf(resourceGraphQueryTemplate, resType))
	}
}

// StartEventStream implement source.EventSource.
func (s *Source) StartEventStream(ctx context.Context, typesToFilter map[string]source.MappingExtras, dataChannel chan<- source.Data) error {
	logger := logger.FromContext(ctx).WithName(logName)
	if err := s.validateForEventStream(); err != nil {
		return handleError(err)
	}
	warnOrphanSubTypes(logger, typesToFilter)
	warnUnusableAPIVersions(logger, typesToFilter)

	client, err := s.azureClient()
	if err != nil {
		return handleError(err)
	}

	eventHubClient, processor, err := s.setupEventStreamProcessors()
	if err != nil {
		return handleError(err)
	}
	// the client is closed after every partition client has stopped, with a context that is not
	// cancelled, so that a cancelled stream still closes it.
	defer func() {
		if err := eventHubClient.Close(context.WithoutCancel(ctx)); err != nil {
			logger.Error("failed to close event hub client", "error", err.Error())
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.eventStreamContext.Store(&processContext{
		cancel: cancel,
	})

	eventHandler := partitionEventHandler(client, typesToFilter, dataChannel)
	partitionsStopped := make(chan struct{})
	go func() {
		defer close(partitionsStopped)
		startPartitionClients(ctx, processorPartitionClients(processor), eventHandler)
	}()

	logger.Debug("starting azure event hub processor")
	err = processor.Run(ctx)

	// the partition clients stop only when the context is done, also when the processor stopped
	// on an error: wait for them, so that nothing sends on dataChannel once this returns.
	cancel()
	<-partitionsStopped
	s.eventStreamContext.Swap(nil)
	return handleError(err)
}

// apiVersionOf reports the api-version a mapping extra fetches its resource with. Any string is
// accepted, as the event stream always did; a mapping without a string apiVersion cannot fetch the
// resource.
func apiVersionOf(extra source.Extra) (string, bool) {
	apiVersion, ok := extra[apiVersionKey].(string)
	return apiVersion, ok
}

// warnUnusableAPIVersions logs a warning for every mapping whose apiVersion is declared but is not
// a non-empty string, typically an unquoted date that YAML decodes as a timestamp. Such a mapping
// never fetches its resource, and the per-event log reporting it is only visible at debug level.
// Sub-type mappings are skipped, because their resources are fetched with the api-version of the
// parent mappings.
func warnUnusableAPIVersions(log logger.Logger, typesToFilter map[string]source.MappingExtras) {
	for _, resourceType := range slices.Sorted(maps.Keys(typesToFilter)) {
		if isSubTypeKey(resourceType) {
			continue
		}

		extras := typesToFilter[resourceType]
		for _, mapping := range extras.InvalidStringValues(apiVersionKey) {
			log.Warn("mapping apiVersion is not a non-empty string, quote it in the mapping file",
				"type", resourceType, "mapping", mapping, "valueType", fmt.Sprintf("%T", extras[mapping][apiVersionKey]))
		}
	}
}

func partitionEventHandler(client *armresources.Client, typesToFilter map[string]source.MappingExtras, dataChannel chan<- source.Data) eventHandler {
	// a sub-type type key is an internal dispatch key and can never be the type of an event
	// subject, so it is left out of the set the subject type is resolved against.
	typesSlice := slices.DeleteFunc(slices.Sorted(maps.Keys(typesToFilter)), isSubTypeKey)

	return func(ctx context.Context, receivedData *azeventhubs.ReceivedEventData) error {
		logger := logger.FromContext(ctx).WithName(logName)
		cloudEvents := make([]messaging.CloudEvent, 0)
		if err := json.Unmarshal(receivedData.Body, &cloudEvents); err != nil {
			logger.Error("failed to unmarshal received event data", "error", err.Error())
			return nil
		}

		for _, envelope := range cloudEvents {
			resID, err := resourceIDFromSubject(envelope.Subject)
			if err != nil {
				logger.Error("failed to parse resource ID from subject", "error", err.Error(), "subject", envelope.Subject)
				continue
			}

			// the subject can spell the resource type with any casing, so resolve the configured
			// key once and use it for the apiVersion lookup and for every emitted value.
			resourceType, ok := configuredResourceType(typesSlice, resID.ResourceType.String())
			if !ok {
				logger.Debug("skipping event based on type", "resourceType", resID.ResourceType.String())
				continue
			}

			extras := typesToFilter[resourceType]
			groups := extras.GroupBy(apiVersionOf)
			if len(groups) == 0 {
				logger.Debug("skipping event with missing apiVersion", "resourceType", resourceType)
				continue
			}

			logger.Trace("handling resource", "resourceType", resourceType, "eventType", envelope.Type, "apiVersionGroups", len(groups))
			switch envelope.Type {
			case azsystemevents.TypeResourceWriteSuccess:
				if err := emitUpsertedResource(ctx, client, resID, resourceType, typesToFilter, groups, *envelope.Time, dataChannel); err != nil {
					return err
				}
			case azsystemevents.TypeResourceDeleteSuccess:
				logger.Trace("deleting resource", "resourceType", resourceType)
				// the event carries only the resource id, so no sub-type check can run here and a
				// delete is emitted for every configured sub-type of the resource type.
				values := map[string]any{idKey: resID.String()}
				normalizeResourceValues(logger, values, resourceType)
				resourceData := resourceDataToEmit(resourceType, values, typesToFilter, source.DataOperationDelete, *envelope.Time)
				// nothing is fetched, so a single delete reaches every mapping able to fetch the resource
				resourceData[0].Mappings = extras.Target(groupedMappings(groups))
				for _, data := range resourceData {
					if err := send(ctx, dataChannel, data); err != nil {
						return err
					}
				}
			default:
				logger.Trace("skipping resource", "resourceType", resourceType, "eventType", envelope.Type)
			}
		}

		return nil
	}
}

// emitUpsertedResource fetches the resource resID once per api-version group, in lexical order of
// api-version, and emits the item of each fetch to the mappings of its group only. The sub-type
// items are emitted once, together with the item of the first fetch that succeeds: emitting them
// for every fetch would write the same sub-type item once per api-version, and whichever fetch
// came last would decide its content. A failed fetch is logged and skips its group only. It returns
// an error only when ctx is done before every item is sent.
func emitUpsertedResource(ctx context.Context, client *armresources.Client, resID *arm.ResourceID, resourceType string, typesToFilter map[string]source.MappingExtras, groups []source.MappingGroup, timestamp time.Time, dataChannel chan<- source.Data) error {
	logger := logger.FromContext(ctx).WithName(logName)
	extras := typesToFilter[resourceType]

	subTypesEmitted := false
	for _, group := range groups {
		logger.Trace("request resource data from azure", "resourceID", resID.String(), "apiVersion", group.Key)
		response, err := client.GetByID(ctx, resID.String(), group.Key, nil)
		switch {
		case errors.Is(err, context.Canceled):
			logger.Debug("stopping processing due to context cancellation")
			return err
		case err != nil:
			logger.Error("failed to get resource from Azure", "error", err.Error(), "resourceID", resID.String(), "apiVersion", group.Key)
			continue
		}

		values, err := unmarshalAzureResponse(response.GenericResource)
		if err != nil {
			logger.Error("failed to unmarshal resource from Azure", "error", err.Error(), "resourceID", resID.String(), "apiVersion", group.Key)
			continue
		}

		normalizeResourceValues(logger, values, resourceType)
		resourceData := resourceDataToEmit(resourceType, values, typesToFilter, source.DataOperationUpsert, timestamp)
		if subTypesEmitted {
			resourceData = resourceData[:1]
		}
		subTypesEmitted = true

		resourceData[0].Mappings = extras.Target(group.Mappings)
		for _, data := range resourceData {
			if err := send(ctx, dataChannel, data); err != nil {
				return err
			}
		}
	}

	return nil
}

// groupedMappings returns the names of the mappings belonging to any of groups.
func groupedMappings(groups []source.MappingGroup) []string {
	mappings := make([]string, 0)
	for _, group := range groups {
		mappings = append(mappings, group.Mappings...)
	}

	return mappings
}

// unmarshalAzureResponse converts an armresources.ClientGetByIDResponse to a map[string]any.
func unmarshalAzureResponse(res armresources.GenericResource) (map[string]any, error) {
	data, err := res.MarshalJSON()
	if err != nil {
		return nil, err
	}

	var values map[string]any
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, err
	}
	return values, nil
}

// resourceIDFromSubject parses a resource ID from a subject string.
func resourceIDFromSubject(subject *string) (*arm.ResourceID, error) {
	if subject == nil {
		return nil, errors.New("subject is nil")
	}

	// Example resource URI: /subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/{resourceProviderNamespace}/{resourceType}/{resourceName}
	return arm.ParseResourceID(*subject)
}

// Close implement source.ClosableSource.
func (s *Source) Close(ctx context.Context, _ time.Duration) error {
	log := logger.FromContext(ctx).WithName(logName)
	log.Debug("closing Microsoft Azure client")

	syncClient := s.syncContext.Swap(nil)
	if syncClient != nil {
		log.Debug("cancelling sync process")
		syncClient.cancel()
	}

	eventStreamClient := s.eventStreamContext.Swap(nil)
	if eventStreamClient != nil {
		log.Debug("cancelling event stream process")
		eventStreamClient.cancel()
	}

	log.Trace("closed Microsoft Azure client")
	return nil
}

// handleError always wraps the given error with ErrAzureSource.
// It also unwraps some errors to cleanup the error message and removing unnecessary layers.
func handleError(err error) error {
	if err == nil {
		return nil
	}

	var parseErr env.AggregateError
	if errors.As(err, &parseErr) {
		err = parseErr.Errors[0]
	}

	if errors.Is(err, context.Canceled) {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrAzureSource, err)
}

// processorPartitionClients returns the partition clients processor assigns to the event stream.
func processorPartitionClients(processor *azeventhubs.Processor) nextPartitionClientFunc {
	return func(ctx context.Context) partitionClient {
		// a nil *ProcessorPartitionClient must be returned as a nil interface
		if pc := processor.NextPartitionClient(ctx); pc != nil {
			return pc
		}
		return nil
	}
}

// startPartitionClients receives the events of every partition client returned by next, each in its
// own goroutine, until next returns nil. It returns when every partition client has stopped.
func startPartitionClients(ctx context.Context, next nextPartitionClientFunc, handleEvent eventHandler) {
	var partitions sync.WaitGroup
	defer partitions.Wait()

	for {
		pc := next(ctx)
		if pc == nil {
			return
		}

		partitions.Go(func() { receivePartitionEvents(ctx, pc, handleEvent) })
	}
}

// receivePartitionEvents handles the events of pc, checkpointing each one after it is handled, until
// ctx is done or receiving fails. An event whose items were not all sent is not checkpointed, so the
// next reader of the partition receives it again.
func receivePartitionEvents(ctx context.Context, pc partitionClient, handleEvent eventHandler) {
	logger := logger.FromContext(ctx).WithName(logName)
	defer pc.Close(ctx)
	logger.Trace("starting partition client", "partitionID", pc.PartitionID())

	for {
		receiveCtx, cancelReceive := context.WithTimeout(ctx, 30*time.Second)
		events, err := pc.ReceiveEvents(receiveCtx, 10, nil)
		cancelReceive()

		switch {
		case errors.Is(err, context.Canceled):
			logger.Debug("stopping partition client due to context cancellation", "partitionID", pc.PartitionID())
			return
		case err != nil && !errors.Is(err, context.DeadlineExceeded):
			var eventHubError *azeventhubs.Error
			if errors.As(err, &eventHubError) && eventHubError.Code == azeventhubs.ErrorCodeOwnershipLost {
				logger.Error("closing partition client for ownership lost", "partitionID", pc.PartitionID())
				return
			}

			logger.Error("partition client receive failed", "error", err.Error(), "partitionID", pc.PartitionID())
			return
		}

		for _, event := range events {
			if err := handleEvent(ctx, event); err != nil {
				logger.Debug("stopping partition client before checkpointing an event not fully handled", "partitionID", pc.PartitionID(), "error", err.Error())
				return
			}
			if err := pc.UpdateCheckpoint(ctx, event, nil); err != nil && !errors.Is(err, context.Canceled) {
				logger.Error("failed to update checkpoint", "error", err.Error(), "partitionID", pc.PartitionID())
			}
		}
	}
}
