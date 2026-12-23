// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/destination"
	fakedestination "github.com/mia-platform/ibdm/internal/destination/fake"
	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/server"
	"github.com/mia-platform/ibdm/internal/source"
	fakesource "github.com/mia-platform/ibdm/internal/source/fake"
)

const (
	// testWait bounds every wait of these tests; reaching it means the pipeline is stuck.
	testWait = 5 * time.Second
	// longGracePeriod is never reached by the tests that use it.
	longGracePeriod = 10 * time.Second
	// shortGracePeriod is reached on purpose.
	shortGracePeriod = 50 * time.Millisecond
)

var otherType1 = source.Data{
	Type:      "type1",
	Operation: source.DataOperationUpsert,
	Values: map[string]any{
		"id":     "item4",
		"field1": "value4",
		"field2": "value5",
	},
	Time: testTime,
}

// closeRecorder counts the Close calls of a source and forwards them to inner.
type closeRecorder struct {
	inner source.ClosableSource

	mu      sync.Mutex
	calls   int
	timeout time.Duration
}

func (r *closeRecorder) record(ctx context.Context, timeout time.Duration) error {
	r.mu.Lock()
	r.calls++
	r.timeout = timeout
	r.mu.Unlock()
	return r.inner.Close(ctx, timeout)
}

func (r *closeRecorder) closeCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *closeRecorder) lastTimeout() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.timeout
}

var (
	_ source.EventSource    = &recordingEventSource{}
	_ source.ClosableSource = &recordingEventSource{}
)

// recordingEventSource is an event source that records its Close calls.
type recordingEventSource struct {
	source.EventSource
	*closeRecorder
}

func newRecordingEventSource(inner fakesource.FakeEventSource) *recordingEventSource {
	return &recordingEventSource{EventSource: inner, closeRecorder: &closeRecorder{inner: inner}}
}

func (s *recordingEventSource) Close(ctx context.Context, timeout time.Duration) error {
	return s.record(ctx, timeout)
}

var (
	_ source.SyncableSource = &recordingSyncableSource{}
	_ source.ClosableSource = &recordingSyncableSource{}
)

// recordingSyncableSource is a syncable source that records its Close calls.
type recordingSyncableSource struct {
	source.SyncableSource
	*closeRecorder
}

func newRecordingSyncableSource(inner fakesource.FakeSyncableSource) *recordingSyncableSource {
	return &recordingSyncableSource{SyncableSource: inner, closeRecorder: &closeRecorder{inner: inner}}
}

func (s *recordingSyncableSource) Close(ctx context.Context, timeout time.Duration) error {
	return s.record(ctx, timeout)
}

var _ source.SyncableSource = syncSourceFunc(nil)

// syncSourceFunc is a syncable source running the function itself.
type syncSourceFunc func(ctx context.Context, results chan<- source.Data) error

func (f syncSourceFunc) StartSyncProcess(ctx context.Context, _ map[string]source.MappingExtras, results chan<- source.Data) error {
	return f(ctx, results)
}

var _ source.WebhookSource = webhookSetupFunc(nil)

// webhookSetupFunc is a webhook source whose setup fails with the error of the function.
type webhookSetupFunc func(ctx context.Context) error

func (f webhookSetupFunc) GetWebhook(ctx context.Context, _ map[string]source.MappingExtras, _ chan<- source.Data) (source.Webhook, error) {
	return source.Webhook{}, f(ctx)
}

// sendAll sends items on results in order, giving up when ctx is done.
func sendAll(ctx context.Context, results chan<- source.Data, items ...source.Data) error {
	for _, item := range items {
		select {
		case results <- item:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

var _ destination.Sender = &blockingDestination{}

// blockingDestination holds every call until release is closed or the context of the call is
// done. entered is closed by the first call.
type blockingDestination struct {
	entered   chan struct{}
	enterOnce sync.Once
	release   chan struct{}

	mu   sync.Mutex
	sent []*destination.Data
}

func newBlockingDestination() *blockingDestination {
	return &blockingDestination{entered: make(chan struct{}), release: make(chan struct{})}
}

func (d *blockingDestination) SendData(ctx context.Context, data *destination.Data) error {
	d.enterOnce.Do(func() { close(d.entered) })
	select {
	case <-d.release:
	case <-ctx.Done():
		return ctx.Err()
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent = append(d.sent, data)
	return nil
}

func (d *blockingDestination) DeleteData(ctx context.Context, data *destination.Data) error {
	return d.SendData(ctx, data)
}

func (d *blockingDestination) sentNames() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	names := make([]string, 0, len(d.sent))
	for _, data := range d.sent {
		names = append(names, data.Name)
	}
	return names
}

var _ server.Server = &trackingServer{}

// trackingServer is a server whose deliveries run the webhook handler with an inflight group in
// its context, as the real server does, and whose Stop waits for that group.
type trackingServer struct {
	appCtx  context.Context
	group   inflight.Group
	handler func(ctx context.Context, headers http.Header, body []byte) error

	started  chan struct{}
	stopped  chan struct{}
	stopOnce sync.Once
	// failure makes Start return the error sent on it, as a server failing on its own.
	failure chan error

	mu    sync.Mutex
	stops int
}

func newTrackingServer() *trackingServer {
	return &trackingServer{started: make(chan struct{}), stopped: make(chan struct{}), failure: make(chan error)}
}

// creator returns the server creator of a pipeline, which records the application context.
func (s *trackingServer) creator(ctx context.Context) (server.Server, error) {
	s.appCtx = ctx
	return s, nil
}

func (s *trackingServer) AddRoute(_ string, _ string, handler func(ctx context.Context, headers http.Header, body []byte) error) error {
	s.handler = handler
	return nil
}

func (s *trackingServer) Start() error {
	close(s.started)
	select {
	case <-s.stopped:
		return nil
	case err := <-s.failure:
		return err
	}
}

func (s *trackingServer) StartAsync() <-chan error {
	errorChan := make(chan error, 1)
	go func() {
		errorChan <- s.Start()
		close(errorChan)
	}()
	return errorChan
}

func (s *trackingServer) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.stops++
	s.mu.Unlock()

	s.stopOnce.Do(func() { close(s.stopped) })
	return s.group.Wait(ctx)
}

func (s *trackingServer) stopCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stops
}

// deliver runs the webhook handler as the server does for one request.
func (s *trackingServer) deliver() error {
	return s.handler(inflight.WithGroup(s.appCtx, &s.group), nil, nil)
}

// receive waits for the result of a pipeline run.
func receive(t *testing.T, result <-chan error) error {
	t.Helper()

	select {
	case err := <-result:
		return err
	case <-time.After(testWait):
		require.FailNow(t, "the pipeline did not return")
		return nil
	}
}

// waitFor waits for done to close.
func waitFor(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(testWait):
		require.FailNow(t, "timed out waiting: "+what)
	}
}

func TestSyncInterruptedSendsWhatWasRead(t *testing.T) {
	t.Parallel()

	destination := newBlockingDestination()
	walkReturned := make(chan struct{})
	syncSource := syncSourceFunc(func(ctx context.Context, results chan<- source.Data) error {
		defer close(walkReturned)
		return sendAll(ctx, results, type1, otherType1)
	})
	pipeline, err := New(t.Context(), syncSource, testMappers(t, nil), destination)
	require.NoError(t, err)
	pipeline.gracePeriod = longGracePeriod

	intake, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- pipeline.Sync(intake) }()

	// the first item is in the destination, the second one is waiting to be read
	waitFor(t, destination.entered, "the first item")
	cancel()
	waitFor(t, walkReturned, "the walk to stop")
	close(destination.release)

	err = receive(t, result)
	require.ErrorIs(t, err, ErrInterrupted)
	assert.NotErrorIs(t, err, ErrShutdownDeadline)
	assert.Equal(t, []string{"item1"}, destination.sentNames(), "the item read before the cancellation is sent")
}

func TestSyncInterruptedKeepsTheSourceError(t *testing.T) {
	t.Parallel()

	syncSource := syncSourceFunc(func(ctx context.Context, _ chan<- source.Data) error {
		<-ctx.Done()
		return assert.AnError
	})
	pipeline, err := New(t.Context(), syncSource, testMappers(t, nil), fakedestination.NewFakeDestination(t))
	require.NoError(t, err)

	intake, cancel := context.WithCancel(t.Context())
	cancel()

	err = pipeline.Sync(intake)
	require.ErrorIs(t, err, ErrInterrupted)
	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, "interrupted: "+assert.AnError.Error(), err.Error())
}

func TestSyncCancelledAfterTheWalkDrains(t *testing.T) {
	t.Parallel()

	destination := newBlockingDestination()
	walkReturned := make(chan struct{})
	syncSource := syncSourceFunc(func(ctx context.Context, results chan<- source.Data) error {
		defer close(walkReturned)
		return sendAll(ctx, results, type1)
	})
	pipeline, err := New(t.Context(), syncSource, testMappers(t, nil), destination)
	require.NoError(t, err)
	pipeline.gracePeriod = longGracePeriod

	intake, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- pipeline.Sync(intake) }()

	waitFor(t, destination.entered, "the item")
	waitFor(t, walkReturned, "the walk to end")
	cancel()
	close(destination.release)

	require.NoError(t, receive(t, result), "a walk that ended before the cancellation is not interrupted")
	assert.Equal(t, []string{"item1"}, destination.sentNames())
}

func TestSyncDeadlineWhileSending(t *testing.T) {
	t.Parallel()

	destination := newBlockingDestination()
	walkReturned := make(chan struct{})
	syncSource := syncSourceFunc(func(ctx context.Context, results chan<- source.Data) error {
		defer close(walkReturned)
		return sendAll(ctx, results, type1)
	})
	pipeline, err := New(t.Context(), syncSource, testMappers(t, nil), destination)
	require.NoError(t, err)
	pipeline.gracePeriod = shortGracePeriod

	intake, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- pipeline.Sync(intake) }()

	waitFor(t, destination.entered, "the item")
	waitFor(t, walkReturned, "the walk to end")
	cancel()

	err = receive(t, result)
	require.ErrorIs(t, err, ErrShutdownDeadline)
	assert.NotErrorIs(t, err, ErrInterrupted)
	assert.Empty(t, destination.sentNames())
}

func TestSyncDeadlineWithASourceIgnoringCancellation(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	syncSource := syncSourceFunc(func(context.Context, chan<- source.Data) error {
		<-block
		return nil
	})
	pipeline, err := New(t.Context(), syncSource, testMappers(t, nil), fakedestination.NewFakeDestination(t))
	require.NoError(t, err)
	pipeline.gracePeriod = shortGracePeriod

	intake, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- pipeline.Sync(intake) }()
	cancel()

	err = receive(t, result)
	require.ErrorIs(t, err, ErrShutdownDeadline)
	require.ErrorIs(t, err, ErrInterrupted, "a source still reading at the deadline was interrupted")
}

func TestWebhookSetupFailure(t *testing.T) {
	t.Parallel()

	errSource := errors.New("fake source")
	wrappedCancellation := fmt.Errorf("%w: the webhook was not set up: %w", errSource, context.Canceled)

	testCases := map[string]struct {
		cancelled   bool
		setupErr    error
		expectedErr error
	}{
		"interrupted by the cancellation is a normal stop": {
			cancelled: true,
			setupErr:  wrappedCancellation,
		},
		"a real failure is returned even when the pipeline is cancelled": {
			cancelled:   true,
			setupErr:    assert.AnError,
			expectedErr: assert.AnError,
		},
		"a cancellation the pipeline did not ask for is returned": {
			setupErr:    wrappedCancellation,
			expectedErr: errSource,
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			intake, cancel := context.WithCancel(t.Context())
			defer cancel()
			webhookSource := webhookSetupFunc(func(ctx context.Context) error {
				if test.cancelled {
					cancel()
					<-ctx.Done()
				}
				return test.setupErr
			})
			pipeline, err := New(t.Context(), webhookSource, testMappers(t, nil), fakedestination.NewFakeDestination(t))
			require.NoError(t, err)
			srv := newTrackingServer()
			pipeline.serverCreator = srv.creator

			result := make(chan error, 1)
			go func() { result <- pipeline.Start(intake) }()

			require.ErrorIs(t, receive(t, result), test.expectedErr)
			assert.Nil(t, srv.handler, "no route is registered")
			select {
			case <-srv.started:
				assert.Fail(t, "the server was started")
			default:
			}
		})
	}
}

func TestWebhookDrainsTrackedWork(t *testing.T) {
	t.Parallel()

	destination := fakedestination.NewFakeDestination(t)
	workStarted := make(chan struct{})
	releaseWork := make(chan struct{})
	webhookSource := fakesource.NewFakeUnclosableWebhookSource(t, http.MethodPost, "/webhook", func(ctx context.Context, _ map[string]source.MappingExtras, results chan<- source.Data) error {
		inflight.Go(ctx, func(ctx context.Context) {
			close(workStarted)
			<-releaseWork
			select {
			case results <- type1:
			case <-ctx.Done():
			}
		})
		return nil
	})
	pipeline, err := New(t.Context(), webhookSource, testMappers(t, nil), destination)
	require.NoError(t, err)
	pipeline.gracePeriod = longGracePeriod
	srv := newTrackingServer()
	pipeline.serverCreator = srv.creator

	intake, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- pipeline.Start(intake) }()

	waitFor(t, srv.started, "the server to start")
	require.NoError(t, srv.deliver())
	waitFor(t, workStarted, "the webhook work")
	cancel()

	require.Eventually(t, func() bool { return srv.stopCalls() == 1 }, testWait, time.Millisecond, "the server is stopped")
	select {
	case err := <-result:
		require.FailNow(t, "the pipeline returned while the webhook work was running", "error: %v", err)
	default:
	}
	close(releaseWork)

	require.NoError(t, receive(t, result))
	assert.Len(t, destination.SentData, 1, "the item of the webhook work is sent")
	assert.Equal(t, 1, srv.stopCalls())
}

func TestWebhookDeadlineLeavesTheChannelOpen(t *testing.T) {
	t.Parallel()

	workStarted := make(chan struct{})
	releaseWork := make(chan struct{})
	workDone := make(chan struct{})
	var results chan<- source.Data
	webhookSource := fakesource.NewFakeUnclosableWebhookSource(t, http.MethodPost, "/webhook", func(ctx context.Context, _ map[string]source.MappingExtras, channel chan<- source.Data) error {
		results = channel
		inflight.Go(ctx, func(ctx context.Context) {
			defer close(workDone)
			close(workStarted)
			<-releaseWork
			select {
			case channel <- type1:
			case <-ctx.Done():
			}
		})
		return nil
	})
	pipeline, err := New(t.Context(), webhookSource, testMappers(t, nil), fakedestination.NewFakeDestination(t))
	require.NoError(t, err)
	pipeline.gracePeriod = shortGracePeriod
	srv := newTrackingServer()
	pipeline.serverCreator = srv.creator

	intake, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- pipeline.Start(intake) }()

	waitFor(t, srv.started, "the server to start")
	require.NoError(t, srv.deliver())
	waitFor(t, workStarted, "the webhook work")
	cancel()

	err = receive(t, result)
	require.ErrorIs(t, err, ErrShutdownDeadline)
	assert.Equal(t, 1, srv.stopCalls())
	assert.NotPanics(t, func() {
		select {
		case results <- type1:
			assert.Fail(t, "something still reads the channel")
		default:
		}
	}, "the channel stays open while the webhook work may still send")

	close(releaseWork)
	waitFor(t, workDone, "the webhook work to end on the drain context")
}

func TestServerCreatorError(t *testing.T) {
	t.Parallel()

	eventSource := newRecordingEventSource(fakesource.NewFakeEventSource(t, nil, make(chan<- struct{})))
	pipeline, err := New(t.Context(), eventSource, testMappers(t, nil), fakedestination.NewFakeDestination(t))
	require.NoError(t, err)
	pipeline.serverCreator = func(context.Context) (server.Server, error) {
		return nil, assert.AnError
	}

	require.ErrorIs(t, pipeline.Start(t.Context()), assert.AnError)
	assert.Equal(t, 1, eventSource.closeCalls(), "the source is closed even when the pipeline cannot start")
}

func TestWebhookServerFailureBoundsTheWait(t *testing.T) {
	t.Parallel()

	workStarted := make(chan struct{})
	releaseWork := make(chan struct{})
	workDone := make(chan struct{})
	var results chan<- source.Data
	webhookSource := fakesource.NewFakeUnclosableWebhookSource(t, http.MethodPost, "/webhook", func(ctx context.Context, _ map[string]source.MappingExtras, channel chan<- source.Data) error {
		results = channel
		inflight.Go(ctx, func(ctx context.Context) {
			defer close(workDone)
			close(workStarted)
			<-releaseWork
			select {
			case channel <- type1:
			case <-ctx.Done():
			}
		})
		return nil
	})
	pipeline, err := New(t.Context(), webhookSource, testMappers(t, nil), fakedestination.NewFakeDestination(t))
	require.NoError(t, err)
	pipeline.gracePeriod = shortGracePeriod
	srv := newTrackingServer()
	pipeline.serverCreator = srv.creator

	// the intake context is never cancelled: only the server failure stops the pipeline
	result := make(chan error, 1)
	go func() { result <- pipeline.Start(t.Context()) }()

	waitFor(t, srv.started, "the server to start")
	require.NoError(t, srv.deliver())
	waitFor(t, workStarted, "the webhook work")
	srv.failure <- assert.AnError

	err = receive(t, result)
	require.ErrorIs(t, err, assert.AnError, "the server failure is returned")
	require.ErrorIs(t, err, ErrShutdownDeadline, "the webhook work did not end within the grace period")
	assert.Equal(t, 1, srv.stopCalls())
	assert.NotPanics(t, func() {
		select {
		case results <- type1:
			assert.Fail(t, "something still reads the channel")
		default:
		}
	}, "the channel stays open while the webhook work may still send")

	close(releaseWork)
	waitFor(t, workDone, "the webhook work to end on the drain context")
}
