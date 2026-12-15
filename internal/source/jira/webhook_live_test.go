// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// projectSearchRoute returns the route of the project search reading PROJ, answering the
// projects of bodies in turn, one per search.
func projectSearchRoute(bodies ...string) map[string][]fakeResponse {
	responses := make([]fakeResponse, 0, len(bodies))
	for _, body := range bodies {
		responses = append(responses, fakeResponse{body: projectSearchPage(0, true, json.RawMessage(body))})
	}
	return map[string][]fakeResponse{getRoute(projectSearchPath, projectSearchValues(testProjectKey)): responses}
}

// workRequests returns the requests among requests that read work items, worklogs or
// components: every request but the project reads.
func workRequests(requests []string) []string {
	var out []string
	for _, request := range requests {
		if strings.HasPrefix(request, projectSearchPath+"?") || strings.HasPrefix(request, projectPath+testProjectKey+"?") {
			continue
		}
		out = append(out, request)
	}
	return out
}

// deliverAsync hands body, signed, to the webhook without waiting for its background work.
func (h *webhookHarness) deliverAsync(body string) {
	h.t.Helper()
	require.NoError(h.t, h.stream.handle(h.handlerCtx, sign(body), []byte(body)))
}

// holdRequests makes every request to the fake Jira wait until the returned function is called.
func (h *webhookHarness) holdRequests() func() {
	h.fake.mu.Lock()
	defer h.fake.mu.Unlock()
	h.fake.hold = make(chan struct{})
	return func() {
		h.fake.mu.Lock()
		hold := h.fake.hold
		h.fake.hold = nil
		h.fake.mu.Unlock()
		close(hold)
	}
}

// nextRequest lets the requests held so far go on, holds the next ones, and waits until one of
// them, for path, is held.
func (h *webhookHarness) nextRequest(path string) {
	h.t.Helper()

	h.fake.mu.Lock()
	previous := h.fake.hold
	h.fake.hold = make(chan struct{})
	h.fake.mu.Unlock()
	close(previous)

	require.Eventually(h.t, func() bool {
		recorded := h.fake.recorded()
		return h.fake.currentInFlight() == 1 && recorded[len(recorded)-1].path == testAPIRoot+path
	}, promptly, time.Millisecond)
}

func TestWebhookNothingOfAProjectThatLeftIsRecomputed(t *testing.T) {
	t.Parallel()

	issueDelete := sent{issueType, source.DataOperationDelete, nil}

	testCases := map[string]struct {
		leaving string
		project string
		event   string
		// emissions is what the two deliveries of event emit: a deleted work item is deleted
		// whatever the status of its project.
		emissions []sent
	}{
		"work item deleted after the archive": {
			leaving:   eventProjectArchived,
			project:   projectWithStatus(true, false),
			event:     issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey),
			emissions: []sent{issueDelete, issueDelete},
		},
		"worklog created after the archive": {
			leaving: eventProjectArchived,
			project: projectWithStatus(true, false),
			event:   worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"),
		},
		"work item deleted after the move to the recycle bin": {
			leaving:   eventProjectSoftDeleted,
			project:   projectWithStatus(false, true),
			event:     issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey),
			emissions: []sent{issueDelete, issueDelete},
		},
		"worklog created after the move to the recycle bin": {
			leaving: eventProjectSoftDeleted,
			project: projectWithStatus(false, true),
			event:   worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"),
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(projectRoute(fakeResponse{body: tc.project})), webhookTypes())
			h.deliver(projectEvent(tc.leaving, testProjectID, testProjectKey))
			require.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()))
			before := len(h.requests())

			h.deliver(tc.event)
			h.deliver(tc.event)
			h.fire()
			assert.Equal(t, tc.emissions, emissionsOf(h.emitted()), "no signals or hours are written")
			for _, request := range workRequests(h.requests()[before:]) {
				assert.NotContains(t, request, searchPath, "nothing of the project is searched")
				assert.NotContains(t, request, worklogPath, "nothing of the project is searched")
			}
		})
	}
}

func TestWebhookNoMatchInAProjectThatLeft(t *testing.T) {
	t.Parallel()

	routes := webhookRoutes(
		projectRoute(fakeResponse{body: projectWithStatus(true, false)}),
		// The searches skip the work items of an archived project.
		membershipRoute(membershipQuery(defaultIssuesJQL), 0),
	)
	h := newWebhookHarness(t, routes, webhookTypes())
	h.deliver(projectEvent(eventProjectArchived, testProjectID, testProjectKey))
	h.emitted()
	before := len(h.requests())

	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
	assert.Empty(t, h.emitted(), "the work item is neither deleted nor written")
	assert.NotContains(t, h.requests()[before:], requestPath(searchPath, membershipValues(membershipQuery(defaultIssuesJQL))),
		"the work item is not matched")
	assert.Zero(t, h.pending(), "nothing is recomputed")
	h.fire()
	assert.Empty(t, h.emitted())
}

func TestWebhookArchiveWithoutProjectIDDropsThePendingRecompute(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}
	h := newWebhookHarness(t, webhookRoutes(), types)
	h.stream.recomputes.schedule(h.handlerCtx, jiraProject{ID: testProjectID, Key: testProjectKey}, recomputeRequest{signals: true, allMonths: true})
	require.Equal(t, 1, h.pending())

	h.deliver(`{"webhookEvent":"project_archived","project":{"key":"PROJ"}}`)
	assert.Zero(t, h.pending(), "the pending recompute is found by key")
	h.fire()
	assert.Empty(t, h.requests(), "nothing is recomputed")
	assert.Empty(t, h.emitted())
}

func TestWebhookProjectNotLiveWithoutItsEvent(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		project fakeResponse
		message string
	}{
		"archived":                 {project: fakeResponse{body: projectWithStatus(true, false)}, message: "the project is not live, nothing of it is recomputed or matched"},
		"in the recycle bin":       {project: fakeResponse{body: projectWithStatus(false, true)}, message: "the project is not live, nothing of it is recomputed or matched"},
		"not found or not visible": {project: fakeResponse{status: http.StatusNotFound}, message: "the project is not found or not visible, nothing of it is recomputed or matched"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(projectRoute(tc.project)), webhookTypes())
			h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
			require.Equal(t, 1, h.pending())
			before := len(h.requests())

			h.fire()
			assert.Empty(t, h.emitted(), "nothing is recomputed")
			assert.Equal(t, []string{requestPath(projectSearchPath, projectSearchValues(testProjectKey))}, h.requests()[before:],
				"only the project is read")
			entries := entriesWithMessage(t, h.logs.String(), tc.message)
			require.Len(t, entries, 1)
			assert.Equal(t, "debug", entries[0]["@level"])
			assert.Equal(t, testProjectKey, entries[0]["project"])
		})
	}
}

func TestWebhookRestoredProjectIsRecomputed(t *testing.T) {
	t.Parallel()

	routes := webhookRoutes(projectSearchRoute(projectWithStatus(true, false), projectWithStatus(false, false)))
	h := newWebhookHarness(t, routes, webhookTypes())
	h.deliver(projectEvent(eventProjectArchived, testProjectID, testProjectKey))
	h.deliver(projectEvent(eventProjectRestoredArchived, testProjectID, testProjectKey))
	data := h.emitted()
	require.Len(t, data, 2)
	assert.Equal(t, projectStatusLive, valueAt(t, data[1], "project.status"))

	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
	assert.Equal(t, []sent{{issueType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()), "the work item is matched")
	require.Equal(t, 1, h.pending())
	h.fire()
	assert.Equal(t, []sent{
		{qualitySignalsType, source.DataOperationUpsert, nil},
		{worklogTotalType, source.DataOperationUpsert, nil},
	}, emissionsOf(h.emitted()), "the signals and hours are recomputed")
}

func TestWebhookProjectLeavesDuringARecompute(t *testing.T) {
	t.Parallel()

	// The recompute reads the project live; the archive event, handled meanwhile, reads it
	// archived.
	routes := webhookRoutes(projectSearchRoute(projectWithStatus(false, false), projectWithStatus(true, false)))
	h := newWebhookHarness(t, routes, webhookTypes())
	h.stream.recomputes.schedule(h.handlerCtx, jiraProject{ID: testProjectID, Key: testProjectKey}, recomputeRequest{signals: true, allMonths: true})

	release := h.holdRequests()
	fired := make(chan struct{})
	go func() {
		h.fire()
		close(fired)
	}()
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond)
	h.deliverAsync(projectEvent(eventProjectArchived, testProjectID, testProjectKey))
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 2 }, promptly, time.Millisecond)
	release()

	select {
	case <-fired:
	case <-time.After(promptly):
		t.Fatal("the recompute did not end")
	}
	h.wait()
	data := h.emitted()
	require.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(data), "only the project is emitted")
	assert.Equal(t, projectStatusArchived, valueAt(t, data[0], "project.status"))
}

func TestWebhookProjectStatusUnreadable(t *testing.T) {
	t.Parallel()

	failing := webhookRoutes(projectRoute(fakeResponse{body: projectWithStatus(false, false)}),
		map[string][]fakeResponse{getRoute(projectSearchPath, projectSearchValues(testProjectKey)): {{status: http.StatusInternalServerError}}})

	t.Run("recompute", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, failing, webhookTypes())
		h.stream.recomputes.schedule(h.handlerCtx, jiraProject{ID: testProjectID, Key: testProjectKey}, recomputeRequest{signals: true, allMonths: true})
		h.fire()
		assert.Empty(t, h.emitted(), "nothing is recomputed")
		assert.Empty(t, workRequests(h.requests()))
		entries := entriesWithMessage(t, h.logs.String(), "the project cannot be read, its signals and hours are not recomputed")
		require.Len(t, entries, 1)
		assert.Equal(t, testProjectKey, entries[0]["project"])
	})

	t.Run("match", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, failing, webhookTypes())
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.emitted(), "the work item is neither deleted nor written")
		entries := entriesWithMessage(t, h.logs.String(), "the project of the work item cannot be read, the work item is not emitted")
		require.Len(t, entries, 1)
		assert.Equal(t, "10001", entries[0]["issue"])
		assert.Equal(t, 1, h.pending(), "the recompute, which reads the project again, is still asked for")
	})

	t.Run("deleted work item", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, failing, webhookTypes())
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		assert.Equal(t, []sent{{issueType, source.DataOperationDelete, nil}}, emissionsOf(h.emitted()),
			"the delete does not depend on the status")
		assert.Empty(t, h.requests(), "the project is not read before the delete")
		h.fire()
		assert.Empty(t, h.emitted(), "the recompute does not run without the status")
	})
}

func TestWebhookWorkItemNotFoundInAProjectThatLeftIsDeleted(t *testing.T) {
	t.Parallel()

	notFound := make(map[string][]fakeResponse)
	for key := range issueReadRoute(testIssueID, testIssueFields, "") {
		notFound[key] = []fakeResponse{{status: http.StatusNotFound}}
	}
	routes := webhookRoutes(projectRoute(fakeResponse{body: projectWithStatus(false, true)}), notFound)
	h := newWebhookHarness(t, routes, webhookTypes())

	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
	assert.Equal(t, []sent{{issueType, source.DataOperationDelete, nil}}, emissionsOf(h.emitted()),
		"Jira tells the work item is gone, whatever the status of its project")
	h.fire()
	assert.Empty(t, h.emitted(), "nothing of the project is recomputed")
}

func TestWebhookProjectLeavesDuringAMatch(t *testing.T) {
	t.Parallel()

	// The match reads the project live; the archive event, handled meanwhile, reads it archived.
	routes := webhookRoutes(projectSearchRoute(projectWithStatus(false, false), projectWithStatus(true, false)))
	h := newWebhookHarness(t, routes, webhookTypes())

	release := h.holdRequests()
	h.deliverAsync(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond)
	h.nextRequest(projectSearchPath)
	h.nextRequest(searchPath)
	h.deliverAsync(projectEvent(eventProjectArchived, testProjectID, testProjectKey))
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 2 }, promptly, time.Millisecond)
	release()

	h.wait()
	data := h.emitted()
	require.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(data), "the work item is not emitted")
	assert.Equal(t, projectStatusArchived, valueAt(t, data[0], "project.status"))
	assert.Len(t, entriesWithMessage(t, h.logs.String(), "the project left the live status meanwhile, the item is not emitted"), 1)
}
