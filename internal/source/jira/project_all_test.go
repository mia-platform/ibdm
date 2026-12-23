// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// testArchivedProjectBody is an archived project the configured keys do not list.
	testArchivedProjectBody = `{"id":"10002","key":"OLD","name":"Old Project","projectTypeKey":"software","archived":true,
		"archivedBy":{"accountId":"my-account-id"}}`
	// testTrashedProjectBody is a project in the recycle bin the configured keys do not list.
	testTrashedProjectBody = `{"id":"10003","key":"TRASH","name":"Trash","projectTypeKey":"software","deleted":true}`
)

// withAllProjects makes the settings read every project the account may browse.
func withAllProjects(s *sourceSettings) {
	s.projectKeys = nil
	s.allProjects = true
}

// allProjectsRoute returns the key of the route of the page at startAt of the project search
// without keys, asking for every status when withStatus is set.
func allProjectsRoute(startAt int, withStatus bool) string {
	query := url.Values{
		queryExpand:     {projectExpand},
		queryMaxResults: {strconv.Itoa(projectSearchBatchSize)},
		queryStartAt:    {strconv.Itoa(startAt)},
	}
	if withStatus {
		query[queryStatus] = projectStatuses
	}
	return getRoute(projectSearchPath, query)
}

// emittedProjectKeys returns the keys of the emitted projects, in the order of emission.
func emittedProjectKeys(t *testing.T, result syncResult) []string {
	t.Helper()

	var keys []string
	for _, d := range result.data {
		if d.Type == projectType {
			key, ok := valueAt(t, d, "project.key").(string)
			require.True(t, ok)
			keys = append(keys, key)
		}
	}
	return keys
}

func TestSyncAllProjectsFollowsPages(t *testing.T) {
	t.Parallel()

	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		allProjectsRoute(0, true): {{body: projectSearchPage(0, false, json.RawMessage(testProjectBody), json.RawMessage(testTrashedProjectBody))}},
		allProjectsRoute(2, true): {{body: projectSearchPage(2, false, json.RawMessage(testArchivedProjectBody))}},
		allProjectsRoute(3, true): {{body: projectSearchPage(3, true, json.RawMessage(testOtherProjectBody), json.RawMessage(testProjectBody))}},
	})

	result := runSync(t, routes, typesOf(projectType, componentType), withAllProjects, withConcurrency(1))

	require.NoError(t, result.err)
	assert.Equal(t, []string{"OLD", "OPS", "PROJ", "TRASH"}, emittedProjectKeys(t, result),
		"every visible project is emitted once, sorted by key")
	assert.Equal(t, "archived", valueAt(t, findData(t, result.data, projectType, "project.key", "OLD"), "project.status"))
	assert.Equal(t, "deleted", valueAt(t, findData(t, result.data, projectType, "project.key", "TRASH"), "project.status"))
	assert.Equal(t, map[string]int{projectType: 4, componentType: 3}, countByType(result.data),
		"the components of the live projects only are read")
	for _, path := range result.fake.paths() {
		assert.NotContains(t, path, "/project/OLD/", "an archived project reads nothing else")
		assert.NotContains(t, path, "/project/TRASH/", "a project in the recycle bin reads nothing else")
	}

	searches := projectSearches(result.fake)
	require.Len(t, searches, 3, "the search stops at the page Jira reports as the last")
	for i, search := range searches {
		assert.NotContains(t, search, queryKeys, "search %d asks for no key", i)
		assert.Equal(t, projectStatuses, search[queryStatus], "search %d asks for every status", i)
		assert.Equal(t, "50", search.Get(queryMaxResults))
	}
	assert.Equal(t, []string{"0", "2", "3"}, []string{searches[0].Get(queryStartAt), searches[1].Get(queryStartAt), searches[2].Get(queryStartAt)},
		"each page starts after the projects already returned")

	assert.Len(t, entriesWithMessage(t, result.logs, allProjectsScopeMessage), 1)
	assert.NotContains(t, result.logs, "not found or not visible")
}

func TestSyncAllProjectsStopsAtAnEmptyPage(t *testing.T) {
	t.Parallel()

	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		allProjectsRoute(0, true): {{body: projectSearchPage(0, false, json.RawMessage(testProjectBody))}},
		allProjectsRoute(1, true): {{body: projectSearchPage(1, false)}},
	})

	result := runSync(t, routes, typesOf(projectType), withAllProjects)

	require.NoError(t, result.err)
	assert.Equal(t, []string{testProjectKey}, emittedProjectKeys(t, result))
	assert.Len(t, projectSearches(result.fake), 2, "an empty page ends the listing")
}

func TestSyncAllProjectsWithoutTheStatusFilter(t *testing.T) {
	t.Parallel()

	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		allProjectsRoute(0, true):  {refusedStatusFilter},
		allProjectsRoute(0, false): {{body: projectSearchPage(0, false, json.RawMessage(testProjectBody))}},
		allProjectsRoute(1, false): {{body: projectSearchPage(1, true, json.RawMessage(testOtherProjectBody))}},
	})

	result := runSync(t, routes, typesOf(projectType, componentType), withAllProjects)

	require.NoError(t, result.err)
	assert.ElementsMatch(t, []string{testOtherKey, testProjectKey}, emittedProjectKeys(t, result), "the projects are read concurrently, in any order")
	assert.Equal(t, map[string]int{projectType: 2, componentType: 3}, countByType(result.data))

	searches := projectSearches(result.fake)
	require.Len(t, searches, 3)
	assert.Equal(t, projectStatuses, searches[0][queryStatus], "the first search asks for every status")
	for _, search := range searches[1:] {
		assert.NotContains(t, search, queryStatus, "the search runs again without the status filter")
		assert.NotContains(t, search, queryKeys)
	}
	assert.False(t, slices.ContainsFunc(result.fake.paths(), func(path string) bool {
		return strings.HasPrefix(path, testAPIRoot+projectPath) && !strings.HasSuffix(path, componentPathSuffix) && path != projectSearchRequest
	}), "no project is read alone")

	warnings := entriesWithMessage(t, result.logs,
		"jira refused the status filter of the project search, only the live projects are read: archived projects and those in the recycle bin are not seen in this run")
	require.Len(t, warnings, 1)
	assert.Equal(t, "warn", warnings[0]["@level"])
}

func TestSyncAllProjectsFailures(t *testing.T) {
	t.Parallel()

	t.Run("a failing page keeps the projects listed before it", func(t *testing.T) {
		t.Parallel()

		routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
			allProjectsRoute(0, true): {{body: projectSearchPage(0, false, json.RawMessage(testOtherProjectBody))}},
			allProjectsRoute(1, true): {failingResponse},
		})

		result := runSync(t, routes, typesOf(projectType, componentType), withAllProjects)

		require.ErrorIs(t, result.err, ErrJiraSource)
		require.ErrorIs(t, result.err, errProjectList)
		assert.ErrorContains(t, result.err, "the list of the visible projects: jira API returned status 500 for /project/search")
		assert.Equal(t, map[string]int{projectType: 1, componentType: 1}, countByType(result.data), "the project listed is read")
		assert.Len(t, entriesWithMessage(t, result.logs, "the visible projects cannot all be listed, only those listed are read"), 1)

		summary := entriesWithMessage(t, result.logs, "sync completed")
		require.Len(t, summary, 1)
		assert.InDelta(t, 1, summary[0]["failedParts"], 0)
	})

	t.Run("a rate limited search stops the sync", func(t *testing.T) {
		t.Parallel()

		routes := withRoutes(syncRoutes(), map[string][]fakeResponse{allProjectsRoute(0, true): {rateLimitedResponse}})

		result := runSync(t, routes, typesOf(projectType), withAllProjects)

		require.ErrorIs(t, result.err, ErrRateLimited)
		require.ErrorIs(t, result.err, errProjectList)
		assert.Empty(t, result.data)
		assert.Len(t, projectSearches(result.fake), 1)
		assert.Len(t, entriesWithMessage(t, result.logs, "jira asks to wait longer than the maximum wait, the sync stops"), 1)
	})

	t.Run("a refused search without the status filter fails the listing", func(t *testing.T) {
		t.Parallel()

		routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
			allProjectsRoute(0, true):  {refusedStatusFilter},
			allProjectsRoute(0, false): {refusedStatusFilter},
		})

		result := runSync(t, routes, typesOf(projectType), withAllProjects)

		require.ErrorIs(t, result.err, errProjectList)
		assert.Empty(t, result.data)
		assert.Len(t, projectSearches(result.fake), 2, "the search without the filter is tried once")
	})
}

func TestSyncConfiguredProjectsLogNoScope(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), typesOf(projectType))

	require.NoError(t, result.err)
	assert.Empty(t, entriesWithMessage(t, result.logs, allProjectsScopeMessage))
}
