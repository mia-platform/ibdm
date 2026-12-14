// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package server

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
)

// trackedWork is the work a test webhook handler starts through inflight.Go: it signals started,
// then blocks until release is closed.
type trackedWork struct {
	started chan struct{}
	release chan struct{}
	ended   atomic.Bool
}

func newTrackedWork() *trackedWork {
	return &trackedWork{started: make(chan struct{}), release: make(chan struct{})}
}

func (w *trackedWork) handler(ctx context.Context, _ http.Header, _ []byte) error {
	inflight.Go(ctx, func(context.Context) {
		close(w.started)
		<-w.release
		w.ended.Store(true)
	})
	return nil
}

// postWebhook sends an empty POST to path on addr and requires a 204.
func postWebhook(t *testing.T, addr, path string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+path, strings.NewReader("payload"))
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusNoContent, response.StatusCode)
}

func TestStopWaitsForHandlerWork(t *testing.T) {
	t.Parallel()

	srv, _ := newTestServer(t)
	work := newTrackedWork()
	mustAddRoute(t, srv, http.MethodPost, "/webhook", work.handler)
	addr, errChan := startTestServer(t, srv)

	postWebhook(t, addr, "/webhook")
	receiveWithin(t, work.started, "the handler work to start")

	stopped := make(chan error, 1)
	go func() { stopped <- srv.Stop(t.Context()) }()

	select {
	case err := <-stopped:
		t.Fatalf("Stop returned while the handler work was running: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(work.release)
	require.NoError(t, receiveWithin(t, stopped, "Stop to return"))
	require.True(t, work.ended.Load(), "Stop returned before the handler work ended")
	require.NoError(t, receiveWithin(t, errChan, "Start to return"))
}

func TestStopDeadlineWhileHandlerWorkBlocks(t *testing.T) {
	t.Parallel()

	srv, _ := newTestServer(t)
	work := newTrackedWork()
	mustAddRoute(t, srv, http.MethodPost, "/webhook", work.handler)
	addr, errChan := startTestServer(t, srv)
	// Registered after startTestServer, so it runs before the Stop of its cleanup.
	t.Cleanup(func() { close(work.release) })

	postWebhook(t, addr, "/webhook")
	receiveWithin(t, work.started, "the handler work to start")

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := srv.Stop(ctx)
	require.ErrorIs(t, err, ErrServerShutdown)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, work.ended.Load())

	// The listeners are already closed: Start ends even though the work is still running.
	require.NoError(t, receiveWithin(t, errChan, "Start to return"))
}

func TestWebhookHandlerContextCarriesServerGroup(t *testing.T) {
	t.Parallel()

	srv, buffer := newTestServer(t)
	handlerCtx := make(chan context.Context, 1)
	mustAddRoute(t, srv, http.MethodPost, "/webhook", func(ctx context.Context, _ http.Header, _ []byte) error {
		handlerCtx <- ctx
		return nil
	})
	addr, errChan := startTestServer(t, srv)

	postWebhook(t, addr, "/webhook")
	ctx := receiveWithin(t, handlerCtx, "the handler context")

	require.NoError(t, srv.Stop(t.Context()))
	require.NoError(t, receiveWithin(t, errChan, "Start to return"))

	// The group in the handler context is the one Stop waited for: it refuses new work now.
	started := make(chan struct{})
	inflight.Go(ctx, func(context.Context) { close(started) })
	select {
	case <-started:
		t.Fatal("work started from a handler context after Stop")
	case <-time.After(100 * time.Millisecond):
	}
	require.Contains(t, buffer.String(), "background work not started")
}
