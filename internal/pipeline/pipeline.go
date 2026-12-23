// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/mia-platform/ibdm/internal/destination"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/server"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	loggerName = "ibdm:pipeline"
)

// dataPipeline represents a function that pushes source data onto a channel until the intake
// context is cancelled or the source ends. canClose reports whether nothing it started can send on
// the channel any more, so that the channel can be closed.
type dataPipeline = func(intake context.Context, channel chan<- source.Data) (canClose bool, err error)

// DataMapper couples a mapper with the metadata needed to build destination payloads.
type DataMapper struct {
	// Name identifies the mapping within the loaded set.
	Name       string
	APIVersion string
	ItemFamily string
	Extra      source.Extra
	Mapper     mapper.Mapper
}

// Pipeline orchestrates the flow from a source through mappers into a destination.
type Pipeline struct {
	source        any
	mappers       map[string][]DataMapper
	mapperTypes   map[string]source.MappingExtras
	destination   destination.Sender
	serverCreator func(ctx context.Context) (server.Server, error)

	// gracePeriod bounds the shutdown; it is always the gracePeriod constant outside tests.
	gracePeriod time.Duration
}

// Option changes how New builds a Pipeline.
type Option func(*Pipeline)

// WithServerConfig sets the configuration of the HTTP server that Start runs. Without it the
// server uses server.DefaultConfig.
func WithServerConfig(cfg server.Config) Option {
	return func(p *Pipeline) {
		p.serverCreator = newServerCreator(cfg)
	}
}

// newServerCreator returns the function building the server of Start from cfg.
func newServerCreator(cfg server.Config) func(ctx context.Context) (server.Server, error) {
	return func(ctx context.Context) (server.Server, error) {
		return server.NewServer(ctx, cfg)
	}
}

// New wires together the given source, mappers, and destination into a Pipeline.
// mappers groups the mappings by data type. Every mapping registered for a type
// renders each emission of that type, in slice order.
func New(ctx context.Context, src any, mappers map[string][]DataMapper, destination destination.Sender, opts ...Option) (*Pipeline, error) {
	pipeline := &Pipeline{
		source:        src,
		mappers:       mappers,
		mapperTypes:   mappingExtras(mappers),
		destination:   destination,
		serverCreator: newServerCreator(server.DefaultConfig()),
		gracePeriod:   gracePeriod,
	}
	for _, opt := range opts {
		opt(pipeline)
	}
	return pipeline, nil
}

// mappingExtras builds the configuration handed to sources: for every type, the
// extra of each mapping registered for it, keyed by mapping name. A type without
// any mapping is left out, so sources are never asked for data nobody maps.
func mappingExtras(mappers map[string][]DataMapper) map[string]source.MappingExtras {
	mapperTypes := make(map[string]source.MappingExtras, len(mappers))
	for dataType, dataMappers := range mappers {
		if len(dataMappers) == 0 {
			continue
		}

		extras := make(source.MappingExtras, len(dataMappers))
		for _, dataMapper := range dataMappers {
			extras[dataMapper.Name] = dataMapper.Extra
		}
		mapperTypes[dataType] = extras
	}

	return mapperTypes
}

// Start streams data from a source.EventSource or a source.WebhookSource until ctx is cancelled or
// the source ends. Once ctx is cancelled the pipeline takes in no new data or webhook delivery,
// sends what it has already read and what the running webhook work produces, stops its server and
// closes the source, all within the grace period. A stop caused by the cancellation of ctx returns
// nil, or ErrShutdownDeadline when the grace period ended first.
func (p *Pipeline) Start(ctx context.Context) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	streamSource, isStream := p.source.(source.EventSource)
	webhookSource, isWebhook := p.source.(source.WebhookSource)
	if !isStream && !isWebhook {
		return &unsupportedSourceError{
			Message: "source does not support either streaming or webhook data",
		}
	}

	return p.withDrain(ctx, func(drain *drainer) error {
		// The server works on the drain context: the webhook work it tracks, and the upstream calls
		// of that work, go on after ctx is cancelled.
		srv, err := p.serverCreator(drain.ctx) //nolint:contextcheck // derived from ctx without its cancellation, see above
		if err != nil {
			return err
		}

		// serverFailure keeps the error of a webhook server that failed on its own, so it is
		// returned even when the pipeline stops waiting at the shutdown deadline
		var serverFailure atomic.Pointer[error]
		var dataPipeline dataPipeline
		if isStream {
			dataPipeline = p.eventStream(drain, srv, streamSource)
		} else {
			dataPipeline = p.webhook(drain, srv, webhookSource, &serverFailure)
		}

		log.Trace("starting data pipeline")
		returned, err := p.runDataPipeline(ctx, drain, dataPipeline)
		log.Trace("event stream finished")
		if failure := serverFailure.Load(); !returned && failure != nil {
			err = *failure
		}

		if ctx.Err() != nil && isCanceled(err) {
			// stopping on cancellation is the normal end of a stream
			return nil
		}
		return err
	})
}

// eventStream returns the data pipeline of an event source: the server only answers the status
// routes, and is stopped when the stream returns.
func (p *Pipeline) eventStream(drain *drainer, srv server.Server, streamSource source.EventSource) dataPipeline {
	log := logger.FromContext(drain.ctx).WithName(loggerName)

	return func(intake context.Context, channel chan<- source.Data) (bool, error) {
		log.Trace("starting server")
		logServerEnd(log, srv.StartAsync())

		err := streamSource.StartEventStream(intake, p.mapperTypes, channel)
		p.stopServer(drain, srv)

		// an event source returns only after its last send
		return true, err
	}
}

// webhook returns the data pipeline of a webhook source: the server serves the webhook until
// intake is cancelled or the server fails, then it is stopped, waiting for the webhook work it
// tracks within the grace period, which a server failure starts too; the failure is also stored in
// serverFailure. The channel can be closed only when all that work has ended. A setup interrupted by
// the cancellation of intake returns that cancellation, and the server does not start.
func (p *Pipeline) webhook(drain *drainer, srv server.Server, webhookSource source.WebhookSource, serverFailure *atomic.Pointer[error]) dataPipeline {
	log := logger.FromContext(drain.ctx).WithName(loggerName)

	return func(intake context.Context, channel chan<- source.Data) (bool, error) {
		webhook, err := webhookSource.GetWebhook(intake, p.mapperTypes, channel)
		if intake.Err() != nil && errors.Is(err, context.Canceled) {
			// the source wraps the cancellation in its own error, which isCanceled takes for a failure
			log.Debug("webhook setup interrupted", "error", err)
			return true, intake.Err()
		}
		if err != nil {
			return true, err
		}
		log.Trace("registering webhook")
		if err := srv.AddRoute(webhook.Method, webhook.Path, webhook.Handler); err != nil {
			return true, err
		}
		log.Trace("registered webhook, starting server")

		serverEnd := srv.StartAsync()
		var serverErr error
		select {
		case <-intake.Done():
		case serverErr = <-serverEnd:
			// the server ended on its own: a failure, returned as the pipeline error; waiting for
			// the requests and the webhook work it leaves behind is bounded as after a cancellation
			serverEnd = nil
			serverFailure.Store(&serverErr)
			drain.startGracePeriod(reasonServerFailed)
		}

		stopped := p.stopServer(drain, srv)
		if serverEnd != nil {
			logServerEnd(log, serverEnd)
		}
		return stopped, serverErr
	}
}

// logServerEnd logs the result the server sends on serverEnd, without blocking the caller.
func logServerEnd(log logger.Logger, serverEnd <-chan error) {
	go func() {
		if err := <-serverEnd; err != nil {
			log.Error("server closed", "error", err)
			return
		}
		log.Trace("server closed")
	}()
}

// stopServer stops server, waiting for its active requests and for the webhook work they started
// until the drain context is done. It reports whether all of it ended.
func (p *Pipeline) stopServer(drain *drainer, srv server.Server) bool {
	log := logger.FromContext(drain.ctx).WithName(loggerName)

	log.Trace("stopping server")
	if err := srv.Stop(drain.ctx); err != nil {
		if drain.deadlineReached() {
			log.Debug("server stopped at the shutdown deadline", "error", err)
		} else {
			log.Error("error stopping server", "error", err)
		}
		return false
	}
	return true
}

// Sync performs a one-off synchronization using a source.SyncableSource. When ctx is cancelled
// while the source is still reading, the data already read is sent within the grace period and
// the returned error wraps ErrInterrupted, together with the error of the source, if any. A
// cancellation that arrives after the source has finished reading only bounds the sending.
func (p *Pipeline) Sync(ctx context.Context) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	syncSource, ok := p.source.(source.SyncableSource)
	if !ok {
		return &unsupportedSourceError{
			Message: "source does not support sync operation",
		}
	}

	return p.withDrain(ctx, func(drain *drainer) error {
		log.Trace("starting data synchronization")
		var walkInterrupted bool
		returned, err := p.runDataPipeline(ctx, drain, func(intake context.Context, channel chan<- source.Data) (bool, error) {
			err := syncSource.StartSyncProcess(intake, p.mapperTypes, channel)
			// read now: a cancellation arriving while the pipeline only sends does not interrupt
			// the walk
			walkInterrupted = intake.Err() != nil
			return true, err
		})
		log.Trace("synchronization finished")

		// a source still reading at the shutdown deadline was interrupted too
		interrupted := !returned || walkInterrupted
		switch {
		case !interrupted:
			return err
		case err == nil || isCanceled(err):
			return ErrInterrupted
		default:
			return fmt.Errorf("%w: %w", ErrInterrupted, err)
		}
	})
}

// withDrain runs run with the drain context of intake, then closes the source. The returned error
// wraps ErrShutdownDeadline when the grace period ended before the run did.
func (p *Pipeline) withDrain(intake context.Context, run func(drain *drainer) error) error {
	log := logger.FromContext(intake).WithName(loggerName)

	drain := newDrain(intake, p.gracePeriod)
	defer drain.finish()

	err := run(drain)
	p.closeSource(drain)

	if drain.deadlineReached() {
		err = errors.Join(err, ErrShutdownDeadline)
	}
	if drain.shuttingDown() {
		log.Debug("shutdown complete")
	}
	return err
}

// runDataPipeline runs dataPipeline with the intake context and maps what it sends on the drain
// context. The channel is closed only when dataPipeline reports that nothing can send on it any
// more; otherwise the mapping stops when the drain context is done. When the drain context is done
// before dataPipeline returns, runDataPipeline returns without waiting for it and returned is false.
func (p *Pipeline) runDataPipeline(intake context.Context, drain *drainer, dataPipeline dataPipeline) (returned bool, err error) {
	log := logger.FromContext(intake).WithName(loggerName)
	channel := make(chan source.Data)

	// mappingDone closes when the mapping goroutine finishes consuming the channel.
	mappingDone := make(chan struct{})
	go func() {
		log.Trace("starting data mapping process")
		p.mappingData(drain.ctx, channel)
		log.Trace("closing data mapping process")
		close(mappingDone)
	}()

	type outcome struct {
		canClose bool
		err      error
	}
	outcomes := make(chan outcome, 1)
	go func() {
		canClose, err := dataPipeline(intake, channel)
		outcomes <- outcome{canClose: canClose, err: err}
	}()

	select {
	case result := <-outcomes:
		returned, err = true, result.err
		if result.canClose {
			close(channel)
		} else {
			// something may still send on the channel: the mapping cannot wait for it to close
			drain.cancel(context.Canceled)
		}
	case <-drain.ctx.Done():
		log.Warn("data source still running at the shutdown deadline, leaving it behind")
	}

	<-mappingDone
	return returned, err
}

// closeSource closes the source when it implements source.ClosableSource, bounded by the drain
// context and given the time left before the deadline. A failure is logged: it does not change
// what was sent.
func (p *Pipeline) closeSource(drain *drainer) {
	log := logger.FromContext(drain.ctx).WithName(loggerName)
	closableSource, ok := p.source.(source.ClosableSource)
	if !ok {
		log.Debug("source does not implement ClosableSource, skipping close")
		return
	}

	log.Debug("closing source")
	if err := closableSource.Close(drain.ctx, drain.timeLeft()); err != nil {
		log.Error("error closing source", "error", err)
	}
}

// mappingData consumes channel entries, runs every mapper registered for their type that
// the entry targets, and forwards the results. It returns when the channel is closed or ctx,
// the drain context, is done.
func (p *Pipeline) mappingData(ctx context.Context, channel <-chan source.Data) {
	log := logger.FromContext(ctx).WithName(loggerName)
	for {
		select {
		case <-ctx.Done():
			log.Debug("pipeline cancelled from context", "error", ctx.Err())
			return
		case data, ok := <-channel:
			if !ok {
				return
			}
			dataMappers := p.mappers[data.Type]
			if len(dataMappers) == 0 {
				log.Debug("data type not mapped, skipping", "type", data.Type)
				continue
			}

			for _, dataMapper := range targetedMappers(log, data, dataMappers) {
				p.applyMapper(ctx, data, dataMapper)
			}
		}
	}
}

// targetedMappers selects the mappers data targets among dataMappers, the mappers registered
// for its type. A nil data.Mappings selects every mapper. Otherwise the mappers it names are
// selected, in registration order and each once; a name matching no mapper of the type is
// reported and ignored. A non-nil empty data.Mappings is a source bug: it is reported and
// selects nothing, because rendering every mapping for data meant for none could write items
// built from a payload their templates were not written for.
func targetedMappers(log logger.Logger, data source.Data, dataMappers []DataMapper) []DataMapper {
	if data.Mappings == nil {
		return dataMappers
	}

	if len(data.Mappings) == 0 {
		log.Error("source emitted data targeting no mapping, dropping it", "type", data.Type, "operation", data.Operation.String())
		return nil
	}

	selected := make([]DataMapper, 0, len(data.Mappings))
	for _, dataMapper := range dataMappers {
		if slices.Contains(data.Mappings, dataMapper.Name) {
			selected = append(selected, dataMapper)
		}
	}

	targets := slices.Compact(slices.Sorted(slices.Values(data.Mappings)))
	for _, target := range targets {
		registered := slices.ContainsFunc(dataMappers, func(dataMapper DataMapper) bool { return dataMapper.Name == target })
		if !registered {
			log.Warn("data targets a mapping not registered for its type, ignoring it", "type", data.Type, "mapping", target)
		}
	}

	return selected
}

// applyMapper renders data with dataMapper and forwards the result to the destination.
// A failure is logged and stops only this mapping, so the other mappings registered
// for the same type still run.
func (p *Pipeline) applyMapper(ctx context.Context, data source.Data, dataMapper DataMapper) {
	log := logger.FromContext(ctx).WithName(loggerName)

	// every template of this mapping, on upsert and on delete, works on a private copy of the
	// payload: data is a value parameter, so the copy never reaches the other mappings.
	data.Values = copyValues(data.Values)

	log.Trace("sending data", "type", data.Type, "mapping", dataMapper.Name, "operation", data.Operation.String())
	dataToSend := &destination.Data{
		APIVersion:    dataMapper.APIVersion,
		ItemFamily:    dataMapper.ItemFamily,
		OperationTime: data.Timestamp(),
	}
	parentResourceInfo := mapper.ParentItemInfo{
		APIVersion: dataMapper.APIVersion,
		ItemFamily: dataMapper.ItemFamily,
	}
	switch data.Operation {
	case source.DataOperationUpsert:
		// the guard runs after the target selection of mappingData, so it only ever sees
		// payloads meant for its mapping
		create, err := dataMapper.Mapper.ShouldCreate(data.Values)
		if err != nil {
			log.Error("error evaluating createIf", "type", data.Type, "mapping", dataMapper.Name, "error", err)
			return
		}
		if !create {
			log.Trace("mapping declined payload", "type", data.Type, "mapping", dataMapper.Name)
			return
		}

		output, extra, err := dataMapper.Mapper.ApplyTemplates(data.Values, parentResourceInfo)
		if err != nil {
			log.Error("error applying mapper templates", "type", data.Type, "mapping", dataMapper.Name, "error", err)
			return
		}
		dataToSend.Name = output.Identifier
		if output.Metadata != nil {
			dataToSend.Metadata = output.Metadata
		}
		dataToSend.Data = output.Spec
		if err := p.destination.SendData(ctx, dataToSend); err != nil {
			log.Error("error sending data to destination", "type", data.Type, "mapping", dataMapper.Name, "error", err)
			return
		}
		p.upsertExtraMappedData(ctx, data, extra)
	case source.DataOperationDelete:
		// the createIf guard is deliberately not evaluated on delete: delete payloads are frequently
		// id-only, so a guard written against the full payload could not run on them, and deleting an
		// item that was never created is inert. The azure source applies the same rule to its
		// sub-types, see subTypesToEmit in internal/source/azure/subtypes.go.
		identifier, extra, err := dataMapper.Mapper.ApplyIdentifierTemplate(data.Values)
		dataToSend.Name = identifier
		if err != nil {
			log.Error("error applying mapper templates", "type", data.Type, "mapping", dataMapper.Name, "error", err)
			return
		}
		if err := p.destination.DeleteData(ctx, dataToSend); err != nil {
			log.Error("error deleting data from destination", "type", data.Type, "mapping", dataMapper.Name, "error", err)
			return
		}
		p.deleteExtraMappedData(ctx, data, extra)
	}

	log.Trace("data sent", "type", data.Type, "mapping", dataMapper.Name, "operation", data.Operation.String())
}

// copyValues returns a deep copy of a source payload. Templates may write into their input with
// the set function, which stores values in place, and several mappings can render the same
// payload: each mapping must render the payload its source emitted, not one an earlier mapping
// modified. The copy recurses into every map[string]any, []any and []map[string]any at any depth,
// the containers a template can reach and write into. Every other value is assigned as is: it is
// a scalar, or a typed value such as map[string]float64 that set cannot write into, because set
// only accepts a map[string]any. A nil payload returns nil.
func copyValues(values map[string]any) map[string]any {
	if values == nil {
		return nil
	}

	copied := make(map[string]any, len(values))
	for key, value := range values {
		copied[key] = copyValue(value)
	}
	return copied
}

// copyValue deep-copies the containers copyValues recurses into and returns any other value as is.
func copyValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return copyValues(typed)
	case []any:
		if typed == nil {
			return typed
		}
		copied := make([]any, len(typed))
		for i, element := range typed {
			copied[i] = copyValue(element)
		}
		return copied
	case []map[string]any:
		if typed == nil {
			return typed
		}
		copied := make([]map[string]any, len(typed))
		for i, element := range typed {
			copied[i] = copyValues(element)
		}
		return copied
	default:
		return value
	}
}

func (p *Pipeline) upsertExtraMappedData(ctx context.Context, data source.Data, extra []mapper.ExtraMappedData) {
	log := logger.FromContext(ctx).WithName(loggerName)
	for _, extraOutput := range extra {
		extraDataToSend := &destination.Data{
			APIVersion:    extraOutput.APIVersion,
			ItemFamily:    extraOutput.ItemFamily,
			OperationTime: data.Timestamp(),
			Name:          extraOutput.Identifier,
			Data:          extraOutput.Spec,
		}
		log.Trace("sending data", "type", extraOutput.ItemFamily, "operation", data.Operation.String())
		if err := p.destination.SendData(ctx, extraDataToSend); err != nil {
			log.Error("error sending extra data to destination", "type", extraOutput.ItemFamily, "error", err)
			continue
		}
	}
}

func (p *Pipeline) deleteExtraMappedData(ctx context.Context, data source.Data, extra []mapper.ExtraMappedData) {
	log := logger.FromContext(ctx).WithName(loggerName)

	if len(extra) > 0 {
		for _, extraIdentifier := range extra {
			extraDataToDelete := &destination.Data{
				APIVersion:    extraIdentifier.APIVersion,
				ItemFamily:    extraIdentifier.ItemFamily,
				OperationTime: data.Timestamp(),
				Name:          extraIdentifier.Identifier,
			}
			log.Trace("sending data", "type", extraDataToDelete.ItemFamily, "operation", data.Operation.String())
			if err := p.destination.DeleteData(ctx, extraDataToDelete); err != nil {
				log.Error("error deleting extra data from destination", "type", extraDataToDelete.ItemFamily, "error", err)
				continue
			}
		}
	}
}
