// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// projectSearches returns the query of every project search among the recorded requests.
func projectSearches(fake *fakeJira) []url.Values {
	var searches []url.Values
	for _, request := range fake.recorded() {
		if request.path == projectSearchRequest {
			searches = append(searches, request.query)
		}
	}
	return searches
}

// projectBody returns a live project with key and id, with a lead and a description, which the
// source drops.
func projectBody(id int, key string) string {
	return fmt.Sprintf(`{"id":"%d","key":%q,"name":"Project %s","projectTypeKey":"software","archived":false,"deleted":false,
		"description":"my description","lead":{"accountId":"my-account-id","displayName":"My User"}}`, id, key, key)
}

// refusedStatusFilter answers a project search refusing its status filter.
var refusedStatusFilter = fakeResponse{status: http.StatusBadRequest, body: `{"errorMessages":["The value 'deleted' is invalid for status."]}`}

func TestSyncSearchesProjectsInBatches(t *testing.T) {
	t.Parallel()

	keys := make([]string, 0, 120)
	routes := syncRoutes()
	for i := range 120 {
		key := fmt.Sprintf("K%03d", i)
		keys = append(keys, key)
		routes[getRoute(projectPath+key, nil)] = []fakeResponse{{body: projectBody(20000+i, key)}}
	}
	// K119 is not returned by the search: it is not found or not visible.
	delete(routes, getRoute(projectPath+"K119", nil))

	result := runSync(t, routes, typesOf(projectType), withProjects(keys...))

	require.ErrorIs(t, result.err, errProjectNotVisible)
	assert.ErrorContains(t, result.err, "project K119: not found or not visible")
	assert.Equal(t, map[string]int{projectType: 119}, countByType(result.data))

	searches := projectSearches(result.fake)
	require.Len(t, searches, 3)
	for i, search := range searches {
		expected := keys[i*projectSearchBatchSize : min((i+1)*projectSearchBatchSize, len(keys))]
		assert.Equal(t, expected, search["keys"], "search %d asks for its keys, repeated", i)
		assert.Equal(t, []string{"live", "archived", "deleted"}, search["status"], "search %d asks for every status, repeated", i)
		assert.Equal(t, "50", search.Get("maxResults"))
		assert.Equal(t, "0", search.Get("startAt"))
		assert.Equal(t, "description,lead,url", search.Get("expand"), "search %d asks for the whole project", i)
	}
	assert.NotContains(t, result.fake.paths(), testAPIRoot+projectPath+"K000", "no project is read alone")

	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 1, summary[0]["failedParts"], 0)
}

func TestSyncProjectStatus(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		body           string
		expectedStatus string
		readsContent   bool
	}{
		"live": {
			body:           testOtherProjectBody,
			expectedStatus: "live",
			readsContent:   true,
		},
		"archived": {
			body:           `{"id":"10001","key":"OPS","name":"Operations","projectTypeKey":"business","archived":true,"archivedBy":{"accountId":"my-account-id"}}`,
			expectedStatus: "archived",
		},
		"in the recycle bin": {
			body: `{"id":"10001","key":"OPS","name":"Operations","projectTypeKey":"business","archived":false,"deleted":true,
				"deletedBy":{"accountId":"my-account-id"},"deletedDate":"2026-01-10T09:30:00.000+0100"}`,
			expectedStatus: "deleted",
		},
		"archived, then moved to the recycle bin": {
			body:           `{"id":"10001","key":"OPS","name":"Operations","projectTypeKey":"business","archived":true,"deleted":true}`,
			expectedStatus: "deleted",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := runSync(t,
				withRoutes(syncRoutes(), map[string][]fakeResponse{getRoute("/project/OPS", nil): {{body: tc.body}}}),
				typesOf(projectType, componentType, issueType),
			)
			require.NoError(t, result.err)

			ops := findData(t, result.data, projectType, "project.key", "OPS")
			assert.Equal(t, tc.expectedStatus, valueAt(t, ops, "project.status"))
			assert.Equal(t, "live", valueAt(t, findData(t, result.data, projectType, "project.key", "PROJ"), "project.status"))

			readsOPS := slices.Contains(result.fake.paths(), otherComponentRequest)
			for _, search := range issueSearches(result.fake) {
				readsOPS = readsOPS || strings.Contains(search, "project = 10001")
			}
			assert.Equal(t, tc.readsContent, readsOPS, "the content of OPS is read only when it is live")
			if !tc.readsContent {
				assert.Equal(t, map[string]int{projectType: 2, componentType: 2, issueType: 3}, countByType(result.data))
			}
		})
	}
}

func TestSyncProjectSearchFallsBackToProjectReads(t *testing.T) {
	t.Parallel()

	keys := []string{"GONE", "OPS", "PROJ", "TRASH"}
	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		getRoute(projectSearchPath, nil): {refusedStatusFilter},
		getRoute("/project/GONE", nil): {{
			status: http.StatusNotFound, body: `{"errorMessages":["No project could be found with key 'GONE'."]}`,
		}},
		getRoute("/project/TRASH", nil): {{body: `{"id":"10002","key":"TRASH","name":"Trash","projectTypeKey":"software","deleted":true}`}},
	})

	result := runSync(t, routes, typesOf(projectType, componentType), withProjects(keys...), withConcurrency(1))

	require.ErrorIs(t, result.err, errProjectNotVisible)
	assert.ErrorContains(t, result.err, "project GONE: not found or not visible")
	assert.NotContains(t, result.err.Error(), "No project could be found")
	assert.Equal(t, map[string]int{projectType: 3, componentType: 3}, countByType(result.data))
	assert.Equal(t, "deleted", valueAt(t, findData(t, result.data, projectType, "project.key", "TRASH"), "project.status"))
	assert.NotContains(t, result.fake.paths(), testAPIRoot+"/project/TRASH/component", "a project in the recycle bin reads nothing else")

	assert.Len(t, projectSearches(result.fake), 1)
	assert.Equal(t, []string{
		projectSearchRequest,
		testAPIRoot + "/project/GONE", otherProjectRequest, projectRequest, testAPIRoot + "/project/TRASH",
	}, slices.DeleteFunc(result.fake.paths(), func(path string) bool {
		return !strings.HasPrefix(path, testAPIRoot+projectPath) || strings.HasSuffix(path, componentPathSuffix)
	}))

	warnings := entriesWithMessage(t, result.logs, "jira refused the status filter of the project search, the projects are read one by one")
	require.Len(t, warnings, 1)
	assert.Equal(t, "warn", warnings[0]["@level"])
}

func TestSyncProjectSearchFallbackAppliesToLaterBatches(t *testing.T) {
	t.Parallel()

	keys := make([]string, 0, projectSearchBatchSize+1)
	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{getRoute(projectSearchPath, nil): {refusedStatusFilter}})
	for i := range projectSearchBatchSize + 1 {
		key := fmt.Sprintf("K%03d", i)
		keys = append(keys, key)
		routes[getRoute(projectPath+key, nil)] = []fakeResponse{{body: projectBody(20000+i, key)}}
	}

	result := runSync(t, routes, typesOf(projectType), withProjects(keys...))

	require.NoError(t, result.err)
	assert.Equal(t, map[string]int{projectType: projectSearchBatchSize + 1}, countByType(result.data))
	assert.Len(t, projectSearches(result.fake), 1, "the search is not tried again once its filter was refused")
}

func TestSyncProjectSearchFailures(t *testing.T) {
	t.Parallel()

	t.Run("a failing search fails every project of its batch", func(t *testing.T) {
		t.Parallel()

		result := runSync(t,
			withRoutes(syncRoutes(), map[string][]fakeResponse{getRoute(projectSearchPath, nil): {failingResponse}}),
			typesOf(projectType, componentType),
		)

		require.ErrorIs(t, result.err, ErrJiraSource)
		assert.ErrorContains(t, result.err, "project OPS: project: jira API returned status 500 for /project/search")
		assert.ErrorContains(t, result.err, "project PROJ: project: jira API returned status 500 for /project/search")
		assert.Empty(t, result.data)
		assert.Equal(t, []string{serverInfoRequest, fieldRequest, projectSearchRequest}, result.fake.paths())

		summary := entriesWithMessage(t, result.logs, "sync completed")
		require.Len(t, summary, 1)
		assert.InDelta(t, 2, summary[0]["failedParts"], 0)
	})

	t.Run("a rate limited search stops the sync", func(t *testing.T) {
		t.Parallel()

		keys := make([]string, 0, projectSearchBatchSize+1)
		routes := withRoutes(syncRoutes(), map[string][]fakeResponse{getRoute(projectSearchPath, nil): {rateLimitedResponse}})
		for i := range projectSearchBatchSize + 1 {
			keys = append(keys, fmt.Sprintf("K%03d", i))
		}

		result := runSync(t, routes, typesOf(projectType), withProjects(keys...))

		require.ErrorIs(t, result.err, ErrRateLimited)
		assert.Empty(t, result.data)
		assert.Len(t, projectSearches(result.fake), 1, "the next batch is not searched")
		assert.Len(t, entriesWithMessage(t, result.logs, "jira asks to wait longer than the maximum wait, the sync stops"), 1)
	})

	t.Run("a rate limited project read stops the fallback", func(t *testing.T) {
		t.Parallel()

		routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
			getRoute(projectSearchPath, nil): {refusedStatusFilter},
			getRoute("/project/OPS", nil):    {rateLimitedResponse},
		})

		result := runSync(t, routes, typesOf(projectType))

		require.ErrorIs(t, result.err, ErrRateLimited)
		assert.Empty(t, result.data)
		assert.NotContains(t, result.fake.paths(), projectRequest, "the next project is not read")
	})

	t.Run("a project the search returns under another key is skipped", func(t *testing.T) {
		t.Parallel()

		renamed := json.RawMessage(`{"id":"10001","key":"NEWOPS","name":"Operations","projectTypeKey":"business"}`)
		result := runSync(t,
			withRoutes(syncRoutes(), map[string][]fakeResponse{
				getRoute(projectSearchPath, nil): {{body: projectSearchPage(0, true, json.RawMessage(testProjectBody), renamed)}},
			}),
			typesOf(projectType),
		)

		require.ErrorIs(t, result.err, errProjectNotVisible)
		assert.ErrorContains(t, result.err, "project OPS: not found or not visible")
		assert.Equal(t, map[string]int{projectType: 1}, countByType(result.data))
		warnings := entriesWithMessage(t, result.logs, "jira returned a project under a key that is not configured, it is skipped")
		require.Len(t, warnings, 1)
		assert.Equal(t, "NEWOPS", warnings[0]["project"])
	})
}

func TestSyncProjectSearchFollowsPages(t *testing.T) {
	t.Parallel()

	first := projectSearchPage(0, false, json.RawMessage(testOtherProjectBody))
	second := projectSearchPage(1, true, json.RawMessage(testProjectBody))
	keys := url.Values{"keys": {testOtherKey, testProjectKey}, "status": projectStatuses, "expand": {projectExpand}, "maxResults": {"50"}}
	page := func(startAt string) string {
		query := url.Values{}
		for key, values := range keys {
			query[key] = values
		}
		query.Set("startAt", startAt)
		return getRoute(projectSearchPath, query)
	}

	result := runSync(t,
		withRoutes(syncRoutes(), map[string][]fakeResponse{page("0"): {{body: first}}, page("1"): {{body: second}}}),
		typesOf(projectType),
	)

	require.NoError(t, result.err)
	assert.Equal(t, map[string]int{projectType: 2}, countByType(result.data))
	searches := projectSearches(result.fake)
	require.Len(t, searches, 2)
	assert.Equal(t, "1", searches[1].Get("startAt"))
}

func TestListComponentsFollowsPages(t *testing.T) {
	t.Parallel()

	page := func(startAt string) string {
		return getRoute("/project/PROJ/component", url.Values{"componentSource": {"jira"}, "startAt": {startAt}})
	}
	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		page("0"): {{body: `{"startAt":0,"maxResults":2,"total":3,"isLast":false,"values":[
			{"id":"10100","name":"api","lead":{"accountId":"my-account-id"}},{"id":"10101","name":"web"}]}`}},
		page("2"): {{body: `{"startAt":2,"maxResults":2,"total":3,"isLast":true,"values":[{"id":"10103","name":"docs"}]}`}},
	})

	result := runSync(t, routes, typesOf(componentType), withProjects(testProjectKey))

	require.NoError(t, result.err)
	assert.Equal(t, map[string]int{componentType: 3}, countByType(result.data))
	for _, d := range byType(result.data, componentType) {
		component, ok := d.Values[componentType].(map[string]any)
		require.True(t, ok)
		assert.ElementsMatch(t, []string{"id", "name"}, slices.Collect(maps.Keys(component)), "a component carries no archived flag")
	}

	var queries []url.Values
	for _, request := range result.fake.recorded() {
		if request.path == componentsRequest {
			queries = append(queries, request.query)
		}
	}
	require.Len(t, queries, 2)
	for _, query := range queries {
		assert.Equal(t, "jira", query.Get("componentSource"))
		assert.NotContains(t, query, "maxResults", "the page size is Jira's default")
	}
}

func TestListPages(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		pages         []string
		expected      []string
		expectedCalls int
		expectedError error
	}{
		"the end told by total, without isLast": {
			pages: []string{
				`{"startAt":0,"maxResults":1,"total":2,"values":["a"]}`,
				`{"startAt":1,"maxResults":1,"total":2,"values":["b"]}`,
			},
			expected:      []string{"a", "b"},
			expectedCalls: 2,
		},
		"an empty page ends the listing": {
			pages:         []string{`{"startAt":0,"maxResults":50,"total":0,"isLast":false,"values":[]}`},
			expectedCalls: 1,
		},
		"a page that does not move past the previous one is an error": {
			pages: []string{
				`{"startAt":0,"maxResults":1,"isLast":false,"values":["a"]}`,
				`{"maxResults":1,"isLast":false,"values":["b"]}`,
			},
			expected:      []string{"a", "b"},
			expectedCalls: 2,
			expectedError: errStalledListing,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			responses := make([]fakeResponse, 0, len(tc.pages))
			for _, body := range tc.pages {
				responses = append(responses, fakeResponse{body: body})
			}
			fake := newFakeJira(map[string][]fakeResponse{http.MethodGet + " " + testAPIRoot + "/listing": responses})
			src, _ := newTestSource(t, fake)

			var values []string
			err := listPages(t.Context(), src.client, "/listing", nil, func(page []string) error {
				values = append(values, page...)
				return nil
			})
			if tc.expectedError != nil {
				require.ErrorIs(t, err, tc.expectedError)
				assert.ErrorContains(t, err, "/listing")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.expected, values)
			assert.Len(t, fake.recorded(), tc.expectedCalls)
		})
	}

	t.Run("an error of yield ends the listing", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(map[string][]fakeResponse{
			http.MethodGet + " " + testAPIRoot + "/listing": {{body: `{"startAt":0,"maxResults":1,"isLast":false,"values":["a"]}`}},
		})
		src, _ := newTestSource(t, fake)

		yieldErr := errors.New("my yield error")
		err := listPages(t.Context(), src.client, "/listing", nil, func([]string) error { return yieldErr })
		require.ErrorIs(t, err, yieldErr)
		assert.Len(t, fake.recorded(), 1)
	})
}
