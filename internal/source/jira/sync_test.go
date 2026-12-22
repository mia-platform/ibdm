// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	serverInfoRequest     = testAPIRoot + "/serverInfo"
	fieldRequest          = testAPIRoot + "/field"
	projectRequest        = testAPIRoot + "/project/PROJ"
	otherProjectRequest   = testAPIRoot + "/project/OPS"
	projectSearchRequest  = testAPIRoot + projectSearchPath
	componentsRequest     = testAPIRoot + "/project/PROJ/component"
	otherComponentRequest = testAPIRoot + "/project/OPS/component"
	searchRequest         = testAPIRoot + searchPath
	parseRequest          = testAPIRoot + jqlParsePath

	// promptly bounds how long a test waits for something that must happen at once.
	promptly = 5 * time.Second
)

var (
	failingResponse     = fakeResponse{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"]}`}
	rateLimitedResponse = fakeResponse{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "3600"}}
)

// findData returns the data of dataType whose value at path is value.
func findData(t *testing.T, data []source.Data, dataType, path string, value any) source.Data {
	t.Helper()

	for _, d := range byType(data, dataType) {
		if valueAt(t, d, path) == value {
			return d
		}
	}
	t.Fatalf("no %s with %s = %v", dataType, path, value)
	return source.Data{}
}

// assertNoRequestInFlight asserts that the fake ends serving every request: the client may have
// read a response before the handler that wrote it returned.
func assertNoRequestInFlight(t *testing.T, fake *fakeJira) {
	t.Helper()

	assert.Eventually(t, func() bool { return fake.currentInFlight() == 0 }, promptly, time.Millisecond)
}

func TestStartSyncProcessEmitsEveryType(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), typesOf(projectType, componentType, issueType))
	require.NoError(t, result.err)

	siteURL := result.src.site.url
	site := map[string]any{"key": strings.TrimPrefix(siteURL, "http://"), "url": siteURL}
	for _, d := range result.data {
		assert.Equal(t, source.DataOperationUpsert, d.Operation)
		assert.Equal(t, testFixedTime, d.Time)
		assert.Nil(t, d.Mappings)
		assert.Equal(t, site, d.Values[siteValuesKey], "every %s carries the site", d.Type)
	}
	assert.Equal(t, map[string]int{projectType: 2, componentType: 3, issueType: 4}, countByType(result.data))

	t.Run("projects", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]any{
			"project": map[string]any{
				"id": "10000", "key": "PROJ", "name": "My Project", "projectTypeKey": "software",
				"category": map[string]any{"id": "10000", "name": "Platform"},
				"url":      siteURL + "/browse/PROJ", "status": "live",
			},
			"raw":  toGeneric(t, json.RawMessage(testProjectBody)),
			"site": site,
		}, findData(t, result.data, projectType, "project.key", "PROJ").Values, "the raw project is the project as jira returns it")
		assert.Equal(t, map[string]any{
			"project": map[string]any{
				"id": "10001", "key": "OPS", "name": "Operations", "projectTypeKey": "business",
				"category": nil, "url": siteURL + "/browse/OPS", "status": "live",
			},
			"raw":  toGeneric(t, json.RawMessage(testOtherProjectBody)),
			"site": site,
		}, findData(t, result.data, projectType, "project.key", "OPS").Values)
	})

	t.Run("components", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]any{
			"project":   map[string]any{"id": "10000", "key": "PROJ"},
			"component": map[string]any{"id": "10100", "name": "api"},
			"raw":       pageValue(t, testProjectComponentsBody, 0),
			"site":      site,
		}, findData(t, result.data, componentType, "component.id", "10100").Values)
		assert.Equal(t, map[string]any{
			"project":   map[string]any{"id": "10000", "key": "PROJ"},
			"component": map[string]any{"id": "10101", "name": "web"},
			"raw":       pageValue(t, testProjectComponentsBody, 1),
			"site":      site,
		}, findData(t, result.data, componentType, "component.id", "10101").Values)
		assert.Equal(t, map[string]any{
			"project":   map[string]any{"id": "10001", "key": "OPS"},
			"component": map[string]any{"id": "10102", "name": "infra"},
			"raw":       pageValue(t, testOtherComponentsBody, 0),
			"site":      site,
		}, findData(t, result.data, componentType, "component.id", "10102").Values)
	})

	t.Run("work items", func(t *testing.T) {
		t.Parallel()

		assert.ElementsMatch(t, []string{"10001", "10002", "10003", "10010"}, issueIDs(t, result.data))
		assert.Equal(t, map[string]any{
			"issue": map[string]any{
				"id": "10001", "key": "PROJ-1", "url": siteURL + "/browse/PROJ-1", "summary": "my summary",
				"issueType":  map[string]any{"id": "10001", "name": "Story"},
				"status":     map[string]any{"name": "To Do", "category": "new"},
				"priority":   map[string]any{"name": "Medium"},
				"resolution": nil,
				"created":    "2026-01-10T08:30:00Z", "updated": "2026-01-15T10:00:00Z", "resolved": nil, "due": nil,
				"labels":        []any{"backend"},
				"components":    []any{map[string]any{"id": "10100", "name": "api"}},
				"fixVersions":   []any{},
				"versions":      []any{},
				"securityLevel": nil,
				"parent":        map[string]any{"id": "10009", "key": "PROJ-9"},
				"epic":          map[string]any{"key": "PROJ-9"},
			},
			"fields":       map[string]any{},
			"fieldsByName": map[string]any{},
			"project":      map[string]any{"id": "10000", "key": "PROJ"},
			"site":         site,
		}, findData(t, result.data, issueType, "issue.id", "10001").Values)
		assert.Equal(t, map[string]any{"id": "10001", "key": "OPS"}, findData(t, result.data, issueType, "issue.id", "10010").Values["project"])
	})

	t.Run("work items are listed by project id, following the page token", func(t *testing.T) {
		t.Parallel()

		assert.ElementsMatch(t, []string{
			"project = 10000 AND (issuetype = Story) @",
			"project = 10000 AND (issuetype = Story) @page-token-1",
			"project = 10001 AND (issuetype = Story) @",
		}, issueSearches(result.fake))
	})
}

func TestStartSyncProcessRequestsOnlyWhatIsNeeded(t *testing.T) {
	t.Parallel()

	connection := []string{serverInfoRequest, fieldRequest}
	projects := append(slices.Clone(connection), projectSearchRequest)

	testCases := map[string]struct {
		types         []string
		expectedTypes map[string]int
		expectedPaths []string
	}{
		"projects only": {
			types:         []string{projectType},
			expectedTypes: map[string]int{projectType: 2},
			expectedPaths: projects,
		},
		"components only": {
			types:         []string{componentType},
			expectedTypes: map[string]int{componentType: 3},
			expectedPaths: append(slices.Clone(projects), componentsRequest, otherComponentRequest),
		},
		"work items only": {
			types:         []string{issueType},
			expectedTypes: map[string]int{issueType: 4},
			expectedPaths: append(slices.Clone(projects), parseRequest, searchRequest, searchRequest, searchRequest),
		},
		"every type": {
			types:         []string{projectType, componentType, issueType},
			expectedTypes: map[string]int{projectType: 2, componentType: 3, issueType: 4},
			expectedPaths: append(slices.Clone(projects), componentsRequest, otherComponentRequest, parseRequest, searchRequest, searchRequest, searchRequest),
		},
		"unknown types only": {
			types:         []string{"version", "sprint"},
			expectedTypes: map[string]int{},
			expectedPaths: []string{},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := runSync(t, syncRoutes(), typesOf(tc.types...))
			require.NoError(t, result.err)
			assert.Equal(t, tc.expectedTypes, countByType(result.data))
			assert.ElementsMatch(t, tc.expectedPaths, result.fake.paths())
		})
	}
}

func TestStartSyncProcessIsolatesFailures(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		overrides     map[string][]fakeResponse
		projects      []string
		expectedTypes map[string]int
		expectedError string
		target        error
	}{
		"components of one project fail": {
			overrides:     map[string][]fakeResponse{getRoute("/project/PROJ/component", nil): {failingResponse}},
			expectedTypes: map[string]int{projectType: 2, componentType: 1, issueType: 4},
			expectedError: "project PROJ: component: jira API returned status 500 for /project/PROJ/component",
		},
		"a configured key is not returned by the project search": {
			projects:      []string{testProjectKey, "GONE", testOtherKey},
			expectedTypes: map[string]int{projectType: 2, componentType: 3, issueType: 4},
			expectedError: "project GONE: not found or not visible",
			target:        errProjectNotVisible,
		},
		"the work items of one project fail": {
			overrides: map[string][]fakeResponse{
				listingRoute(testOtherProjectID, defaultIssuesJQL, 0, testIssueFields): {failingResponse},
			},
			expectedTypes: map[string]int{projectType: 2, componentType: 3, issueType: 3},
			expectedError: "project OPS: issue: jira API returned status 500 for /search/jql",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			projects := tc.projects
			if projects == nil {
				projects = []string{testProjectKey, testOtherKey}
			}
			result := runSync(t, withRoutes(syncRoutes(), tc.overrides), typesOf(projectType, componentType, issueType), withProjects(projects...))

			require.ErrorIs(t, result.err, ErrJiraSource)
			assert.ErrorContains(t, result.err, tc.expectedError)
			if tc.target != nil {
				require.ErrorIs(t, result.err, tc.target)
			}
			assert.Equal(t, tc.expectedTypes, countByType(result.data))

			summary := entriesWithMessage(t, result.logs, "sync completed")
			require.Len(t, summary, 1)
			assert.InDelta(t, 1, summary[0]["failedParts"], 0)
		})
	}
}

func TestStartSyncProcessArchivedProject(t *testing.T) {
	t.Parallel()

	archived := `{"id":"10001","key":"OPS","name":"Operations","projectTypeKey":"business","archived":true,"archivedBy":{"name":"my-user"}}`
	result := runSync(t,
		withRoutes(syncRoutes(), map[string][]fakeResponse{getRoute("/project/OPS", nil): {{body: archived}}}),
		typesOf(projectType, componentType, issueType),
	)
	require.NoError(t, result.err)

	assert.Equal(t, "archived", valueAt(t, findData(t, result.data, projectType, "project.key", "OPS"), "project.status"))
	assert.Equal(t, "live", valueAt(t, findData(t, result.data, projectType, "project.key", "PROJ"), "project.status"))
	assert.Equal(t, map[string]int{projectType: 2, componentType: 2, issueType: 3}, countByType(result.data))
	assert.NotContains(t, result.fake.paths(), otherComponentRequest)
	for _, search := range issueSearches(result.fake) {
		assert.NotContains(t, search, "project = 10001")
	}
}

func TestStartSyncProcessFailingPageEndsTheListing(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		withRoutes(syncRoutes(), map[string][]fakeResponse{
			listingRoute(testProjectID, defaultIssuesJQL, 1, testIssueFields): {failingResponse},
		}),
		typesOf(issueType),
	)

	require.ErrorIs(t, result.err, ErrJiraSource)
	assert.ErrorContains(t, result.err, "project PROJ: issue: jira API returned status 500 for /search/jql")
	assert.ElementsMatch(t, []string{"10001", "10002", "10010"}, issueIDs(t, result.data))

	failures := entriesWithMessage(t, result.logs, "a part of the sync failed, it is skipped")
	require.Len(t, failures, 1)
	assert.Equal(t, "PROJ", failures[0]["project"])
	assert.Equal(t, issueType, failures[0]["type"])
	assert.Equal(t, "error", failures[0]["@level"])
}

func TestStartSyncProcessSkipsUndecodableWorkItems(t *testing.T) {
	t.Parallel()

	broken := strings.Replace(issuePage("", testOtherProjectID, testOtherKey, 10010), "2026-01-10T09:30:00.000+0100", "not a date", 1)
	result := runSync(t,
		withRoutes(syncRoutes(), map[string][]fakeResponse{
			listingRoute(testOtherProjectID, defaultIssuesJQL, 0, testIssueFields): {{body: broken}},
		}),
		typesOf(issueType),
	)

	require.NoError(t, result.err)
	assert.ElementsMatch(t, []string{"10001", "10002", "10003"}, issueIDs(t, result.data))
	warnings := entriesWithMessage(t, result.logs, "a work item cannot be decoded, it is skipped")
	require.Len(t, warnings, 1)
	assert.Equal(t, "OPS", warnings[0]["project"])
	assert.NotContains(t, result.logs, "not a date")
}

// manyIssues serves a site holding count work items in the project PROJ, with ids from 20001,
// for any search: it serves at most servedPerPage of them per page, fewer than a listing may ask
// for, and hands out a page token as long as some are left.
func manyIssues(t *testing.T, fake *fakeJira, count, servedPerPage int) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != searchRequest {
			fake.ServeHTTP(w, r)
			return
		}
		fake.ServeHTTP(&discardWriter{header: http.Header{}}, r)

		offset := 0
		if token := query.Get("nextPageToken"); token != "" {
			offset = atoi(t, strings.TrimPrefix(token, "after-"))
		}
		size := min(atoi(t, query.Get("maxResults")), servedPerPage, count-offset)

		issues := make([]string, 0, size)
		for i := range size {
			id := 20001 + offset + i
			issues = append(issues, fmt.Sprintf(`{"id":"%d","key":"PROJ-%d","fields":{"project":{"id":"10000","key":"PROJ"}}}`, id, id-20000))
		}
		next := ""
		if offset+size < count {
			next = "after-" + strconv.Itoa(offset+size)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(searchPage(next, issues...)))
	})
}

// discardWriter discards a response, so that the fake records a request it does not answer.
type discardWriter struct {
	header http.Header
}

func (d *discardWriter) Header() http.Header         { return d.header }
func (d *discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardWriter) WriteHeader(int)             {}

func TestStartSyncProcessListsEveryWorkItem(t *testing.T) {
	t.Parallel()

	// More work items than any result window, served fewer per page than asked: the listing
	// follows the page token to the end, with the query as configured.
	const count = 10003

	fake := newFakeJira(syncRoutes())
	result := runSyncWith(t, manyIssues(t, fake, count, 4000), fake, typesOf(issueType),
		withProjects(testProjectKey),
		func(s *sourceSettings) { s.pageSize = 5000 },
	)
	require.NoError(t, result.err)

	ids := issueIDs(t, result.data)
	require.Len(t, ids, count)
	slices.Sort(ids)
	assert.Len(t, slices.Compact(ids), count, "every work item is emitted once")
	assert.Equal(t, "20001", ids[0])
	assert.Equal(t, strconv.Itoa(20000+count), ids[len(ids)-1])
	assert.Equal(t, []string{
		"project = 10000 AND (issuetype = Story) @",
		"project = 10000 AND (issuetype = Story) @after-4000",
		"project = 10000 AND (issuetype = Story) @after-8000",
	}, issueSearches(fake), "no order and no id condition are added")
	for _, request := range fake.recorded() {
		if request.path == searchRequest {
			assert.Equal(t, "5000", request.query.Get("maxResults"), "a read with fields asks for the configured page size")
		}
	}
}

func TestStartSyncProcessSkipsInvalidMappings(t *testing.T) {
	t.Parallel()

	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		queryOutcomeRoute("my secret words"):  {{body: testInvalidQueryOutcome}},
		queryOutcomeRoute("my ignored words"): {{body: `{"warnings":["The value 'my ignored words' does not exist for the field 'labels'."]}`}},
	})
	typesToSync := map[string]source.MappingExtras{
		projectType: {
			"projects":       {},
			"projects-extra": {"jql": "issuetype = Bug"},
		},
		componentType: {"components": {}},
		issueType: {
			"a-valid":                 {},
			"b-unknown-key":           {"groupBy": "epic", "metrics": []any{}},
			"c-order-by":              {"jql": "issuetype = Bug order  by created DESC"},
			"d-unknown-field":         {"fields": []any{"customfield_99999", "Story Points"}},
			"e-undefined-placeholder": {"jql": "${nope} AND ${open} AND ${other}"},
			"f-invalid-query":         {"jql": "my secret words"},
			"g-query-not-a-string":    {"jql": 5},
			"h-fields-not-a-list":     {"fields": "summary"},
			"i-query-with-warnings":   {"jql": "my ignored words"},
		},
	}

	result := runSync(t, routes, typesToSync)

	require.ErrorIs(t, result.err, ErrJiraSource)
	for _, expected := range []string{
		"mapping projects-extra: unknown extra key: jql",
		"mapping b-unknown-key: unknown extra key: groupBy, metrics",
		"mapping c-order-by: the query must not hold an ORDER BY clause",
		`mapping d-unknown-field: invalid field: field "customfield_99999" is unknown to the site`,
		"mapping e-undefined-placeholder: undefined placeholder: nope, other",
		"mapping f-invalid-query: the query is invalid: jira refused the query (1 errors)",
		"mapping g-query-not-a-string: invalid extra value: jql must be a non-empty string",
		"mapping h-fields-not-a-list: invalid extra value: fields must be a list of field ids or names",
		"mapping i-query-with-warnings: the query is invalid: jira validated the query with warnings (1 warnings)",
	} {
		assert.ErrorContains(t, result.err, expected)
	}
	for _, echoed := range []string{"my secret words", "my ignored words"} {
		assert.NotContains(t, result.err.Error(), echoed)
		assert.NotContains(t, result.logs, echoed)
	}

	assert.Equal(t, map[string]int{projectType: 2, componentType: 3, issueType: 4}, countByType(result.data))
	for _, d := range byType(result.data, projectType) {
		assert.Equal(t, []string{"projects"}, d.Mappings)
	}
	for _, d := range byType(result.data, componentType) {
		assert.Nil(t, d.Mappings)
	}
	for _, d := range byType(result.data, issueType) {
		assert.Equal(t, []string{"a-valid"}, d.Mappings)
	}

	invalid := entriesWithMessage(t, result.logs, "a mapping is invalid, it is skipped")
	require.Len(t, invalid, 9)
	for _, entry := range invalid {
		assert.Equal(t, "error", entry["@level"])
		assert.NotEmpty(t, entry["mapping"])
	}
	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 9, summary[0]["invalidMappings"], 0)
}

func TestStartSyncProcessEveryMappingOfATypeInvalid(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), map[string]source.MappingExtras{
		projectType: {"projects": {"jql": "issuetype = Bug"}},
		issueType:   {"issues": {"jql": "issuetype = Bug ORDER BY id"}},
	})

	require.ErrorIs(t, result.err, ErrJiraSource)
	assert.Empty(t, result.data)
	assert.ElementsMatch(t, []string{serverInfoRequest, fieldRequest}, result.fake.paths())
}

func TestStartSyncProcessSharesReadsOfIdenticalQueries(t *testing.T) {
	t.Parallel()

	storyPoints := append(slices.Clone(testIssueFields), "customfield_10010")
	slices.Sort(storyPoints)
	bugs := "(" + defaultDefinitions["bug"] + ")"

	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		listingRoute(testProjectID, defaultIssuesJQL, 0, storyPoints): {{body: issuePage("", testProjectID, testProjectKey, 10001)}},
		listingRoute(testProjectID, bugs, 0, testIssueFields):         {{body: issuePage("", testProjectID, testProjectKey, 10005)}},
	})
	typesToSync := map[string]source.MappingExtras{issueType: {
		"a-by-name": {"fields": []any{"Story Points"}},
		"b-by-id":   {"fields": []any{"customfield_10010"}, "jql": defaultIssuesJQL},
		"c-bugs":    {"jql": "${bug}"},
		"d-bugs":    {"jql": "${bug}"},
	}}

	result := runSync(t, routes, typesToSync, withProjects(testProjectKey))
	require.NoError(t, result.err)

	require.Len(t, result.data, 2)
	storyData := findData(t, result.data, issueType, "issue.id", "10001")
	assert.Equal(t, []string{"a-by-name", "b-by-id"}, storyData.Mappings)
	assert.Equal(t, map[string]any{"customfield_10010": float64(3)}, storyData.Values["fields"])
	assert.Equal(t, map[string]any{"Story Points": float64(3)}, storyData.Values["fieldsByName"])
	bugData := findData(t, result.data, issueType, "issue.id", "10005")
	assert.Equal(t, []string{"c-bugs", "d-bugs"}, bugData.Mappings)

	assert.Equal(t, []string{
		"project = 10000 AND (issuetype = Story) @",
		"project = 10000 AND ((issuetype = Bug)) @",
	}, issueSearches(result.fake), "groups are read in the order of their first mapping")

	assert.Equal(t, [][]string{{defaultIssuesJQL, bugs}}, result.fake.parsedQueries(t), "every distinct query is validated once, in one call")
}

func TestStartSyncProcessSkipsWhenAlreadyRunning(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(syncRoutes())
	src, _ := newTestSource(t, fake)
	src.syncLock.Lock()
	defer src.syncLock.Unlock()

	results := make(chan source.Data, 10)
	require.NoError(t, src.StartSyncProcess(t.Context(), typesOf(projectType), results))
	assert.Empty(t, fake.recorded())
	assert.Empty(t, results)
}

func TestStartSyncProcessStopsOnAFailedConnectionCheck(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		withRoutes(syncRoutes(), map[string][]fakeResponse{getRoute("/field", nil): {{status: http.StatusUnauthorized}}}),
		typesOf(projectType, issueType),
	)

	require.ErrorIs(t, result.err, ErrJiraSource)
	assert.ErrorContains(t, result.err, "connection check")
	assert.Empty(t, result.data)
	assert.Equal(t, []string{serverInfoRequest, fieldRequest}, result.fake.paths())
}

func TestStartSyncProcessStopsOnCanceledContext(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(syncRoutes())
	src, _ := newTestSource(t, fake, withProjects(testProjectKey, testOtherKey))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	results := make(chan source.Data)
	require.NoError(t, src.StartSyncProcess(ctx, typesOf(projectType, componentType, issueType), results))
}

func TestStartSyncProcessStopsWhenResultsAreNotConsumed(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(syncRoutes())
	served := make(chan struct{})
	var once sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.ServeHTTP(w, r)
		if strings.HasPrefix(r.URL.Path, testAPIRoot+projectPath) {
			once.Do(func() { close(served) })
		}
	})
	src, _ := newTestSource(t, handler, withProjects(testProjectKey, testOtherKey))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error)
	go func() {
		done <- src.StartSyncProcess(ctx, typesOf(projectType, componentType, issueType), make(chan source.Data))
	}()

	<-served
	cancel()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(promptly):
		require.FailNow(t, "the sync did not return after the cancellation")
	}
	assertNoRequestInFlight(t, fake)
}

func TestStartSyncProcessReturnsClientTimeouts(t *testing.T) {
	t.Parallel()

	const clientTimeout = 100 * time.Millisecond

	fake := newFakeJira(syncRoutes())
	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == componentsRequest {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(promptly):
			}
		}
		fake.ServeHTTP(w, r)
	})

	result := runSyncWith(t, slow, fake, typesOf(projectType, componentType), func(s *sourceSettings) { s.httpTimeout = clientTimeout })

	require.ErrorIs(t, result.err, ErrJiraSource)
	require.ErrorIs(t, result.err, context.DeadlineExceeded)
	assert.ErrorContains(t, result.err, "project PROJ: component")
	assert.Equal(t, map[string]int{projectType: 2, componentType: 1}, countByType(result.data))
}

func TestStartSyncProcessJoinsEveryWorker(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), typesOf(projectType, componentType, issueType),
		withProjects(testProjectKey, testOtherKey, "GONE"), withConcurrency(2))

	require.ErrorIs(t, result.err, errProjectNotVisible)
	assert.Equal(t, map[string]int{projectType: 2, componentType: 3, issueType: 4}, countByType(result.data))
	assertNoRequestInFlight(t, result.fake)
	assert.LessOrEqual(t, result.fake.peakInFlight(), 2)
}

// rateLimitedSite serves syncRoutes with the components of PROJ failing, and the listings of
// work items held: the listing of OPS waits until its request is cancelled, the listing of PROJ
// waits for it to arrive, calls beforeAnswer, then answers a Retry-After above the maximum wait.
func rateLimitedSite(t *testing.T, beforeAnswer func()) (http.Handler, *fakeJira) {
	t.Helper()

	fake := newFakeJira(withRoutes(syncRoutes(), map[string][]fakeResponse{
		getRoute("/project/PROJ/component", nil): {failingResponse},
	}))
	otherArrived := make(chan struct{})
	var once sync.Once

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jql := r.URL.Query().Get("jql")
		switch {
		case r.URL.Path == searchRequest && strings.Contains(jql, "project = 10001"):
			fake.ServeHTTP(&discardWriter{header: http.Header{}}, r)
			once.Do(func() { close(otherArrived) })
			<-r.Context().Done()
		case r.URL.Path == searchRequest && strings.Contains(jql, "project = 10000"):
			select {
			case <-otherArrived:
			case <-time.After(promptly):
			}
			beforeAnswer()
			fake.ServeHTTP(w, r)
		default:
			fake.ServeHTTP(w, r)
		}
	}), fake
}

func TestStartSyncProcessStopsWhenRateLimited(t *testing.T) {
	t.Parallel()

	handler, fake := rateLimitedSite(t, func() {})
	fake.routes[listingRoute(testProjectID, defaultIssuesJQL, 0, testIssueFields)] = []fakeResponse{rateLimitedResponse}

	result := runSyncWith(t, handler, fake, typesOf(componentType, issueType), withConcurrency(2))

	require.ErrorIs(t, result.err, ErrJiraSource)
	require.ErrorIs(t, result.err, ErrRateLimited)
	assert.ErrorContains(t, result.err, "project PROJ: component: jira API returned status 500")
	assert.ErrorContains(t, result.err, "project PROJ: issue: rate limited by jira")
	assert.NotContains(t, result.err.Error(), "OPS")

	for _, entry := range logEntries(t, result.logs) {
		if entry["@level"] == "error" {
			assert.NotEqual(t, "OPS", entry["project"], "the aborted part of OPS is not logged: %v", entry)
		}
	}
	stops := entriesWithMessage(t, result.logs, "jira asks to wait longer than the maximum wait, the sync stops")
	require.Len(t, stops, 1)
	assert.Equal(t, "PROJ", stops[0]["project"])

	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.Equal(t, true, summary[0]["stopped"])
	assert.InDelta(t, 1, summary[0]["failedParts"], 0)
	assertNoRequestInFlight(t, fake)
}

func TestStartSyncProcessRateLimitedAfterCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	handler, fake := rateLimitedSite(t, cancel)
	fake.routes[listingRoute(testProjectID, defaultIssuesJQL, 0, testIssueFields)] = []fakeResponse{rateLimitedResponse}
	src, _ := newTestSource(t, handler, withProjects(testProjectKey, testOtherKey), withConcurrency(2))

	results := make(chan source.Data, 100)
	require.NoError(t, src.StartSyncProcess(ctx, typesOf(componentType, issueType), results))
	close(results)
}

func TestStartSyncProcessStopsWhenRateLimitedWhileValidating(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		withRoutes(syncRoutes(), map[string][]fakeResponse{
			parseRoute: {rateLimitedResponse},
		}),
		typesOf(projectType, issueType),
	)

	require.ErrorIs(t, result.err, ErrJiraSource)
	require.ErrorIs(t, result.err, ErrRateLimited)
	assert.ErrorContains(t, result.err, "validating the queries")
	assert.Empty(t, result.data)
	assert.Equal(t, []string{serverInfoRequest, fieldRequest, parseRequest}, result.fake.paths())
}

func TestStartSyncProcessRequestsAreDeterministic(t *testing.T) {
	t.Parallel()

	typesToSync := map[string]source.MappingExtras{
		projectType:   {"projects": {}},
		componentType: {"components": {}},
		issueType: {
			"stories": {},
			"bugs":    {"jql": "${bug} AND ${open}"},
		},
	}
	routes := syncRoutes()

	requests := func() []string {
		result := runSync(t, routes, typesToSync, withConcurrency(1))
		recorded := result.fake.recorded()
		out := make([]string, 0, len(recorded))
		for _, request := range recorded {
			out = append(out, request.method+" "+request.path+"?"+request.query.Encode()+" "+request.body)
		}
		return out
	}

	first := requests()
	require.NotEmpty(t, first)
	for range 3 {
		assert.Equal(t, first, requests())
	}
}

func TestStartSyncProcessLogsASummary(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), typesOf(projectType, componentType, issueType))
	require.NoError(t, result.err)

	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	entry := summary[0]
	assert.Equal(t, "info", entry["@level"])
	assert.Equal(t, loggerName, entry["@module"])
	assert.InDelta(t, 2, entry["projects"], 0)
	assert.InDelta(t, 3, entry["components"], 0)
	assert.InDelta(t, 4, entry["issues"], 0)
	assert.InDelta(t, 0, entry["qualitySignals"], 0)
	assert.InDelta(t, 0, entry["securitySignals"], 0)
	assert.InDelta(t, 0, entry["issueAggregates"], 0)
	assert.InDelta(t, 0, entry["worklogTotals"], 0)
	assert.InDelta(t, 0, entry["withheld"], 0)
	assert.InDelta(t, 0, entry["invalidMappings"], 0)
	assert.InDelta(t, 0, entry["failedParts"], 0)
	assert.Equal(t, false, entry["stopped"])
}

func TestStartSyncProcessRefusesANonNumericProjectID(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		withRoutes(syncRoutes(), map[string][]fakeResponse{
			getRoute("/project/OPS", nil): {{body: `{"id":"10001 OR project = 1","key":"OPS","name":"Operations"}`}},
		}),
		typesOf(projectType, issueType),
	)

	require.ErrorIs(t, result.err, errInvalidProjectID)
	assert.ErrorContains(t, result.err, "project OPS: issue")
	assert.Equal(t, map[string]int{projectType: 2, issueType: 3}, countByType(result.data))
}

func TestStartSyncProcessInvalidConfigurationWithoutMappings(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), typesOf(projectType, issueType), func(s *sourceSettings) {
		s.issues.jql = "issuetype = Story ORDER BY created"
	})

	require.ErrorIs(t, result.err, ErrJiraSource)
	require.ErrorIs(t, result.err, errOrderBy)
	assert.ErrorContains(t, result.err, "the configuration of the issue data type: the query must not hold an ORDER BY clause")
	assert.Equal(t, map[string]int{projectType: 2}, countByType(result.data))
}

func TestSendGivesUpWhenTheContextIsDone(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := send(ctx, make(chan source.Data), source.Data{Type: projectType})
	require.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "sending project")
}

// pageValue returns the value at index of page, a page of values, as jira returns it.
func pageValue(t *testing.T, page string, index int) map[string]any {
	t.Helper()

	var decoded struct {
		Values []map[string]any `json:"values"`
	}
	require.NoError(t, json.Unmarshal([]byte(page), &decoded))
	require.Greater(t, len(decoded.Values), index)
	return decoded.Values[index]
}
