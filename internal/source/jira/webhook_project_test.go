// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// projectWithStatus returns the project PROJ as Jira Cloud returns it, archived or in the
// recycle bin as told, with its lead, which the source drops.
func projectWithStatus(archived, deleted bool) string {
	return fmt.Sprintf(`{"self":"https://example.atlassian.net/rest/api/2/project/10000","id":"10000","key":"PROJ",
		"name":"My Project","projectTypeKey":"software","lead":{"accountId":"my-account-id","displayName":"My User"},
		"archived":%t,"deleted":%t}`, archived, deleted)
}

// projectRoute returns the route of the project PROJ answering body. The project search
// answers from it.
func projectRoute(response fakeResponse) map[string][]fakeResponse {
	return map[string][]fakeResponse{getRoute(projectPath+testProjectKey, nil): {response}}
}

// withPendingRecompute asks for a recompute of the signals and hours of PROJ, as a work item
// event of the project does while it is live.
func withPendingRecompute(t *testing.T, h *webhookHarness) {
	t.Helper()

	h.stream.recomputes.schedule(jiraProject{ID: testProjectID, Key: testProjectKey}, recomputeRequest{signals: true, allMonths: true})
	require.Equal(t, 1, h.pending())
}

func TestWebhookProjectLifecycle(t *testing.T) {
	t.Parallel()

	projectSearch := requestPath(projectSearchPath, projectSearchValues(testProjectKey))

	testCases := map[string]struct {
		event         string
		body          string
		status        string
		keepsPending  bool
		recomputeRuns bool
	}{
		"archived": {
			event:  eventProjectArchived,
			body:   projectWithStatus(true, false),
			status: projectStatusArchived,
		},
		"restored from the archive": {
			event:        eventProjectRestoredArchived,
			body:         projectWithStatus(false, false),
			status:       projectStatusLive,
			keepsPending: true,
		},
		"moved to the recycle bin": {
			event:  eventProjectSoftDeleted,
			body:   projectWithStatus(false, true),
			status: projectStatusDeleted,
		},
		"restored from the recycle bin": {
			event:        eventProjectRestoredDeleted,
			body:         projectWithStatus(false, false),
			status:       projectStatusLive,
			keepsPending: true,
		},
		"updated while archived": {
			event:  eventProjectUpdated,
			body:   projectWithStatus(true, false),
			status: projectStatusArchived,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(projectRoute(fakeResponse{body: tc.body})), webhookTypes())
			withPendingRecompute(t, h)
			before := len(h.requests())

			h.deliver(projectEvent(tc.event, testProjectID, testProjectKey))
			assert.Equal(t, []string{projectSearch}, h.requests()[before:], "the project is read again with every status")
			data := h.emitted()
			require.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(data), "nothing is deleted")
			assert.Equal(t, tc.status, valueAt(t, data[0], "project.status"))
			assert.Equal(t, testProjectID, valueAt(t, data[0], "project.id"))
			assert.Equal(t, testFixedTime, data[0].Time)

			if tc.keepsPending {
				assert.Equal(t, 1, h.pending(), "a live project keeps its pending recompute")
				h.fire()
				assert.Equal(t, []sent{
					{qualitySignalsType, source.DataOperationUpsert, nil},
					{worklogTotalType, source.DataOperationUpsert, nil},
				}, emissionsOf(h.emitted()))
				return
			}
			assert.Zero(t, h.pending(), "the pending recompute of a project that is not live is dropped")
			assert.Len(t, entriesWithMessage(t, h.logs.String(), "the project is not live, its pending recompute is dropped"), 1)
			before = len(h.requests())
			h.fire()
			assert.Empty(t, h.requests()[before:], "nothing is recomputed")
			assert.Empty(t, h.emitted())
		})
	}
}

func TestWebhookProjectLifecycleWithoutProjectMappings(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}

	testCases := map[string]struct {
		body         string
		keepsPending bool
	}{
		"archived":                      {body: projectEvent(eventProjectArchived, testProjectID, testProjectKey)},
		"moved to the recycle bin":      {body: projectEvent(eventProjectSoftDeleted, testProjectID, testProjectKey)},
		"restored from the archive":     {body: projectEvent(eventProjectRestoredArchived, testProjectID, testProjectKey), keepsPending: true},
		"restored from the recycle bin": {body: projectEvent(eventProjectRestoredDeleted, testProjectID, testProjectKey), keepsPending: true},
		"archived, without project id":  {body: `{"webhookEvent":"project_archived","project":{"key":"PROJ"}}`},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(), types)
			withPendingRecompute(t, h)
			before := len(h.requests())

			h.deliver(tc.body)
			assert.Empty(t, h.requests()[before:], "the project is not read")
			assert.Empty(t, h.emitted())
			if tc.keepsPending {
				assert.Equal(t, 1, h.pending())
				return
			}
			assert.Zero(t, h.pending(), "the event tells the project is no longer live")
		})
	}
}

func TestWebhookProjectReadAgain(t *testing.T) {
	t.Parallel()

	t.Run("status filter refused", func(t *testing.T) {
		t.Parallel()

		routes := webhookRoutes(
			projectRoute(fakeResponse{body: projectWithStatus(false, true)}),
			map[string][]fakeResponse{getRoute(projectSearchPath, nil): {refusedStatusFilter}},
		)
		h := newWebhookHarness(t, routes, webhookTypes())
		h.deliver(projectEvent(eventProjectSoftDeleted, testProjectID, testProjectKey))

		assert.Equal(t, []string{
			requestPath(projectSearchPath, projectSearchValues(testProjectKey)),
			requestPath(projectPath+testProjectKey, nil),
		}, h.requests(), "the project is read alone")
		data := h.emitted()
		require.Len(t, data, 1)
		assert.Equal(t, projectStatusDeleted, valueAt(t, data[0], "project.status"))
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "jira refused the status filter of the project search, the projects are read one by one"), 1)
	})

	t.Run("not found or not visible", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(projectRoute(fakeResponse{status: http.StatusNotFound})), webhookTypes())
		withPendingRecompute(t, h)
		h.deliver(projectEvent(eventProjectSoftDeleted, testProjectID, testProjectKey))

		assert.Empty(t, h.emitted(), "nothing is emitted, nothing is deleted")
		assert.Zero(t, h.pending(), "the event alone drops the pending recompute")
		entries := entriesWithMessage(t, h.logs.String(), "the project cannot be read, it is not emitted")
		require.Len(t, entries, 1)
		assert.Equal(t, errProjectNotVisible.Error(), entries[0]["error"])
		assert.Equal(t, testProjectKey, entries[0]["project"])
		assert.Equal(t, eventProjectSoftDeleted, entries[0]["event"])
	})

	t.Run("project deleted for good", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(projectEvent(eventProjectDeleted, testProjectID, testProjectKey))
		assert.Equal(t, []sent{
			{projectType, source.DataOperationDelete, nil},
			{qualitySignalsType, source.DataOperationDelete, nil},
			{worklogTotalType, source.DataOperationDelete, nil},
		}, emissionsOf(h.emitted()), "only project_deleted deletes")
		assert.Empty(t, h.requests(), "a project deleted for good is not read")
	})
}

func TestWebhookMatchReconcilesTheWorkItem(t *testing.T) {
	t.Parallel()

	for _, event := range []string{eventIssueCreated, eventIssueUpdated} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
			h.deliver(issueEvent(event, testIssueID, testProjectID, testProjectKey))
			h.fire()

			var matches, others []url.Values
			for _, request := range h.fake.recorded()[h.startRequests:] {
				if request.path != testAPIRoot+searchPath {
					continue
				}
				if strings.HasPrefix(request.query.Get(queryJQL), "id = ") {
					matches = append(matches, request.query)
					continue
				}
				others = append(others, request.query)
			}
			require.Len(t, matches, 1)
			assert.Equal(t, []string{"10001"}, matches[0][queryReconcileIssues], "the match names the work item")
			require.NotEmpty(t, others)
			for _, query := range others {
				assert.NotContains(t, query, queryReconcileIssues, "the recompute searches name no work item")
			}
		})
	}
}

// webhookEventBody returns a delivery of event for the project PROJ or its work item 10001.
func webhookEventBody(event string) string {
	switch {
	case strings.HasPrefix(event, "project_"):
		return projectEvent(event, testProjectID, testProjectKey)
	case strings.HasPrefix(event, "worklog_"):
		return worklogEvent(event, testIssueID, "2026-01-12T09:00:00.000+0100")
	default:
		return issueEvent(event, testIssueID, testProjectID, testProjectKey)
	}
}

// encodedWithoutSite returns the data h emitted, encoded, with the site of its fake Jira, which
// differs between harnesses, replaced by a placeholder.
func encodedWithoutSite(t *testing.T, h *webhookHarness) []string {
	t.Helper()

	data := h.emitted()
	out := make([]string, 0, len(data))
	for _, d := range data {
		encoded, err := json.Marshal(d)
		require.NoError(t, err)
		site := strings.ReplaceAll(string(encoded), h.src.site.url, "<site-url>")
		out = append(out, strings.ReplaceAll(site, h.src.site.key, "<site-key>"))
	}
	return out
}

func TestWebhookRetriedDelivery(t *testing.T) {
	t.Parallel()

	events := append(slices.Sorted(maps.Keys(eventHandlers)), "comment_created")

	for _, event := range events {
		t.Run(event, func(t *testing.T) {
			t.Parallel()

			body := webhookEventBody(event)
			first := newWebhookHarness(t, webhookRoutes(), webhookTypes())
			first.deliver(body)
			first.fire()

			retried := newWebhookHarness(t, webhookRoutes(), webhookTypes())
			headers := sign(body)
			headers.Set("X-Atlassian-Webhook-Identifier", "my-delivery-identifier")
			headers.Set("X-Atlassian-Webhook-Retry", "2")
			require.NoError(t, retried.stream.handle(retried.ctx, retried.ctx, headers, []byte(body)), "the delivery is accepted")
			retried.stream.work.Wait()
			retried.fire()

			emitted := encodedWithoutSite(t, first)
			if _, handled := eventHandlers[event]; handled {
				require.NotEmpty(t, emitted)
			}
			assert.ElementsMatch(t, first.requests(), retried.requests(), "a retry reads what the first delivery reads")
			assert.ElementsMatch(t, emitted, encodedWithoutSite(t, retried), "and emits the same data")
		})
	}
}
