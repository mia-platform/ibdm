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
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	testProjectID      = "10000"
	testOtherProjectID = "10001"

	// testProjectBody is the project PROJ, with its lead and description, which only raw carries.
	testProjectBody = `{"self":"https://jira.example.com/rest/api/2/project/10000","id":"10000","key":"PROJ","name":"My Project",
		"description":"my description","lead":{"name":"my-user","displayName":"My User"},"projectTypeKey":"software",
		"projectCategory":{"self":"https://jira.example.com/rest/api/2/projectCategory/10000","id":"10000","name":"Platform","description":"my description"},
		"archived":false}`
	// testOtherProjectBody is the project OPS, without a category.
	testOtherProjectBody = `{"id":"10001","key":"OPS","name":"Operations","projectTypeKey":"business","archived":false}`

	// testProjectComponentsBody is the only page of the components of PROJ, with a lead, an
	// assignee and a description, which only raw carries.
	testProjectComponentsBody = `{"startAt":0,"maxResults":50,"total":2,"isLast":true,"values":[
		{"id":"10100","name":"api","description":"my description","lead":{"accountId":"my-account-id","displayName":"My User"},
			"assigneeType":"COMPONENT_LEAD","realAssignee":{"accountId":"my-account-id"},"projectId":10000,"issueCount":3},
		{"id":"10101","name":"web","projectId":10000}
	]}`
	testOtherComponentsBody = `{"startAt":0,"maxResults":50,"total":1,"isLast":true,"values":[{"id":"10102","name":"infra","project":"OPS","projectId":10001}]}`

	// testInvalidQueryOutcome is the outcome of an invalid query in a validation: Jira echoes
	// the query.
	testInvalidQueryOutcome = `{"errors":["Error in the JQL Query: 'my secret words' is not valid."]}`
	// testInvalidQueryBody answers a request Jira refuses: Jira echoes the query.
	testInvalidQueryBody = `{"errorMessages":["Error in the JQL Query: 'my secret words' is not valid."],"errors":{}}`
)

// testIssueFields are the fields every listing of work items asks for with no field selected.
var testIssueFields = func() []string {
	fields := slices.Clone(systemFields)
	slices.Sort(fields)
	return fields
}()

// testEpicParent is the parent of the work items of issueJSON: the epic PROJ-9, with its summary,
// status and priority, which the normalized parent leaves out.
const testEpicParent = `{"id":"10009","key":"PROJ-9","fields":{"summary":"my epic summary",
	"status":{"name":"In Progress","statusCategory":{"key":"indeterminate"}},"priority":{"name":"High"},
	"issuetype":{"id":"10000","name":"Epic","hierarchyLevel":1}}}`

// issueJSON returns a work item of the project with projectID and projectKey, child of the epic
// testEpicParent, with a summary and an assignee, read only for the mappings that ask for them.
func issueJSON(id int, projectID, projectKey string) string {
	return fmt.Sprintf(`{"id":"%d","key":"%s-%d","fields":{
		"summary":"my summary","assignee":{"name":"my-user"},
		"issuetype":{"id":"10001","name":"Story"},
		"status":{"name":"To Do","statusCategory":{"key":"new"}},
		"priority":{"name":"Medium"},"resolution":null,
		"created":"2026-01-10T09:30:00.000+0100","updated":"2026-01-15T10:00:00.000+0000","resolutiondate":null,"duedate":null,
		"labels":["backend"],"components":[{"id":"10100","name":"api"}],"fixVersions":[],"versions":[],
		"security":null,"parent":%s,"project":{"id":"%s","key":"%s"},
		"customfield_10010":3}}`, id, projectKey, id-10000, testEpicParent, projectID, projectKey)
}

// issuePage returns a page of the listing of the work items with ids of the project with
// projectID and projectKey, followed by the page with the token next, the last page when next is
// empty.
func issuePage(next, projectID, projectKey string, ids ...int) string {
	issues := make([]string, 0, len(ids))
	for _, id := range ids {
		issues = append(issues, issueJSON(id, projectID, projectKey))
	}
	return searchPage(next, issues...)
}

// searchPage returns a page of a search holding issues, followed by the page with the token
// next, the last page when next is empty.
func searchPage(next string, issues ...string) string {
	if next == "" {
		return fmt.Sprintf(`{"issues":[%s],"isLast":true}`, strings.Join(issues, ","))
	}
	return fmt.Sprintf(`{"issues":[%s],"isLast":false,"nextPageToken":%q}`, strings.Join(issues, ","), next)
}

// pageToken returns the token of the page with index of a listing, empty for the first page.
func pageToken(index int) string {
	if index == 0 {
		return ""
	}
	return fmt.Sprintf("page-token-%d", index)
}

// searchValues returns the query of the page with token of a search of jql asking for fields
// with maxResults.
func searchValues(jql, fields string, maxResults int, token string) url.Values {
	query := url.Values{
		"jql":        {jql},
		"fields":     {fields},
		"maxResults": {strconv.Itoa(maxResults)},
	}
	if token != "" {
		query.Set("nextPageToken", token)
	}
	return query
}

// listingRoute returns the route of the page with index of the listing of the work items that
// fragment selects in the project with projectID, asking for fields.
func listingRoute(projectID, fragment string, index int, fields []string) string {
	return getRoute(searchPath, searchValues(projectQuery(projectID, fragment), strings.Join(fields, ","), testPageSize, pageToken(index)))
}

// invalidQuery returns the route answering the validation of jql as invalid.
func invalidQuery(jql string) map[string][]fakeResponse {
	return map[string][]fakeResponse{queryOutcomeRoute(jql): {{body: testInvalidQueryOutcome}}}
}

// parseRoute is the route of every validation of queries.
var parseRoute = http.MethodPost + " " + testAPIRoot + jqlParsePath + "?" + url.Values{"validation": {"strict"}}.Encode()

// syncRoutes returns the routes of a site with the projects PROJ and OPS, their components and
// their work items selected by the default query: three in PROJ, over two pages, and one in OPS.
// The project search answers from the routes of the projects.
func syncRoutes() map[string][]fakeResponse {
	routes := connectionRoutes(fakeResponse{body: testServerInfo}, fakeResponse{body: testFieldList})
	maps.Copy(routes, map[string][]fakeResponse{
		getRoute("/project/PROJ", nil):           {{body: testProjectBody}},
		getRoute("/project/OPS", nil):            {{body: testOtherProjectBody}},
		getRoute("/project/PROJ/component", nil): {{body: testProjectComponentsBody}},
		getRoute("/project/OPS/component", nil):  {{body: testOtherComponentsBody}},

		listingRoute(testProjectID, defaultIssuesJQL, 0, testIssueFields):      {{body: issuePage(pageToken(1), testProjectID, testProjectKey, 10001, 10002)}},
		listingRoute(testProjectID, defaultIssuesJQL, 1, testIssueFields):      {{body: issuePage("", testProjectID, testProjectKey, 10003)}},
		listingRoute(testOtherProjectID, defaultIssuesJQL, 0, testIssueFields): {{body: issuePage("", testOtherProjectID, testOtherKey, 10010)}},
	})
	return routes
}

// withRoutes returns a copy of base with overrides applied.
func withRoutes(base, overrides map[string][]fakeResponse) map[string][]fakeResponse {
	out := maps.Clone(base)
	maps.Copy(out, overrides)
	return out
}

// withProjects sets the project keys of the settings.
func withProjects(keys ...string) func(*sourceSettings) {
	return func(s *sourceSettings) { s.projectKeys = keys }
}

// withConcurrency sets the maximum concurrency of the settings.
func withConcurrency(limit int) func(*sourceSettings) {
	return func(s *sourceSettings) { s.maxConcurrency = limit }
}

// typesOf returns the types to sync requesting every type in types without mappings.
func typesOf(types ...string) map[string]source.MappingExtras {
	typesToSync := make(map[string]source.MappingExtras, len(types))
	for _, dataType := range types {
		typesToSync[dataType] = source.MappingExtras{}
	}
	return typesToSync
}

// collectData drains a closed channel into a slice.
func collectData(t *testing.T, results <-chan source.Data) []source.Data {
	t.Helper()

	var data []source.Data
	for d := range results {
		data = append(data, d)
	}
	return data
}

// countByType counts the data by type.
func countByType(data []source.Data) map[string]int {
	counts := make(map[string]int)
	for _, d := range data {
		counts[d.Type]++
	}
	return counts
}

// byType returns the data of dataType, in order.
func byType(data []source.Data, dataType string) []source.Data {
	var out []source.Data
	for _, d := range data {
		if d.Type == dataType {
			out = append(out, d)
		}
	}
	return out
}

// valueAt returns the value at the dotted path of the values of d.
func valueAt(t *testing.T, d source.Data, path string) any {
	t.Helper()

	var node any = d.Values
	for part := range strings.SplitSeq(path, ".") {
		object, ok := node.(map[string]any)
		require.True(t, ok, "%s is not an object at %s", path, part)
		node, ok = object[part]
		require.True(t, ok, "%s has no %s", path, part)
	}
	return node
}

// issueIDs returns the ids of the work items in data, in order.
func issueIDs(t *testing.T, data []source.Data) []string {
	t.Helper()

	ids := make([]string, 0, len(data))
	for _, d := range byType(data, issueType) {
		id, ok := valueAt(t, d, "issue.id").(string)
		require.True(t, ok)
		ids = append(ids, id)
	}
	return ids
}

// syncResult is the outcome of a sync run by runSync.
type syncResult struct {
	data []source.Data
	err  error
	logs string
	fake *fakeJira
	src  *Source
}

// runSync runs a sync of typesToSync against routes, with the settings changed by options,
// and returns what it emitted, logged and returned. The results channel is closed once the sync
// returns, so a worker still sending would make the test panic.
func runSync(t *testing.T, routes map[string][]fakeResponse, typesToSync map[string]source.MappingExtras, options ...func(*sourceSettings)) syncResult {
	t.Helper()

	fake := newFakeJira(routes)
	return runSyncWith(t, fake, fake, typesToSync, options...)
}

// runSyncWith runs a sync as runSync does, against handler, recording through fake.
func runSyncWith(t *testing.T, handler http.Handler, fake *fakeJira, typesToSync map[string]source.MappingExtras, options ...func(*sourceSettings)) syncResult {
	t.Helper()

	src, _ := newTestSource(t, handler, append([]func(*sourceSettings){withProjects(testProjectKey, testOtherKey)}, options...)...)

	ctx, logs := contextWithLogger(t)
	results := make(chan source.Data)
	collected := make(chan []source.Data)
	go func() {
		var data []source.Data
		for d := range results {
			data = append(data, d)
		}
		collected <- data
	}()

	err := src.StartSyncProcess(ctx, typesToSync, results)
	close(results)

	return syncResult{data: <-collected, err: err, logs: logs.String(), fake: fake, src: src}
}

// logEntry is a decoded log line.
type logEntry map[string]any

// logEntries decodes the JSON log lines of logs.
func logEntries(t *testing.T, logs string) []logEntry {
	t.Helper()

	var entries []logEntry
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var entry logEntry
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		entries = append(entries, entry)
	}
	return entries
}

// entriesWithMessage returns the log entries with message.
func entriesWithMessage(t *testing.T, logs, message string) []logEntry {
	t.Helper()

	var out []logEntry
	for _, entry := range logEntries(t, logs) {
		if entry["@message"] == message {
			out = append(out, entry)
		}
	}
	return out
}

// issueSearches returns the searches of work items among the recorded requests, as their JQL
// and page token.
func issueSearches(fake *fakeJira) []string {
	var searches []string
	for _, request := range fake.recorded() {
		if request.path == testAPIRoot+searchPath {
			searches = append(searches, request.query.Get("jql")+" @"+request.query.Get("nextPageToken"))
		}
	}
	return searches
}

// atoi converts text to an int, failing the test when it is not a number.
func atoi(t *testing.T, text string) int {
	t.Helper()

	number, err := strconv.Atoi(text)
	require.NoError(t, err)
	return number
}
