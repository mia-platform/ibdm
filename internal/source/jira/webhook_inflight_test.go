// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/source"
)

// stillRunning is how long a test watches a wait that must not return yet.
const stillRunning = 100 * time.Millisecond

// waitInBackground starts group.Wait and returns the channel that receives its result.
func waitInBackground(t *testing.T, group *inflight.Group) <-chan error {
	t.Helper()

	waited := make(chan error, 1)
	go func() { waited <- group.Wait(t.Context()) }()
	return waited
}

// requireWaiting checks that the wait on waited has not returned within stillRunning, then
// lets the held requests go on with release and checks that the wait returns without error.
func requireWaiting(t *testing.T, waited <-chan error, release func()) {
	t.Helper()

	select {
	case err := <-waited:
		t.Fatalf("the wait returned while the work was running: %v", err)
	case <-time.After(stillRunning):
	}

	release()
	select {
	case err := <-waited:
		require.NoError(t, err)
	case <-time.After(promptly):
		t.Fatal("the wait did not return after the work ended")
	}
}

func TestWebhookStopWaitsForADeliveryInProgress(t *testing.T) {
	t.Parallel()

	h := newInflightWebhookHarness(t, webhookRoutes(), webhookTypes())
	group := new(inflight.Group)
	handlerCtx := inflight.WithGroup(h.ctx, group)
	release := h.holdRequests()

	body := projectEvent(eventProjectUpdated, testProjectID, testProjectKey)
	require.NoError(t, h.stream.handle(h.ctx, handlerCtx, sign(body), []byte(body)))
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond)

	requireWaiting(t, waitInBackground(t, group), release)
	assert.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()),
		"the delivery ends before the wait returns")
}

func TestWebhookStopWaitsForARunningRecompute(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}
	h := newInflightWebhookHarness(t, webhookRoutes(), types)
	group := new(inflight.Group)
	handlerCtx := inflight.WithGroup(h.ctx, group)

	h.stream.recomputes.schedule(handlerCtx, jiraProject{ID: testProjectID, Key: testProjectKey}, recomputeRequest{signals: true})
	release := h.holdRequests()
	h.clock.advance(h.src.webhook.recomputeDelay)
	h.clock.settle()
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond)

	requireWaiting(t, waitInBackground(t, group), release)
	assert.Equal(t, []sent{{qualitySignalsType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()),
		"the recompute ends before the wait returns")
}

func TestWebhookStopDropsAPendingRecompute(t *testing.T) {
	t.Parallel()

	h := newInflightWebhookHarness(t, webhookRoutes(), webhookTypes())
	group := new(inflight.Group)
	handlerCtx := inflight.WithGroup(h.ctx, group)

	body := issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey)
	require.NoError(t, h.stream.handle(h.ctx, handlerCtx, sign(body), []byte(body)))

	waitCtx, cancel := context.WithTimeout(t.Context(), promptly)
	defer cancel()
	require.NoError(t, group.Wait(waitCtx), "a recompute waiting for its delay is not waited for")
	require.Equal(t, 1, h.pending(), "the delivery asked for a recompute")
	assert.Equal(t, []sent{{issueType, source.DataOperationDelete, nil}}, emissionsOf(h.emitted()))
	before := len(h.requests())

	// The pipeline closes the results channel once the server has stopped: a send after this
	// panics and fails the test.
	close(h.results)

	h.clock.advance(h.src.webhook.recomputeDelay)
	h.clock.settle()
	require.NoError(t, h.stream.handle(h.ctx, handlerCtx, sign(body), []byte(body)), "a delivery after the stop is still answered")

	assert.Zero(t, h.pending())
	assert.Empty(t, h.requests()[before:], "neither the recompute nor the delivery reads anything")
	assert.Len(t, entriesWithMessage(t, h.logs.String(), "shutting down, background work not started"), 2,
		"the recompute and the delivery are refused")
}

func TestWebhookDeliveryStopsWithTheHandlerContext(t *testing.T) {
	t.Parallel()

	h := newInflightWebhookHarness(t, webhookRoutes(), webhookTypes())
	group := new(inflight.Group)
	handlerCtx, cancelHandler := context.WithCancel(inflight.WithGroup(h.ctx, group))
	defer cancelHandler()
	release := h.holdRequests()
	defer release()

	body := issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey)
	require.NoError(t, h.stream.handle(h.ctx, handlerCtx, sign(body), []byte(body)))
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond)
	cancelHandler()

	waitCtx, cancel := context.WithTimeout(t.Context(), promptly)
	defer cancel()
	require.NoError(t, group.Wait(waitCtx), "the delivery did not stop with the handler context")
	assert.Empty(t, h.emitted())
	assert.Zero(t, h.pending())
}
