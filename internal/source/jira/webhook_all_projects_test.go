// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// testUnlistedProjectID and testUnlistedProjectKey identify a live project the configured
	// keys do not list.
	testUnlistedProjectID  = "10009"
	testUnlistedProjectKey = "OTHER"
	// testUnlistedProjectBody is the unlisted project as Jira returns it, with its lead, which
	// only raw carries.
	testUnlistedProjectBody = `{"id":"10009","key":"OTHER","name":"My Other Project","projectTypeKey":"software",
		"lead":{"accountId":"my-account-id","displayName":"My User"},"archived":false,"deleted":false}`
)

// unlistedProjectRoute returns the route of the unlisted project. The project search answers
// from it.
func unlistedProjectRoute() map[string][]fakeResponse {
	return map[string][]fakeResponse{getRoute(projectPath+testUnlistedProjectKey, nil): {{body: testUnlistedProjectBody}}}
}

func TestWebhookAllProjectsLogsTheScope(t *testing.T) {
	t.Parallel()

	all := newWebhookHarness(t, webhookRoutes(), webhookTypes(), withAllProjects)
	assert.Len(t, entriesWithMessage(t, all.logs.String(), allProjectsScopeMessage), 1)

	keyed := newWebhookHarness(t, webhookRoutes(), webhookTypes())
	assert.Empty(t, entriesWithMessage(t, keyed.logs.String(), allProjectsScopeMessage))
}

func TestWebhookAllProjectsAcceptsUnlistedProjects(t *testing.T) {
	t.Parallel()

	created := projectEvent(eventProjectCreated, testUnlistedProjectID, testUnlistedProjectKey)

	t.Run("a created project is read and written", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(unlistedProjectRoute()), webhookTypes(), withAllProjects)
		h.deliver(created)

		assert.Equal(t, []string{requestPath(projectSearchPath, projectSearchValues(testUnlistedProjectKey))}, h.requests(),
			"the project is read with the search asking for every status")
		data := h.emitted()
		require.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(data))
		assert.Equal(t, testUnlistedProjectKey, valueAt(t, data[0], "project.key"))
		assert.Equal(t, projectStatusLive, valueAt(t, data[0], "project.status"))
		assert.NotContains(t, h.logs.String(), "outside the configured ones")
	})

	t.Run("a project deleted for good is deleted", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes(), withAllProjects)
		h.deliver(projectEvent(eventProjectDeleted, testUnlistedProjectID, testUnlistedProjectKey))

		data := h.emitted()
		require.NotEmpty(t, data)
		assert.Contains(t, emissionsOf(data), sent{projectType, source.DataOperationDelete, nil})
		for _, d := range data {
			assert.Equal(t, source.DataOperationDelete, d.Operation)
			assert.Equal(t, testUnlistedProjectKey, valueAt(t, d, "project.key"))
		}
	})

	t.Run("a work item moved to an unlisted project is written with it", func(t *testing.T) {
		t.Parallel()

		routes := webhookRoutes(
			unlistedProjectRoute(),
			issueReadRoute(testIssueID, testIssueFields, issueJSON(testIssueID, testUnlistedProjectID, testUnlistedProjectKey)),
			membershipRoute(fmt.Sprintf("id = %d AND %s", testIssueID, projectQuery(testUnlistedProjectID, defaultIssuesJQL)), 1),
		)
		h := newWebhookHarness(t, routes, map[string]source.MappingExtras{issueType: {"stories": {}}}, withAllProjects)
		h.deliver(movedEvent(testUnlistedProjectID, testUnlistedProjectKey, true))

		data := h.emitted()
		require.Len(t, data, 1, "the work item is matched, not deleted")
		assert.Equal(t, issueType, data[0].Type)
		assert.Equal(t, source.DataOperationUpsert, data[0].Operation)
		assert.Equal(t, testUnlistedProjectKey, valueAt(t, data[0], "project.key"))
		assert.NotContains(t, h.logs.String(), "outside the configured ones")
	})

	t.Run("configured projects still ignore an unlisted project", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(unlistedProjectRoute()), webhookTypes())
		h.deliver(created)

		assert.Empty(t, h.requests(), "no request")
		assert.Empty(t, h.emitted())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the event concerns a project outside the configured ones, it is ignored"), 1)
	})
}
