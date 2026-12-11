// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// testOpenBugs is the resolved query of ${bug} AND ${open} with the default definitions.
	testOpenBugs = "(issuetype = Bug) AND (statusCategory != Done)"
	// testOpenCriticalBugs is the resolved query of ${bug} AND ${open} AND ${critical}.
	testOpenCriticalBugs = "(issuetype = Bug) AND (statusCategory != Done) AND (priority = Highest)"
	// testOpenSecurity is the resolved query of ${security} AND ${open}.
	testOpenSecurity = "(labels = security OR level is not EMPTY) AND (statusCategory != Done)"
)

// testItem is a work item of a signals fixture. Empty values are left out of its fields.
type testItem struct {
	id         int
	created    string
	updated    string
	resolved   string
	priority   string
	status     string
	category   string
	issueType  string
	labels     []string
	components []string
	parent     string
	epic       string
}

// json returns the work item as Jira returns it, with a summary and an assignee, which the
// source drops.
func (i testItem) json() string {
	fields := map[string]any{
		"summary":  "my summary",
		"assignee": map[string]any{"name": "my-user"},
		"project":  map[string]any{"id": testProjectID, "key": testProjectKey},
		"labels":   nonNil(i.labels),
	}
	setIf := func(key string, value any, set bool) {
		if set {
			fields[key] = value
		}
	}
	setIf("created", i.created, i.created != "")
	setIf("updated", i.updated, i.updated != "")
	setIf("resolutiondate", i.resolved, i.resolved != "")
	setIf("priority", map[string]any{"name": i.priority}, i.priority != "")
	setIf("status", map[string]any{"name": i.status, "statusCategory": map[string]any{"key": i.category}}, i.status != "")
	setIf("issuetype", map[string]any{"id": "10002", "name": i.issueType}, i.issueType != "")
	setIf("parent", map[string]any{"id": "10000", "key": i.parent}, i.parent != "")
	setIf(testEpicLinkID, i.epic, i.epic != "")
	components := make([]any, 0, len(i.components))
	for n, name := range i.components {
		components = append(components, map[string]any{"id": strconv.Itoa(10100 + n), "name": name})
	}
	fields["components"] = components

	encoded, _ := json.Marshal(map[string]any{"id": strconv.Itoa(i.id), "key": fmt.Sprintf("PROJ-%d", i.id-10000), "fields": fields})
	return string(encoded)
}

// itemsBody returns a search response holding items, starting at startAt in a result set of
// total items.
func itemsBody(startAt, total int, items ...testItem) string {
	issues := make([]string, 0, len(items))
	for _, item := range items {
		issues = append(issues, item.json())
	}
	return fmt.Sprintf(`{"startAt":%d,"maxResults":%d,"total":%d,"issues":[%s],"warningMessages":[]}`,
		startAt, testPageSize, total, strings.Join(issues, ","))
}

// signalsListing returns the routes of the listing of query, asking for fields, holding items
// over pages of testPageSize.
func signalsListing(query string, fields []string, items ...testItem) map[string][]fakeResponse {
	routes := make(map[string][]fakeResponse)
	jql := listingJQL(query, "")
	for startAt := 0; startAt < len(items) || startAt == 0; startAt += testPageSize {
		page := items[startAt:min(startAt+testPageSize, len(items))]
		routes[getRoute(searchPath, searchQuery(jql, startAt, strings.Join(fields, ",")))] = []fakeResponse{{body: itemsBody(startAt, len(items), page...)}}
	}
	return routes
}

// countRoute returns the route of the count of query, answering total.
func countRoute(query string, total int) map[string][]fakeResponse {
	return map[string][]fakeResponse{
		getRoute(searchPath, url.Values{"jql": {query}, "maxResults": {"0"}}): {{body: fmt.Sprintf(`{"startAt":0,"maxResults":0,"total":%d,"issues":[]}`, total)}},
	}
}

// firstRoute returns the route of the first work item of query in order, read with field,
// answering items.
func firstRoute(query, order, field string, items ...testItem) map[string][]fakeResponse {
	return map[string][]fakeResponse{
		getRoute(searchPath, url.Values{"jql": {query + " " + order}, "maxResults": {"1"}, "fields": {field}}): {{body: itemsBody(0, len(items), items...)}},
	}
}

// validationRoutes returns the routes validating each query.
func validationRoutes(queries ...string) map[string][]fakeResponse {
	routes := make(map[string][]fakeResponse, len(queries))
	for _, query := range queries {
		routes[getRoute(searchPath, validationQuery(query))] = []fakeResponse{{body: testValidationBody}}
	}
	return routes
}

// signalsRoutes returns syncRoutes with every route of overrides added.
func signalsRoutes(overrides ...map[string][]fakeResponse) map[string][]fakeResponse {
	routes := syncRoutes()
	for _, override := range overrides {
		maps.Copy(routes, override)
	}
	return routes
}

// projectScoped returns the query of fragment restricted to the project with projectID.
func projectScoped(projectID, fragment string) string {
	return projectQuery(projectID, fragment)
}

// metricsOf returns the metrics value of d.
func metricsOf(t *testing.T, d source.Data) map[string]any {
	t.Helper()

	metrics, ok := d.Values[metricsValuesKey].(map[string]any)
	require.True(t, ok, "the %s has no metrics", d.Type)
	return metrics
}

// aggregateMapping returns the types to sync requesting one issueAggregate mapping holding
// metrics.
func aggregateMapping(metrics ...map[string]any) map[string]source.MappingExtras {
	definitions := make([]any, 0, len(metrics))
	for _, metric := range metrics {
		definitions = append(definitions, metric)
	}
	return map[string]source.MappingExtras{issueAggregateType: {"aggregates": {"metrics": definitions}}}
}

// builtInQualityMetrics are the metrics of the built-in quality signals mapping.
func builtInQualityMetrics() []any {
	return []any{
		map[string]any{"name": "openBugs", "jql": "${bug} AND ${open}", "aggregation": "count", "groupBy": "priority"},
		map[string]any{"name": "openBugsOutOfSla", "jql": "${bug} AND ${open}", "aggregation": "countOlderThan", "groupBy": "priority"},
		map[string]any{"name": "oldestOpenCriticalBug", "jql": "${bug} AND ${open} AND ${critical}", "aggregation": "oldest"},
	}
}

// builtInSecurityMetrics are the metrics of the built-in security signals mapping.
func builtInSecurityMetrics() []any {
	return []any{
		map[string]any{"name": "openSecurityIssues", "jql": "${security} AND ${open}", "aggregation": "count", "groupBy": "priority"},
	}
}

// withSLADays sets the service level thresholds of the settings.
func withSLADays(slaDays map[string]int) func(*settings) {
	return func(s *settings) { s.slaDays = slaDays }
}

// zeroPriorities returns the groups of every default priority, at zero, with overrides.
func zeroPriorities(overrides map[string]any) map[string]any {
	groups := make(map[string]any, len(defaultPriorities)+len(overrides))
	for _, priority := range defaultPriorities {
		groups[priority] = 0
	}
	maps.Copy(groups, overrides)
	return groups
}

func TestSignalsAggregations(t *testing.T) {
	t.Parallel()

	openBugs := projectScoped(testProjectID, testOpenBugs)

	testCases := map[string]struct {
		metric   map[string]any
		routes   map[string][]fakeResponse
		options  []func(*settings)
		expected any
	}{
		"count": {
			metric:   map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count"},
			routes:   countRoute(openBugs, 7),
			expected: 7,
		},
		"count grouped by priority keeps every configured priority": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count", "groupBy": "priority"},
			routes: signalsListing(openBugs, []string{"priority"},
				testItem{id: 10001, priority: "High"}, testItem{id: 10002, priority: "High"},
				testItem{id: 10003}, testItem{id: 10004, priority: "Critical"},
			),
			expected: map[string]any{"total": 4, "groups": zeroPriorities(map[string]any{"High": 2, "(none)": 1, "Critical": 1})},
		},
		"count grouped by epic link": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count", "groupBy": "epic"},
			routes: signalsListing(openBugs, []string{testEpicLinkID},
				testItem{id: 10001, epic: "PROJ-1"}, testItem{id: 10002, epic: "PROJ-1"},
				testItem{id: 10003, epic: "PROJ-7"}, testItem{id: 10004},
			),
			expected: map[string]any{"total": 4, "groups": map[string]any{"PROJ-1": 2, "PROJ-7": 1, "(none)": 1}},
		},
		"count grouped by a field with several values": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count", "groupBy": "label"},
			routes: signalsListing(openBugs, []string{"labels"},
				testItem{id: 10001, labels: []string{"backend", "api", "api"}}, testItem{id: 10002, labels: []string{"backend"}},
				testItem{id: 10003},
			),
			expected: map[string]any{"total": 3, "groups": map[string]any{"backend": 2, "api": 1, "(none)": 1}},
		},
		"oldest": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "oldest"},
			routes: firstRoute(openBugs, "ORDER BY created ASC", "created",
				testItem{id: 10003, created: "2026-01-05T09:00:00.000+0000"},
			),
			expected: map[string]any{"key": "PROJ-3", "created": "2026-01-05T09:00:00Z", "ageDays": 10},
		},
		"oldest without a match": {
			metric:   map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "oldest"},
			routes:   firstRoute(openBugs, "ORDER BY created ASC", "created"),
			expected: nil,
		},
		"count older than days": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "countOlderThan", "days": 7},
			routes: signalsListing(openBugs, []string{"created"},
				testItem{id: 10001, created: "2026-01-01T10:00:00.000+0000"},
				testItem{id: 10002, created: "2026-01-10T10:00:00.000+0000"},
				testItem{id: 10003, created: "2026-01-08T09:00:00.000+0000"},
				testItem{id: 10004, created: "2026-01-08T10:00:00.000+0000"},
			),
			expected: 2,
		},
		"count older than the service levels of the priorities": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "countOlderThan", "groupBy": "priority"},
			routes: signalsListing(openBugs, []string{"created", "priority"},
				testItem{id: 10001, priority: "Highest", created: "2026-01-12T10:00:00.000+0000"},
				testItem{id: 10002, priority: "Highest", created: "2026-01-14T10:00:00.000+0000"},
				testItem{id: 10003, priority: "High", created: "2026-01-05T10:00:00.000+0000"},
				testItem{id: 10004, priority: "Medium", created: "2025-12-01T10:00:00.000+0000"},
			),
			options: []func(*settings){withSLADays(map[string]int{"Highest": 2, "High": 7})},
			expected: map[string]any{"total": 2, "groups": map[string]any{
				"Highest": 1, "High": 1, "Medium": nil, "Low": nil, "Lowest": nil,
			}},
		},
		"count older than without thresholds is null": {
			metric:   map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "countOlderThan", "groupBy": "priority"},
			expected: nil,
		},
		"count in a window": {
			metric:   map[string]any{"name": "m", "jql": "${bug}", "aggregation": "countInWindow", "field": "created", "days": 30},
			routes:   countRoute(projectScoped(testProjectID, "(issuetype = Bug)")+" AND created >= -30d", 5),
			expected: 5,
		},
		"count in a window grouped by status category": {
			metric: map[string]any{"name": "m", "jql": "${bug}", "aggregation": "countInWindow", "field": "resolved", "days": 7, "groupBy": "statusCategory"},
			routes: signalsListing(projectScoped(testProjectID, "(issuetype = Bug)")+" AND resolved >= -7d", []string{"status"},
				testItem{id: 10001, status: "Done", category: "done"}, testItem{id: 10002, status: "Closed", category: "done"},
			),
			expected: map[string]any{"total": 2, "groups": map[string]any{"done": 2}},
		},
		"average resolution days": {
			metric: map[string]any{"name": "m", "jql": "${bug}", "aggregation": "averageResolutionDays", "days": 30},
			routes: signalsListing(projectScoped(testProjectID, "(issuetype = Bug)")+" AND resolved >= -30d", []string{"created", "resolutiondate"},
				testItem{id: 10001, created: "2026-01-01T00:00:00.000+0000", resolved: "2026-01-02T00:00:00.000+0000"},
				testItem{id: 10002, created: "2026-01-01T00:00:00.000+0000", resolved: "2026-01-03T00:00:00.000+0000"},
				testItem{id: 10003, created: "2026-01-01T00:00:00.000+0000", resolved: "2026-01-03T12:00:00.000+0000"},
			),
			expected: 1.8,
		},
		"average resolution days without a match": {
			metric:   map[string]any{"name": "m", "jql": "${bug}", "aggregation": "averageResolutionDays", "days": 30},
			routes:   signalsListing(projectScoped(testProjectID, "(issuetype = Bug)")+" AND resolved >= -30d", []string{"created", "resolutiondate"}),
			expected: nil,
		},
		"last updated": {
			metric: map[string]any{"name": "m", "jql": "${bug}", "aggregation": "lastUpdated"},
			routes: firstRoute(projectScoped(testProjectID, "(issuetype = Bug)"), "ORDER BY updated DESC", "updated",
				testItem{id: 10001, updated: "2026-01-14T18:00:00.000-0500"},
			),
			expected: "2026-01-14T23:00:00Z",
		},
		"last updated without a match": {
			metric:   map[string]any{"name": "m", "jql": "${bug}", "aggregation": "lastUpdated"},
			routes:   firstRoute(projectScoped(testProjectID, "(issuetype = Bug)"), "ORDER BY updated DESC", "updated"),
			expected: nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			routes := signalsRoutes(tc.routes, validationRoutes(testOpenBugs, "(issuetype = Bug)"))
			options := append([]func(*settings){withProjects(testProjectKey)}, tc.options...)
			result := runSync(t, routes, aggregateMapping(tc.metric), options...)
			require.NoError(t, result.err)

			items := byType(result.data, issueAggregateType)
			require.Len(t, items, 1)
			assert.Equal(t, map[string]any{"m": tc.expected}, metricsOf(t, items[0]))
		})
	}
}

func TestSignalsCountsReadOnlyTheTotal(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		signalsRoutes(countRoute(projectScoped(testProjectID, testOpenBugs), 7), validationRoutes(testOpenBugs)),
		aggregateMapping(map[string]any{"name": "openBugs", "jql": "${bug} AND ${open}", "aggregation": "count"}),
		withProjects(testProjectKey),
	)
	require.NoError(t, result.err)

	var searches []url.Values
	for _, request := range result.fake.recorded() {
		if request.path == searchRequest && request.query.Get("validateQuery") == "" {
			searches = append(searches, request.query)
		}
	}
	require.Len(t, searches, 1)
	assert.Equal(t, url.Values{"jql": {"project = 10000 AND ((issuetype = Bug) AND (statusCategory != Done))"}, "maxResults": {"0"}}, searches[0])
}

func TestSignalsBuiltInMetrics(t *testing.T) {
	t.Parallel()

	routes := signalsRoutes(
		validationRoutes(testOpenBugs, testOpenCriticalBugs, testOpenSecurity),
		signalsListing(projectScoped(testProjectID, testOpenBugs), []string{"created", "priority"},
			testItem{id: 10001, priority: "Highest", created: "2026-01-01T10:00:00.000+0000"},
			testItem{id: 10002, priority: "High", created: "2026-01-14T10:00:00.000+0000"},
			testItem{id: 10003, priority: "High", created: "2026-01-02T10:00:00.000+0000"},
		),
		firstRoute(projectScoped(testProjectID, testOpenCriticalBugs), "ORDER BY created ASC", "created",
			testItem{id: 10001, created: "2026-01-01T10:00:00.000+0000"},
		),
		signalsListing(projectScoped(testProjectID, testOpenSecurity), []string{"priority"},
			testItem{id: 10005, priority: "Low"},
		),
	)
	typesToSync := map[string]source.MappingExtras{
		qualitySignalsType:  {"qualitysignals": {"metrics": builtInQualityMetrics()}},
		securitySignalsType: {"securitysignals": {"metrics": builtInSecurityMetrics()}},
	}

	result := runSync(t, routes, typesToSync, withProjects(testProjectKey), withSLADays(map[string]int{"Highest": 2, "High": 7}))
	require.NoError(t, result.err)

	siteURL := result.src.site.url
	site := map[string]any{"key": strings.TrimPrefix(siteURL, "http://"), "url": siteURL}

	quality := byType(result.data, qualitySignalsType)
	require.Len(t, quality, 1)
	assert.Equal(t, testFixedTime, quality[0].Time)
	assert.Nil(t, quality[0].Mappings)
	assert.Equal(t, map[string]any{
		"site":       site,
		"project":    map[string]any{"id": "10000", "key": "PROJ"},
		"computedAt": "2026-01-15T10:00:00Z",
		"metrics": map[string]any{
			"openBugs":         map[string]any{"total": 3, "groups": zeroPriorities(map[string]any{"Highest": 1, "High": 2})},
			"openBugsOutOfSla": map[string]any{"total": 2, "groups": zeroPriorities(map[string]any{"Highest": 1, "High": 1, "Medium": nil, "Low": nil, "Lowest": nil})},
			"oldestOpenCriticalBug": map[string]any{
				"key": "PROJ-1", "created": "2026-01-01T10:00:00Z", "ageDays": 14,
			},
		},
	}, quality[0].Values)

	security := byType(result.data, securitySignalsType)
	require.Len(t, security, 1)
	assert.Equal(t, testFixedTime, security[0].Time)
	assert.Equal(t, "2026-01-15T10:00:00Z", security[0].Values[computedAtValuesKey])
	assert.Equal(t, map[string]any{
		"openSecurityIssues": map[string]any{"total": 1, "groups": zeroPriorities(map[string]any{"Low": 1})},
	}, metricsOf(t, security[0]))

	assert.Equal(t, []string{
		"project = 10000 AND ((issuetype = Bug) AND (statusCategory != Done) AND (priority = Highest)) ORDER BY created ASC @",
		"(project = 10000 AND ((issuetype = Bug) AND (statusCategory != Done))) ORDER BY id ASC @0",
		"(project = 10000 AND ((issuetype = Bug) AND (statusCategory != Done))) ORDER BY id ASC @2",
		"(project = 10000 AND ((labels = security OR level is not EMPTY) AND (statusCategory != Done))) ORDER BY id ASC @0",
	}, issueSearches(result.fake), "the metrics sharing a query share one listing")
}

func TestSignalsShareReadsOfTheSameQuery(t *testing.T) {
	t.Parallel()

	openBugs := projectScoped(testProjectID, testOpenBugs)
	routes := signalsRoutes(
		validationRoutes(testOpenBugs),
		signalsListing(openBugs, []string{"created", "labels", "updated"},
			testItem{id: 10001, labels: []string{"api"}, created: "2026-01-01T10:00:00.000+0000", updated: "2026-01-03T10:00:00.000+0000"},
			testItem{id: 10002, created: "2025-12-01T10:00:00.000+0000", updated: "2026-01-14T10:00:00.000+0000"},
			testItem{id: 10003, created: "2025-12-01T10:00:00.000+0000", updated: "2026-01-02T10:00:00.000+0000"},
		),
	)
	metric := func(name, aggregation string, extra map[string]any) map[string]any {
		definition := map[string]any{"name": name, "jql": "${bug} AND ${open}", "aggregation": aggregation}
		maps.Copy(definition, extra)
		return definition
	}

	result := runSync(t, routes, aggregateMapping(
		metric("total", "count", nil),
		metric("byLabel", "count", map[string]any{"groupBy": "label"}),
		metric("oldest", "oldest", nil),
		metric("latest", "lastUpdated", nil),
		metric("older", "countOlderThan", map[string]any{"days": 20}),
	), withProjects(testProjectKey))
	require.NoError(t, result.err)

	items := byType(result.data, issueAggregateType)
	require.Len(t, items, 1)
	assert.Equal(t, map[string]any{
		"total":   3,
		"byLabel": map[string]any{"total": 3, "groups": map[string]any{"api": 1, "(none)": 2}},
		"oldest":  map[string]any{"key": "PROJ-2", "created": "2025-12-01T10:00:00Z", "ageDays": 45},
		"latest":  "2026-01-14T10:00:00Z",
		"older":   2,
	}, metricsOf(t, items[0]))
	assert.Equal(t, []string{
		"(project = 10000 AND ((issuetype = Bug) AND (statusCategory != Done))) ORDER BY id ASC @0",
		"(project = 10000 AND ((issuetype = Bug) AND (statusCategory != Done))) ORDER BY id ASC @2",
	}, issueSearches(result.fake), "one listing serves every metric of the query")
}

func TestSignalsShareReadsOfTheSameShape(t *testing.T) {
	t.Parallel()

	openBugs := projectScoped(testProjectID, testOpenBugs)
	routes := signalsRoutes(
		validationRoutes(testOpenBugs),
		countRoute(openBugs, 4),
		firstRoute(openBugs, "ORDER BY created ASC", "created", testItem{id: 10002, created: "2026-01-14T10:00:00.000+0000"}),
		firstRoute(openBugs, "ORDER BY updated DESC", "updated", testItem{id: 10003, updated: "2026-01-15T09:00:00.000+0000"}),
	)

	result := runSync(t, routes, aggregateMapping(
		map[string]any{"name": "a", "jql": "${bug} AND ${open}", "aggregation": "count"},
		map[string]any{"name": "b", "jql": "${bug} AND ${open}", "aggregation": "count"},
		map[string]any{"name": "c", "jql": "${bug} AND ${open}", "aggregation": "oldest"},
		map[string]any{"name": "d", "jql": "${bug} AND ${open}", "aggregation": "lastUpdated"},
	), withProjects(testProjectKey))
	require.NoError(t, result.err)

	items := byType(result.data, issueAggregateType)
	require.Len(t, items, 1)
	assert.Equal(t, map[string]any{
		"a": 4, "b": 4,
		"c": map[string]any{"key": "PROJ-2", "created": "2026-01-14T10:00:00Z", "ageDays": 1},
		"d": "2026-01-15T09:00:00Z",
	}, metricsOf(t, items[0]))
	assert.Len(t, issueSearches(result.fake), 3, "one count, one oldest and one latest read")
}

func TestSignalsValidateEveryQueryOnceBeforeTheProjects(t *testing.T) {
	t.Parallel()

	routes := signalsRoutes(validationRoutes(testOpenBugs, testOpenSecurity))
	for _, projectID := range []string{testProjectID, testOtherProjectID} {
		maps.Copy(routes, countRoute(projectScoped(projectID, testOpenBugs), 1))
		maps.Copy(routes, countRoute(projectScoped(projectID, testOpenSecurity), 2))
	}
	count := func(name, jql string) any {
		return []any{map[string]any{"name": name, "jql": jql, "aggregation": "count"}}
	}
	typesToSync := map[string]source.MappingExtras{
		issueType:           {"issues": {"jql": "${bug} AND ${open}"}},
		qualitySignalsType:  {"quality": {"metrics": count("bugs", "${bug} AND ${open}")}},
		securitySignalsType: {"security": {"metrics": count("security", "${security} AND ${open}")}},
		issueAggregateType: {
			"aggregate-a": {"metrics": count("bugs", "(issuetype = Bug) AND (statusCategory != Done)")},
			"aggregate-b": {"metrics": count("security", "${security} AND ${open}")},
		},
	}
	maps.Copy(routes, map[string][]fakeResponse{
		listingRoute(testProjectID, testOpenBugs, 0, testIssueFields):      {{body: issuePage(0, 0, testProjectID, testProjectKey)}},
		listingRoute(testOtherProjectID, testOpenBugs, 0, testIssueFields): {{body: issuePage(0, 0, testOtherProjectID, testOtherKey)}},
	})

	result := runSync(t, routes, typesToSync)
	require.NoError(t, result.err)
	assert.Equal(t, map[string]int{qualitySignalsType: 2, securitySignalsType: 2, issueAggregateType: 4}, countByType(result.data))

	var validations []string
	firstProject := -1
	for i, request := range result.fake.recorded() {
		if request.query.Get("validateQuery") != "" {
			validations = append(validations, request.query.Get("jql"))
			assert.Equal(t, -1, firstProject, "every query is validated before the projects are read")
		}
		if strings.HasPrefix(request.path, testAPIRoot+projectPath) && firstProject < 0 {
			firstProject = i
		}
	}
	assert.Equal(t, []string{testOpenBugs, testOpenSecurity}, validations)
}

func TestSignalsFailingQueryWithholdsOnlyItsItem(t *testing.T) {
	t.Parallel()

	routes := signalsRoutes(validationRoutes(testOpenBugs, testOpenCriticalBugs, testOpenSecurity))
	for _, project := range []struct{ id, key string }{{testProjectID, testProjectKey}, {testOtherProjectID, testOtherKey}} {
		maps.Copy(routes, signalsListing(projectScoped(project.id, testOpenBugs), []string{"created", "priority"}, testItem{id: 10001, priority: "High", created: "2026-01-01T10:00:00.000+0000"}))
		maps.Copy(routes, firstRoute(projectScoped(project.id, testOpenCriticalBugs), "ORDER BY created ASC", "created"))
		maps.Copy(routes, signalsListing(projectScoped(project.id, testOpenSecurity), []string{"priority"}))
	}
	routes[getRoute(searchPath, searchQuery(listingJQL(projectScoped(testProjectID, testOpenBugs), ""), 0, "created,priority"))] = []fakeResponse{failingResponse}

	typesToSync := map[string]source.MappingExtras{
		qualitySignalsType:  {"qualitysignals": {"metrics": builtInQualityMetrics()}},
		securitySignalsType: {"securitysignals": {"metrics": builtInSecurityMetrics()}},
	}
	result := runSync(t, routes, typesToSync, withSLADays(map[string]int{"Highest": 2}))

	require.ErrorIs(t, result.err, ErrJiraSource)
	assert.ErrorContains(t, result.err, "project PROJ: qualitySignals: metric openBugs, openBugsOutOfSla: jira API returned status 500 for /search")
	assert.NotContains(t, result.err.Error(), "OPS")

	quality := byType(result.data, qualitySignalsType)
	require.Len(t, quality, 1)
	assert.Equal(t, "OPS", valueAt(t, quality[0], "project.key"))
	assert.Len(t, byType(result.data, securitySignalsType), 2)

	withheld := entriesWithMessage(t, result.logs, "a signals item cannot be computed, it is withheld")
	require.Len(t, withheld, 1)
	assert.Equal(t, "error", withheld[0]["@level"])
	assert.Equal(t, "PROJ", withheld[0]["project"])
	assert.Equal(t, qualitySignalsType, withheld[0]["type"])
	assert.Equal(t, "qualitysignals", withheld[0]["mapping"])
	assert.Equal(t, "openBugs, openBugsOutOfSla", withheld[0]["metric"])

	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 1, summary[0]["withheld"], 0)
	assert.InDelta(t, 1, summary[0]["failedParts"], 0)
	assert.InDelta(t, 1, summary[0]["qualitySignals"], 0)
	assert.InDelta(t, 2, summary[0]["securitySignals"], 0)
	assert.InDelta(t, 0, summary[0]["issueAggregates"], 0)
}

func TestSignalsWithholdOnFailures(t *testing.T) {
	t.Parallel()

	openBugs := projectScoped(testProjectID, testOpenBugs)
	broken := strings.Replace(itemsBody(0, 1, testItem{id: 10001, created: "2026-01-01T10:00:00.000+0000"}), "2026-01-01T10:00:00.000+0000", "not a date", 1)

	testCases := map[string]struct {
		metric        map[string]any
		routes        map[string][]fakeResponse
		expectedError string
	}{
		"a count with warnings": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count"},
			routes: map[string][]fakeResponse{
				getRoute(searchPath, url.Values{"jql": {openBugs}, "maxResults": {"0"}}): {{body: `{"total":1,"issues":[],"warningMessages":["The value 'x' does not exist."]}`}},
			},
			expectedError: "metric m: jira search returned warnings (1 warnings)",
		},
		"a first work item with warnings": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "lastUpdated"},
			routes: map[string][]fakeResponse{
				getRoute(searchPath, url.Values{"jql": {openBugs + " ORDER BY updated DESC"}, "maxResults": {"1"}, "fields": {"updated"}}): {{body: `{"total":1,"issues":[],"warningMessages":["The value 'x' does not exist."]}`}},
			},
			expectedError: "metric m: jira search returned warnings (1 warnings)",
		},
		"a first work item failing": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "oldest"},
			routes: map[string][]fakeResponse{
				getRoute(searchPath, url.Values{"jql": {openBugs + " ORDER BY created ASC"}, "maxResults": {"1"}, "fields": {"created"}}): {failingResponse},
			},
			expectedError: "metric m: jira API returned status 500 for /search",
		},
		"a first work item without its date": {
			metric:        map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "oldest"},
			routes:        firstRoute(openBugs, "ORDER BY created ASC", "created", testItem{id: 10001}),
			expectedError: "metric m: work item 10001 has no created date",
		},
		"a first work item that cannot be decoded": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "oldest"},
			routes: map[string][]fakeResponse{
				getRoute(searchPath, url.Values{"jql": {openBugs + " ORDER BY created ASC"}, "maxResults": {"1"}, "fields": {"created"}}): {{body: broken}},
			},
			expectedError: "metric m: failed to decode field created of work item 10001",
		},
		"a listed work item that cannot be decoded": {
			metric: map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "countOlderThan", "days": 1},
			routes: map[string][]fakeResponse{
				getRoute(searchPath, searchQuery(listingJQL(openBugs, ""), 0, "created")): {{body: broken}},
			},
			expectedError: "metric m: failed to decode field created of work item 10001",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := runSync(t, signalsRoutes(validationRoutes(testOpenBugs), tc.routes), aggregateMapping(tc.metric), withProjects(testProjectKey))

			require.ErrorIs(t, result.err, ErrJiraSource)
			assert.ErrorContains(t, result.err, "project PROJ: issueAggregate: "+tc.expectedError)
			assert.Empty(t, byType(result.data, issueAggregateType))
			assert.NotContains(t, result.logs, "not a date")

			summary := entriesWithMessage(t, result.logs, "sync completed")
			require.Len(t, summary, 1)
			assert.InDelta(t, 1, summary[0]["withheld"], 0)
		})
	}
}

func TestSignalsBoundTheGroups(t *testing.T) {
	t.Parallel()

	openBugs := projectScoped(testProjectID, testOpenBugs)
	routes := signalsRoutes(validationRoutes(testOpenBugs), signalsListing(openBugs, []string{"labels"},
		testItem{id: 10001, labels: []string{"a", "b", "c"}}, testItem{id: 10002, labels: []string{"a", "b"}},
		testItem{id: 10003, labels: []string{"a", "d"}},
	))
	typesToSync := map[string]source.MappingExtras{issueAggregateType: {"aggregates": {
		"maxGroups": 2,
		"metrics":   []any{map[string]any{"name": "byLabel", "jql": "${bug} AND ${open}", "aggregation": "count", "groupBy": "label"}},
	}}}

	result := runSync(t, routes, typesToSync, withProjects(testProjectKey))
	require.NoError(t, result.err)

	items := byType(result.data, issueAggregateType)
	require.Len(t, items, 1)
	assert.Equal(t, map[string]any{
		"byLabel": map[string]any{"total": 3, "groups": map[string]any{"a": 3, "b": 2, "(other)": 2}},
	}, metricsOf(t, items[0]))

	warnings := entriesWithMessage(t, result.logs, "a metric has more groups than its bound, the rest are counted together")
	require.Len(t, warnings, 1)
	assert.Equal(t, "warn", warnings[0]["@level"])
	assert.Equal(t, "byLabel", warnings[0]["metric"])
	assert.Equal(t, "PROJ", warnings[0]["project"])
	assert.Equal(t, issueAggregateType, warnings[0]["type"])
	assert.InDelta(t, 4, warnings[0]["groups"], 0)
	assert.InDelta(t, 2, warnings[0]["maxGroups"], 0)
}

func TestSignalsComponentScope(t *testing.T) {
	t.Parallel()

	bugs := "(issuetype = Bug)"
	routes := signalsRoutes(
		validationRoutes(bugs),
		countRoute(projectScoped(testProjectID, bugs)+" AND component = 10100", 2),
		countRoute(projectScoped(testProjectID, bugs)+" AND component = 10101", 0),
		countRoute(projectScoped(testProjectID, bugs), 9),
	)
	metrics := []any{map[string]any{"name": "bugs", "jql": "${bug}", "aggregation": "count"}}
	typesToSync := map[string]source.MappingExtras{
		componentType: {"components": {}},
		issueAggregateType: {
			"per-component": {"scope": "component", "metrics": metrics},
			"per-project":   {"metrics": metrics},
		},
	}

	result := runSync(t, routes, typesToSync, withProjects(testProjectKey))
	require.NoError(t, result.err)

	items := byType(result.data, issueAggregateType)
	require.Len(t, items, 3)
	for _, item := range items[:2] {
		assert.Equal(t, []string{"per-component"}, item.Mappings)
		assert.Equal(t, map[string]any{"id": "10000", "key": "PROJ"}, item.Values[projectValuesKey])
	}
	assert.Equal(t, map[string]any{"id": "10100", "name": "api"}, items[0].Values[componentType])
	assert.Equal(t, map[string]any{"bugs": 2}, metricsOf(t, items[0]))
	assert.Equal(t, map[string]any{"id": "10101", "name": "web"}, items[1].Values[componentType])
	assert.Equal(t, map[string]any{"bugs": 0}, metricsOf(t, items[1]))

	perProject := items[2]
	assert.Equal(t, []string{"per-project"}, perProject.Mappings)
	assert.NotContains(t, perProject.Values, componentType)
	assert.Equal(t, map[string]any{"bugs": 9}, metricsOf(t, perProject))
	assert.Len(t, byType(result.data, componentType), 2)
}

func TestSignalsComponentScopeFailures(t *testing.T) {
	t.Parallel()

	metrics := []any{map[string]any{"name": "bugs", "jql": "${bug}", "aggregation": "count"}}
	typesToSync := map[string]source.MappingExtras{issueAggregateType: {"per-component": {"scope": "component", "metrics": metrics}}}

	t.Run("the components cannot be listed", func(t *testing.T) {
		t.Parallel()

		result := runSync(t,
			signalsRoutes(validationRoutes("(issuetype = Bug)"), map[string][]fakeResponse{getRoute("/project/PROJ/components", nil): {failingResponse}}),
			typesToSync, withProjects(testProjectKey))

		require.ErrorIs(t, result.err, errComponentsUnreadable)
		assert.ErrorContains(t, result.err, "project PROJ: issueAggregate: the components cannot be listed: jira API returned status 500")
		assert.Empty(t, result.data)
		summary := entriesWithMessage(t, result.logs, "sync completed")
		require.Len(t, summary, 1)
		assert.InDelta(t, 0, summary[0]["withheld"], 0)
		assert.InDelta(t, 1, summary[0]["failedParts"], 0)
	})

	t.Run("a component id is not a number", func(t *testing.T) {
		t.Parallel()

		result := runSync(t,
			signalsRoutes(validationRoutes("(issuetype = Bug)"), map[string][]fakeResponse{
				getRoute("/project/PROJ/components", nil): {{body: `[{"id":"10100 OR 1","name":"api"}]`}},
			}),
			typesToSync, withProjects(testProjectKey))

		require.ErrorIs(t, result.err, errInvalidComponentID)
		assert.ErrorContains(t, result.err, "project PROJ: issueAggregate: component 10100 OR 1: the id of the component is not a number")
		withheld := entriesWithMessage(t, result.logs, "a signals item cannot be computed, it is withheld")
		require.Len(t, withheld, 1)
		assert.Equal(t, "10100 OR 1", withheld[0]["component"])
	})
}

func TestSignalsRefuseANonNumericProjectID(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		signalsRoutes(validationRoutes(testOpenBugs), map[string][]fakeResponse{
			getRoute("/project/PROJ", nil): {{body: `{"id":"10000 OR project = 1","key":"PROJ","name":"My Project"}`}},
		}),
		aggregateMapping(map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count"}),
		withProjects(testProjectKey),
	)

	require.ErrorIs(t, result.err, errInvalidProjectID)
	assert.ErrorContains(t, result.err, "project PROJ: issueAggregate: the id of the project is not a number")
	assert.Empty(t, result.data)
}

func TestSignalsShareTheComputationOfIdenticalExtras(t *testing.T) {
	t.Parallel()

	openBugs := projectScoped(testProjectID, testOpenBugs)
	routes := signalsRoutes(validationRoutes(testOpenBugs, "(issuetype = Bug)"),
		countRoute(openBugs, 3), countRoute(projectScoped(testProjectID, "(issuetype = Bug)"), 5))
	count := func(name, jql string) map[string]any {
		return map[string]any{"name": name, "jql": jql, "aggregation": "count"}
	}
	typesToSync := map[string]source.MappingExtras{issueAggregateType: {
		"a-placeholders": {"metrics": []any{count("bugs", "${bug} AND ${open}"), count("all", "${bug}")}},
		"b-resolved":     {"scope": "project", "maxGroups": 100.0, "metrics": []any{count("all", "(issuetype = Bug)"), count("bugs", testOpenBugs)}},
		"c-other":        {"metrics": []any{count("bugs", "${bug} AND ${open}")}},
	}}

	result := runSync(t, routes, typesToSync, withProjects(testProjectKey))
	require.NoError(t, result.err)

	items := byType(result.data, issueAggregateType)
	require.Len(t, items, 2)
	assert.Equal(t, []string{"a-placeholders", "b-resolved"}, items[0].Mappings)
	assert.Equal(t, map[string]any{"bugs": 3, "all": 5}, metricsOf(t, items[0]))
	assert.Equal(t, []string{"c-other"}, items[1].Mappings)
	assert.Equal(t, map[string]any{"bugs": 3}, metricsOf(t, items[1]))
}

func TestSignalsSkipInvalidMappings(t *testing.T) {
	t.Parallel()

	valid := map[string]any{"name": "valid", "jql": "${bug}", "aggregation": "count"}
	metric := func(extra map[string]any) []any {
		definition := map[string]any{"name": "m", "jql": "${bug}", "aggregation": "count"}
		maps.Copy(definition, extra)
		return []any{valid, definition}
	}
	routes := signalsRoutes(validationRoutes("(issuetype = Bug)"),
		countRoute(projectScoped(testProjectID, "(issuetype = Bug)"), 1),
		map[string][]fakeResponse{
			getRoute(searchPath, validationQuery("my secret words")): {{status: http.StatusBadRequest, body: testInvalidQueryBody}},
		},
	)

	testCases := map[string]struct {
		extra    source.Extra
		expected string
	}{
		"unknown key":             {extra: source.Extra{"jql": "x", "metrics": metric(nil)}, expected: "unknown extra key: jql"},
		"no metrics":              {extra: source.Extra{"scope": "project"}, expected: "metrics is required"},
		"empty metrics":           {extra: source.Extra{"metrics": []any{}}, expected: "metrics must be a non-empty list of metric definitions"},
		"metrics not a list":      {extra: source.Extra{"metrics": "count"}, expected: "metrics must be a non-empty list of metric definitions"},
		"metric not an object":    {extra: source.Extra{"metrics": []any{valid, "count"}}, expected: "metric 2 is not an object"},
		"invalid scope":           {extra: source.Extra{"scope": "site", "metrics": metric(nil)}, expected: "scope must be project or component"},
		"invalid bound":           {extra: source.Extra{"maxGroups": 0, "metrics": metric(nil)}, expected: "maxGroups must be a positive integer"},
		"fractional bound":        {extra: source.Extra{"maxGroups": 1.5, "metrics": metric(nil)}, expected: "maxGroups must be a positive integer"},
		"invalid name":            {extra: source.Extra{"metrics": metric(map[string]any{"name": "My Metric"})}, expected: "metric 2: invalid extra value: the name must start with a lowercase letter"},
		"duplicated name":         {extra: source.Extra{"metrics": metric(map[string]any{"name": "valid"})}, expected: "metric valid is declared more than once"},
		"unknown metric key":      {extra: source.Extra{"metrics": metric(map[string]any{"window": 3, "limit": 1})}, expected: "metric m: unknown extra key: limit, window"},
		"no query":                {extra: source.Extra{"metrics": metric(map[string]any{"jql": " "})}, expected: "metric m: invalid extra value: jql must be a non-empty string"},
		"unknown aggregation":     {extra: source.Extra{"metrics": metric(map[string]any{"aggregation": "sum"})}, expected: "metric m: invalid extra value: aggregation must be one of averageResolutionDays, count, countInWindow, countOlderThan, lastUpdated, oldest"},
		"grouped oldest":          {extra: source.Extra{"metrics": metric(map[string]any{"aggregation": "oldest", "groupBy": "priority"})}, expected: "metric m: invalid extra value: oldest takes no groupBy"},
		"unknown grouping":        {extra: source.Extra{"metrics": metric(map[string]any{"groupBy": "assignee"})}, expected: "metric m: invalid extra value: groupBy must be one of component, epic, issuetype, label, parent, priority, status, statusCategory"},
		"days on a count":         {extra: source.Extra{"metrics": metric(map[string]any{"days": 3})}, expected: "metric m: invalid extra value: count takes no days"},
		"days not positive":       {extra: source.Extra{"metrics": metric(map[string]any{"aggregation": "countOlderThan", "days": 0})}, expected: "metric m: invalid extra value: days must be a positive integer"},
		"window without days":     {extra: source.Extra{"metrics": metric(map[string]any{"aggregation": "countInWindow", "field": "created"})}, expected: "metric m: invalid extra value: countInWindow needs days"},
		"window without field":    {extra: source.Extra{"metrics": metric(map[string]any{"aggregation": "countInWindow", "days": 3})}, expected: "metric m: invalid extra value: countInWindow needs field"},
		"window on another field": {extra: source.Extra{"metrics": metric(map[string]any{"aggregation": "countInWindow", "days": 3, "field": "updated"})}, expected: "metric m: invalid extra value: field must be created or resolved"},
		"field on a count":        {extra: source.Extra{"metrics": metric(map[string]any{"field": "created"})}, expected: "metric m: invalid extra value: count takes no field"},
		"older without threshold": {extra: source.Extra{"metrics": metric(map[string]any{"aggregation": "countOlderThan", "groupBy": "label"})}, expected: "metric m: invalid extra value: countOlderThan needs days unless it is grouped by priority"},
		"undefined placeholder":   {extra: source.Extra{"metrics": metric(map[string]any{"jql": "${nope}"})}, expected: "metric m: undefined placeholder: nope"},
		"order by":                {extra: source.Extra{"metrics": metric(map[string]any{"jql": "${bug} ORDER BY created"})}, expected: "metric m: the query must not hold an ORDER BY clause"},
		"invalid query":           {extra: source.Extra{"metrics": metric(map[string]any{"jql": "my secret words"})}, expected: "metric m: the query is invalid: jira API returned status 400 for /search: invalid request (1 error)"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			typesToSync := map[string]source.MappingExtras{issueAggregateType: {
				"a-valid":   {"metrics": []any{valid}},
				"b-invalid": tc.extra,
			}}
			result := runSync(t, routes, typesToSync, withProjects(testProjectKey))

			require.ErrorIs(t, result.err, ErrJiraSource)
			assert.ErrorContains(t, result.err, "mapping b-invalid: ")
			assert.ErrorContains(t, result.err, tc.expected)
			assert.NotContains(t, result.err.Error(), "my secret words")
			assert.NotContains(t, result.err.Error(), "My Metric")
			assert.NotContains(t, result.logs, "my secret words")

			items := byType(result.data, issueAggregateType)
			require.Len(t, items, 1)
			assert.Equal(t, []string{"a-valid"}, items[0].Mappings)

			invalid := entriesWithMessage(t, result.logs, "a mapping is invalid, it is skipped")
			require.Len(t, invalid, 1)
			assert.Equal(t, "b-invalid", invalid[0]["mapping"])
			assert.Equal(t, issueAggregateType, invalid[0]["type"])
		})
	}
}

func TestSignalsWithoutMappingsAreInvalid(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), typesOf(projectType, qualitySignalsType), withProjects(testProjectKey))

	require.ErrorIs(t, result.err, errNoMetrics)
	assert.ErrorContains(t, result.err, "the configuration of the qualitySignals data type: metrics is required")
	assert.Equal(t, map[string]int{projectType: 1}, countByType(result.data))
}

func TestSignalsGroupedByEpicNeedAnEpicLinkField(t *testing.T) {
	t.Parallel()

	withoutEpicLink := strings.Replace(testFieldList, "com.pyxis.greenhopper.jira:gh-epic-link", "com.example:epic", 1)
	routes := signalsRoutes(validationRoutes(testOpenBugs), map[string][]fakeResponse{getRoute("/field", nil): {{body: withoutEpicLink}}})

	result := runSync(t, routes,
		aggregateMapping(map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count", "groupBy": "epic"}),
		withProjects(testProjectKey))

	require.ErrorIs(t, result.err, errInvalidExtraValue)
	assert.ErrorContains(t, result.err, "mapping aggregates: metric m: invalid extra value: groupBy epic needs exactly one epic link field on the site")
	assert.Empty(t, result.data)
}

func TestSignalsStopWhenRateLimited(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		signalsRoutes(validationRoutes(testOpenBugs), map[string][]fakeResponse{
			getRoute(searchPath, url.Values{"jql": {projectScoped(testProjectID, testOpenBugs)}, "maxResults": {"0"}}): {rateLimitedResponse},
		}),
		aggregateMapping(map[string]any{"name": "m", "jql": "${bug} AND ${open}", "aggregation": "count"}),
		withProjects(testProjectKey),
	)

	require.ErrorIs(t, result.err, ErrRateLimited)
	assert.ErrorContains(t, result.err, "project PROJ: issueAggregate: metric m: rate limited by jira")
	assert.Empty(t, entriesWithMessage(t, result.logs, "a signals item cannot be computed, it is withheld"))
	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 0, summary[0]["withheld"], 0)
	assert.Equal(t, true, summary[0]["stopped"])
}

func TestSignalsStopWhenRateLimitedWhileValidating(t *testing.T) {
	t.Parallel()

	result := runSync(t,
		signalsRoutes(map[string][]fakeResponse{getRoute(searchPath, validationQuery(testOpenCriticalBugs)): {rateLimitedResponse}}),
		map[string]source.MappingExtras{
			qualitySignalsType:  {"qualitysignals": {"metrics": builtInQualityMetrics()}},
			securitySignalsType: {"securitysignals": {"metrics": builtInSecurityMetrics()}},
		},
	)

	require.ErrorIs(t, result.err, ErrRateLimited)
	assert.ErrorContains(t, result.err, "validating the queries")
	assert.Empty(t, result.data)
	assert.Equal(t, []string{serverInfoRequest, fieldRequest, searchRequest}, result.fake.paths())
}

func TestProjectSignalsIsTheRecomputeOfAProject(t *testing.T) {
	t.Parallel()

	routes := signalsRoutes(countRoute(projectScoped(testProjectID, testOpenBugs), 2))
	src, _ := newTestSource(t, newFakeJira(routes))
	ctx, _ := contextWithLogger(t)
	require.NoError(t, src.CheckConnection(ctx))

	spec, err := src.resolveSignalsSpec(qualitySignalsType, source.Extra{
		"metrics": []any{map[string]any{"name": "openBugs", "jql": "${bug} AND ${open}", "aggregation": "count"}},
	})
	require.NoError(t, err)
	groups := []signalsGroup{{dataType: qualitySignalsType, spec: spec, mappings: []string{"qualitysignals"}}}

	var outcomes []signalsOutcome
	src.projectSignals(ctx, jiraProject{ID: testProjectID, Key: testProjectKey}, groups, func(outcome signalsOutcome) {
		outcomes = append(outcomes, outcome)
	})

	require.Len(t, outcomes, 1)
	require.NoError(t, outcomes[0].err)
	assert.Equal(t, testFixedTime, outcomes[0].computedAt)
	assert.Equal(t, map[string]any{
		"project":    map[string]any{"id": "10000", "key": "PROJ"},
		"computedAt": testFixedTime.Format(time.RFC3339),
		"metrics":    map[string]any{"openBugs": 2},
	}, outcomes[0].values)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	outcomes = nil
	src.projectSignals(canceled, jiraProject{ID: testProjectID, Key: testProjectKey}, groups, func(outcome signalsOutcome) {
		outcomes = append(outcomes, outcome)
	})
	assert.Empty(t, outcomes, "nothing is computed once the context is done")
}

func TestSignalsStopWhenResultsAreNotConsumed(t *testing.T) {
	t.Parallel()

	bugs := "(issuetype = Bug)"
	routes := signalsRoutes(validationRoutes(bugs),
		countRoute(projectScoped(testProjectID, bugs)+" AND component = 10100", 2),
		countRoute(projectScoped(testProjectID, bugs)+" AND component = 10101", 0),
	)
	fake := newFakeJira(routes)
	counted := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.ServeHTTP(w, r)
		if strings.Contains(r.URL.Query().Get("jql"), "component = 10100") {
			close(counted)
		}
	})
	src, _ := newTestSource(t, handler)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error)
	go func() {
		typesToSync := map[string]source.MappingExtras{issueAggregateType: {"per-component": {
			"scope":   "component",
			"metrics": []any{map[string]any{"name": "bugs", "jql": "${bug}", "aggregation": "count"}},
		}}}
		done <- src.StartSyncProcess(ctx, typesToSync, make(chan source.Data))
	}()

	<-counted
	cancel()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(promptly):
		require.FailNow(t, "the sync did not return after the cancellation")
	}
	assertNoRequestInFlight(t, fake)
}
