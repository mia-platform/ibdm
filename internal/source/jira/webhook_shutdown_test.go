// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/source"
)

// pendingDroppedMessage is the line logged when the stream stops with recomputes waiting for
// their delay.
const pendingDroppedMessage = "the webhook is stopping, the recomputes waiting for their delay are dropped"

// waitStopped waits until the debouncer of h has been stopped by the end of the stream context.
func (h *webhookHarness) waitStopped() {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		h.stream.recomputes.mu.Lock()
		defer h.stream.recomputes.mu.Unlock()
		return h.stream.recomputes.stopped
	}, promptly, time.Millisecond, "the end of the stream context stops the recomputes")
}

func TestWebhookStopLetsADeliveryInProgressFinish(t *testing.T) {
	t.Parallel()

	h := newInflightWebhookHarness(t, webhookRoutes(), webhookTypes())
	group := new(inflight.Group)
	handlerCtx := inflight.WithGroup(h.handlerCtx, group)
	release := h.holdRequests()

	body := projectEvent(eventProjectUpdated, testProjectID, testProjectKey)
	require.NoError(t, h.stream.handle(handlerCtx, sign(body), []byte(body)))
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond,
		"the delivery is reading Jira")

	h.cancel()
	h.waitStopped()

	requireWaiting(t, waitInBackground(t, group), release)
	assert.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()),
		"the delivery goes on after the stream context ends and sends its items")
}

func TestWebhookStopLetsARunningRecomputeFinish(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}
	h := newInflightWebhookHarness(t, webhookRoutes(), types)
	group := new(inflight.Group)
	handlerCtx := inflight.WithGroup(h.handlerCtx, group)

	h.stream.recomputes.schedule(handlerCtx, jiraProject{ID: testProjectID, Key: testProjectKey}, recomputeRequest{signals: true})
	release := h.holdRequests()
	h.clock.advance(h.src.webhook.recomputeDelay)
	h.clock.settle()
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond,
		"the recompute is reading Jira")

	h.cancel()
	h.waitStopped()

	requireWaiting(t, waitInBackground(t, group), release)
	assert.Equal(t, []sent{{qualitySignalsType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()),
		"the recompute goes on after the stream context ends and sends its items")
	assert.Empty(t, entriesWithMessage(t, h.logs.String(), pendingDroppedMessage),
		"a running recompute is not counted among the dropped ones")
}

func TestWebhookStopDropsTheRecomputesWaitingForTheirDelay(t *testing.T) {
	t.Parallel()

	h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
	h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
	h.deliver(issueEvent(eventIssueDeleted, 10010, testOtherProjectID, testOtherKey))
	h.emitted()
	require.Equal(t, 2, h.pending())
	before := len(h.requests())

	h.cancel()
	h.waitStopped()
	assert.Zero(t, h.pending())

	h.fire()
	assert.Empty(t, h.requests()[before:], "nothing is read for the dropped recomputes")
	assert.Empty(t, h.emitted(), "nothing is sent for the dropped recomputes")

	// The line is written right after the debouncer stops, in the goroutine that stops it.
	var entries []logEntry
	require.Eventually(t, func() bool {
		entries = entriesWithMessage(t, h.logs.String(), pendingDroppedMessage)
		return len(entries) > 0
	}, promptly, time.Millisecond, "the drop is logged")
	require.Len(t, entries, 1, "the drop is logged once")
	assert.Equal(t, "warn", entries[0]["@level"])
	assert.InDelta(t, 2, entries[0]["projects"], 0, "the line counts the projects")
	assert.NotContains(t, entries[0], "project", "the line names no project")
}

func TestWebhookDeliveryAfterTheStopIsProcessed(t *testing.T) {
	t.Parallel()

	h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
	h.cancel()
	h.waitStopped()

	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
	assert.Equal(t, []sent{{issueType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()),
		"the delivery is read and sent")
	assert.Zero(t, h.pending(), "the stopped debouncer drops the recompute the delivery asks for")
	assert.Len(t, entriesWithMessage(t, h.logs.String(), "the webhook is stopping, the recompute of the project is dropped"), 1)

	h.fire()
	assert.Empty(t, h.emitted(), "no recompute runs once the debouncer is stopped")
}
