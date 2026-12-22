// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	jiraUpstreamDir = "testdata/upstream/jira"
	jiraWebhookPath = "/jira/webhook"
	jiraAPIVersion  = "jira.mia-platform.eu/v1"
	jiraURNPrefix   = urnPrefix + "jira.mia-platform.eu:v1:"
	jiraPartOfType  = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
	jiraSearchPath  = "/rest/api/2/search/jql"
	jiraParsePath   = "/rest/api/2/jql/parse"
	jiraWorklogPath = "/rest/api/2/issue/10001/worklog"
	jiraEmail       = "jira-reader@example.com"
	jiraToken       = "example-token"
	jiraSecret      = "example-secret"

	jiraProjectsFamily        = "projects"
	jiraComponentsFamily      = "components"
	jiraIssuesFamily          = "issues"
	jiraQualitySignalsFamily  = "qualitysignals"
	jiraSecuritySignalsFamily = "securitysignals"
	jiraWorklogTotalsFamily   = "worklogtotals"
	jiraRelationsLabel        = relationshipsAPIVersion + " relationships"

	// jiraLeakMarker starts every value of the fixtures that the built-in mappings do not read and
	// that never reaches the logs: people, descriptions, comments, free text and the messages of a
	// refused query.
	jiraLeakMarker = "LEAK-"
	// jiraComputedAtPlaceholder replaces the computation time of signals and hours items.
	jiraComputedAtPlaceholder = "<computedAt>"
	// jiraRecomputeTimeout bounds the wait for a recompute: the shortest recompute delay is five
	// seconds.
	jiraRecomputeTimeout = 30 * time.Second
)

// jiraSummaries are the summaries of the Stories of the fixtures, which the built-in issues
// mapping reads and which never reach the logs.
var jiraSummaries = []string{"Example story one", "Example story two", "Example operations story"}

// jiraFixtureItem is an item of the upstream fixtures. Its mapping hashes the JSON list of parts,
// with the site key inserted after the first part. A non-empty parent names the project its
// part-of relationship points at.
type jiraFixtureItem struct {
	name    string
	urnKind string
	parts   []string
	parent  string
}

// jiraFixtureItems lists every item the fixtures can produce: their identifiers hash the site
// key, which holds the address of the fake, so the golden files store placeholders.
var jiraFixtureItems = []jiraFixtureItem{
	{name: "project PROJ", urnKind: "Project", parts: []string{"jira-project", "10000"}},
	{name: "project OPS", urnKind: "Project", parts: []string{"jira-project", "10001"}},
	{name: "project OLD", urnKind: "Project", parts: []string{"jira-project", "10002"}},
	{name: "component api", urnKind: "Component", parts: []string{"jira-component", "10100"}, parent: "project PROJ"},
	{name: "component web", urnKind: "Component", parts: []string{"jira-component", "10101"}, parent: "project PROJ"},
	{name: "component infra", urnKind: "Component", parts: []string{"jira-component", "10102"}, parent: "project OPS"},
	{name: "issue PROJ-1", urnKind: "Issue", parts: []string{"jira-issue", "10001"}, parent: "project PROJ"},
	{name: "issue PROJ-2", urnKind: "Issue", parts: []string{"jira-issue", "10002"}, parent: "project PROJ"},
	{name: "issue OPS-1", urnKind: "Issue", parts: []string{"jira-issue", "10010"}, parent: "project OPS"},
	{name: "quality signals PROJ", urnKind: "QualitySignal", parts: []string{"jira-quality-signals", "10000"}, parent: "project PROJ"},
	{name: "quality signals OPS", urnKind: "QualitySignal", parts: []string{"jira-quality-signals", "10001"}, parent: "project OPS"},
	{name: "security signals PROJ", urnKind: "SecuritySignal", parts: []string{"jira-security-signals", "10000"}, parent: "project PROJ"},
	{name: "security signals OPS", urnKind: "SecuritySignal", parts: []string{"jira-security-signals", "10001"}, parent: "project OPS"},
}

// jiraIdentifiers computes the identifier of every fixture item and of its part-of relationship,
// as the Jira mappings render them for siteKey, bound to a stable placeholder. The relationship
// identifier hashes its source and type URNs: every item has one parent.
func jiraIdentifiers(t *testing.T, siteKey string) map[string]string {
	t.Helper()

	identifiers := make(map[string]string, 2*len(jiraFixtureItems))
	for _, item := range jiraFixtureItems {
		parts := append([]string{item.parts[0], siteKey}, item.parts[1:]...)
		encoded, err := json.Marshal(parts)
		require.NoError(t, err)
		id := jenkinsSum(string(encoded))
		identifiers[id] = "<jira-id " + item.name + ">"
		if item.parent != "" {
			urn := jiraURNPrefix + item.urnKind + ":" + id
			identifiers[jenkinsSum(urn+"-"+jiraPartOfType)] = "<jira-part-of " + item.name + ">"
		}
	}
	return identifiers
}

// jiraReplacements checks that every item name and every relationship end is an identifier
// computed by jiraIdentifiers, and returns the old, new pairs that turn them, and the
// computation times of signals items, into placeholders.
func jiraReplacements(t *testing.T, items []map[string]any, upstream *fakeUpstream) []string {
	t.Helper()

	identifiers := jiraIdentifiers(t, hostOf(t, upstream.baseURL()))
	replacements := make([]string, 0, 2*len(identifiers))
	for _, item := range items {
		assert.Contains(t, identifiers, item["name"], "identifier of %v", item)
		data, ok := item["data"].(map[string]any)
		if !ok {
			continue
		}
		if computedAt, ok := data["computedAt"].(string); ok {
			replacements = append(replacements, computedAt, jiraComputedAtPlaceholder)
		}
		if item["itemFamily"] != "relationships" {
			continue
		}
		for _, end := range []string{"sourceRef", "targetRef"} {
			ref, ok := data[end].(string)
			require.True(t, ok, "%s of %v", end, item)
			assert.Contains(t, identifiers, ref[strings.LastIndex(ref, ":")+1:], "%s of %v", end, item)
		}
	}

	for identifier, placeholder := range identifiers {
		replacements = append(replacements, identifier, placeholder)
	}
	return replacements
}

// jiraEnv points the Jira source at upstream, with one request in flight so that the requests
// follow the fixed order of the source, and the Catalog destination at catalog.
func jiraEnv(upstream *fakeUpstream, catalog *fakeCatalog) map[string]string {
	env := catalog.env()
	env["JIRA_URL"] = upstream.baseURL()
	env["JIRA_EMAIL"] = jiraEmail
	env["JIRA_TOKEN"] = jiraToken
	env["JIRA_PROJECT_KEYS"] = "PROJ,OPS"
	env["JIRA_SLA_DAYS"] = `{"Highest": 2, "High": 7}`
	env["JIRA_MAX_CONCURRENCY"] = "1"
	env["JIRA_WEBHOOK_SECRET"] = jiraSecret
	env["JIRA_WEBHOOK_RECOMPUTE_DELAY"] = "5s"
	return env
}

// jiraRoutes returns overrides followed by the fixture routes, so that an override answers first.
func jiraRoutes(t *testing.T, overrides ...route) []route {
	t.Helper()

	return append(overrides, loadRoutes(t, jiraUpstreamDir)...)
}

// jiraRoute builds a route answering path and query with status, headers and a fixture body of the
// jira directory.
func jiraRoute(t *testing.T, path string, query map[string]string, status int, headers map[string]string, bodyFile string) route {
	t.Helper()

	body, err := os.ReadFile(filepath.Join(jiraUpstreamDir, bodyFile))
	require.NoError(t, err)
	return route{Method: http.MethodGet, Path: path, Query: query, Status: status, Headers: headers, body: body}
}

// jiraParseRoute builds a route answering the validation of the queries whose request body holds
// bodyContains with a fixture body of the jira directory.
func jiraParseRoute(t *testing.T, bodyContains, bodyFile string) route {
	t.Helper()

	body, err := os.ReadFile(filepath.Join(jiraUpstreamDir, bodyFile))
	require.NoError(t, err)
	return route{Method: http.MethodPost, Path: jiraParsePath, Query: map[string]string{"validation": "strict"}, BodyContains: bodyContains, body: body}
}

// jiraSearchRoute builds a route answering the search with jql with a body built by the test.
func jiraSearchRoute(jql, body string) route {
	return route{Method: http.MethodGet, Path: jiraSearchPath, Query: map[string]string{"jql": jql}, body: []byte(body)}
}

// jiraLabel is the countItems key of the Jira item family.
func jiraLabel(family string) string {
	return jiraAPIVersion + " " + family
}

// jiraSpec returns the spec of the only item of family whose project key is key: the key of a
// project item, the key of the project reference of the others.
func jiraSpec(t *testing.T, items []map[string]any, family, key string) map[string]any {
	t.Helper()

	var found []map[string]any
	for _, item := range itemsOf(items, jiraAPIVersion, family) {
		spec, ok := item["data"].(map[string]any)
		require.True(t, ok, "item without a spec: %v", item)
		projectKey := spec["key"]
		if project, ok := spec["project"].(map[string]any); ok {
			projectKey = project["key"]
		}
		if projectKey == key {
			found = append(found, spec)
		}
	}
	require.Len(t, found, 1, "one %s item of project %s", family, key)
	return found[0]
}

// jiraMetric returns the metric name of the spec of a signals item.
func jiraMetric(t *testing.T, spec map[string]any, name string) any {
	t.Helper()

	metrics, ok := spec["metrics"].(map[string]any)
	require.True(t, ok, "spec without metrics: %v", spec)
	value, ok := metrics[name]
	require.True(t, ok, "no metric %s in %v", name, metrics)
	return value
}

// assertNoJiraLeak checks that no value the built-in mappings do not read reached the Catalog or
// the logs, and that the token and the webhook secret never appear in the logs.
func assertNoJiraLeak(t *testing.T, items []map[string]any, stderr string) {
	t.Helper()

	payloads, err := json.Marshal(items)
	require.NoError(t, err)
	assert.NotContains(t, string(payloads), jiraLeakMarker, "a value the built-in mappings do not read reached the Catalog")
	assert.NotContains(t, stderr, jiraLeakMarker, "a value read from jira reached the logs")
	for _, summary := range jiraSummaries {
		assert.NotContains(t, stderr, summary, "a summary reached the logs")
	}
	assert.NotContains(t, stderr, jiraToken, "the token reached the logs")
	assert.NotContains(t, stderr, jiraSecret, "the webhook secret reached the logs")
}

// TestJiraSync covers ibdm sync jira, and the dependency claims of the "Internal Mappings and
// Their Dependencies" section of docs/how-to/150_jira-source.md.
func TestJiraSync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		args             []string
		env              map[string]string
		overrides        func(t *testing.T) []route
		expectedExitCode int
		golden           string
		check            func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream)
	}{
		"all internal mappings": {
			args:   []string{"--include-internal-mappings=all"},
			golden: "jira/all",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.True(t, run.hasLog(levelInfo, "hours are disabled, the worklogTotal data type is not read"))
				assert.Equal(t, map[string]int{
					jiraLabel(jiraProjectsFamily):        2,
					jiraLabel(jiraComponentsFamily):      3,
					jiraLabel(jiraIssuesFamily):          3,
					jiraLabel(jiraQualitySignalsFamily):  2,
					jiraLabel(jiraSecuritySignalsFamily): 2,
					jiraRelationsLabel:                   10,
				}, countItems(items), "one part-of relationship per component, work item and signals item; no hours without JIRA_HOURS_ENABLED")
				assertRelationshipsResolve(t, items)
				assert.Zero(t, upstream.calls(http.MethodGet, jiraWorklogPath), "no worklog is read")

				quality := jiraSpec(t, items, jiraQualitySignalsFamily, "PROJ")
				assert.Equal(t, map[string]any{
					"total":  float64(2),
					"groups": map[string]any{"Highest": float64(0), "High": float64(1), "Medium": float64(1), "Low": float64(0), "Lowest": float64(0)},
				}, jiraMetric(t, quality, "openBugs"), "every configured priority is reported, zero included")
				assert.Equal(t, map[string]any{
					"total":  float64(1),
					"groups": map[string]any{"Highest": float64(0), "High": float64(1), "Medium": nil, "Low": nil, "Lowest": nil},
				}, jiraMetric(t, quality, "openBugsOutOfSla"), "the priorities without a service level are null")
				assert.Nil(t, jiraMetric(t, quality, "oldestOpenCriticalBug"), "no open critical bug")

				security := jiraSpec(t, items, jiraSecuritySignalsFamily, "OPS")
				assert.Equal(t, map[string]any{
					"total":  float64(0),
					"groups": map[string]any{"Highest": float64(0), "High": float64(0), "Medium": float64(0), "Low": float64(0), "Lowest": float64(0)},
				}, jiraMetric(t, security, "openSecurityIssues"), "a project without security work items reports zeros")
			},
		},
		"projects alone read no work item": {
			args:   []string{"--include-internal-mappings=projects"},
			golden: "jira/projects-only",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{jiraLabel(jiraProjectsFamily): 2}, countItems(items))
				assert.Zero(t, upstream.calls(http.MethodGet, jiraSearchPath), "no query is run")
				assert.Zero(t, upstream.calls(http.MethodPost, jiraParsePath), "no query is validated")
				proj := jiraSpec(t, items, jiraProjectsFamily, "PROJ")
				assert.Equal(t, "live", proj["status"])
				assert.Equal(t, map[string]any{"id": "10000", "name": "Platform"}, proj["category"])
				assert.Nil(t, jiraSpec(t, items, jiraProjectsFamily, "OPS")["category"], "a project without a category")
			},
		},
		"issues alone relate to projects the run does not write": {
			args:   []string{"--include-internal-mappings=issues"},
			golden: "jira/issues-only",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{
					jiraLabel(jiraIssuesFamily): 3,
					jiraRelationsLabel:          3,
				}, countItems(items), "the relationships point at the projects")
				assert.Zero(t, upstream.calls(http.MethodGet, "/rest/api/2/project/PROJ/component"), "no component is read")
			},
		},
		"every visible project is read with JIRA_PROJECT_KEYS=*": {
			args:   []string{"--include-internal-mappings=all"},
			env:    map[string]string{"JIRA_PROJECT_KEYS": "*"},
			golden: "jira/all-projects",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.True(t, run.hasLog(levelInfo, "the scope is every visible project: every project the account may browse is read"))
				assert.Equal(t, map[string]int{
					jiraLabel(jiraProjectsFamily):        3,
					jiraLabel(jiraComponentsFamily):      3,
					jiraLabel(jiraIssuesFamily):          3,
					jiraLabel(jiraQualitySignalsFamily):  2,
					jiraLabel(jiraSecuritySignalsFamily): 2,
					jiraRelationsLabel:                   10,
				}, countItems(items), "the archived project is written alone")
				assert.Equal(t, "archived", jiraSpec(t, items, jiraProjectsFamily, "OLD")["status"])
				assert.Zero(t, upstream.calls(http.MethodGet, "/rest/api/2/project/OLD/component"), "nothing else is read for an archived project")
				assert.Equal(t, 2, upstream.calls(http.MethodGet, "/rest/api/2/project/search"), "the search follows its pages")
			},
		},
		"a failing part is logged, the others are written, and the sync fails at the end": {
			args: []string{"--include-internal-mappings=all"},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{jiraRoute(t, "/rest/api/2/project/OPS/component", nil, http.StatusInternalServerError, nil, "error-server.json")}
			},
			expectedExitCode: 1,
			golden:           "jira/part-failure",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, 1, countLogs(run.logs, levelError, "a part of the sync failed, it is skipped"))
				assert.Equal(t, map[string]int{
					jiraLabel(jiraProjectsFamily):        2,
					jiraLabel(jiraComponentsFamily):      2,
					jiraLabel(jiraIssuesFamily):          3,
					jiraLabel(jiraQualitySignalsFamily):  2,
					jiraLabel(jiraSecuritySignalsFamily): 2,
					jiraRelationsLabel:                   9,
				}, countItems(items), "only the components of OPS are missing")
				assert.Contains(t, run.stderr, "project OPS: component:")
			},
		},
		"a refused query is never echoed, and nothing the built-in mappings leave out reaches the Catalog or the logs": {
			args: []string{"--include-internal-mappings=all"},
			env:  map[string]string{"JIRA_ISSUES_JQL": `labels = "LEAK-jql"`},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{jiraParseRoute(t, `"labels = \"LEAK-jql\""`, "parse-invalid-query.json")}
			},
			expectedExitCode: 1,
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, 1, countLogs(run.logs, levelError, "a mapping is invalid, it is skipped"))
				assert.Equal(t, map[string]int{
					jiraLabel(jiraProjectsFamily):        2,
					jiraLabel(jiraComponentsFamily):      3,
					jiraLabel(jiraQualitySignalsFamily):  2,
					jiraLabel(jiraSecuritySignalsFamily): 2,
					jiraRelationsLabel:                   7,
				}, countItems(items), "the work items are not read, the other mappings are written")
				assert.Contains(t, run.stderr, "the query is invalid")
			},
		},
		"a Retry-After longer than the maximum wait stops the sync": {
			args: []string{"--include-internal-mappings=issues"},
			env:  map[string]string{"JIRA_RETRY_MAX_ATTEMPTS": "1", "JIRA_RETRY_MAX_WAIT": "60s"},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{jiraRoute(t, jiraSearchPath, map[string]string{"jql": "project = 10000 AND (issuetype = Story)"},
					http.StatusTooManyRequests, map[string]string{"Retry-After": "3600"}, "error-rate-limited.json")}
			},
			expectedExitCode: 1,
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, countLogs(run.logs, levelError, "jira asks to wait longer than the maximum wait, the sync stops"), "stderr:\n%s", run.stderr)
				assert.Equal(t, []string{"OPS-1"}, sortedSpecValues(t, itemsOf(items, jiraAPIVersion, jiraIssuesFamily), "key"),
					"OPS, read first, is written; nothing of PROJ is")
				assert.Equal(t, 1, countSearches(upstream, "project = 10000 AND (issuetype = Story)"), "the request is not retried")
			},
		},
		"the oldest open critical bug carries its age": {
			args: []string{"--include-internal-mappings=qualitysignals"},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{jiraSearchRoute(
					"project = 10000 AND ((issuetype = Bug) AND (statusCategory != Done) AND (priority = Highest)) ORDER BY created ASC",
					`{"issues":[{"id":"10006","key":"PROJ-6","fields":{"created":"2025-11-03T10:00:00.000+0100","summary":"LEAK-critical-summary"}}],"isLast":false,"nextPageToken":"LEAK-page-token"}`,
				)}
			},
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				oldest, ok := jiraMetric(t, jiraSpec(t, items, jiraQualitySignalsFamily, "PROJ"), "oldestOpenCriticalBug").(map[string]any)
				require.True(t, ok, "the oldest open critical bug is an object")
				assert.Equal(t, "PROJ-6", oldest["key"])
				assert.Equal(t, "2025-11-03T09:00:00Z", oldest["created"])
				created := time.Date(2025, time.November, 3, 9, 0, 0, 0, time.UTC)
				age := float64(int(time.Since(created).Hours() / 24))
				assert.InDelta(t, age, oldest["ageDays"], 1, "the age is counted in whole days from the computation time")
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var overrides []route
			if test.overrides != nil {
				overrides = test.overrides(t)
			}
			upstream := newFakeUpstream(t, jiraRoutes(t, overrides...))
			catalog := newFakeCatalog(t)
			env := jiraEnv(upstream, catalog)
			for key, value := range test.env {
				env[key] = value
			}

			run := runIBDM(t, env, append([]string{"sync", "jira"}, test.args...)...)
			require.Equal(t, test.expectedExitCode, run.exitCode, "stderr:\n%s", run.stderr)

			items := catalog.received()
			assertNoJiraLeak(t, items, run.stderr)
			test.check(t, run, items, upstream)
			replacements := jiraReplacements(t, items, upstream)
			if test.golden != "" {
				assertGolden(t, test.golden, catalog, upstream, replacements...)
			}
		})
	}
}

// countSearches counts the searches with jql the fake upstream received.
func countSearches(upstream *fakeUpstream, jql string) int {
	parameter := url.Values{"jql": {jql}}.Encode()
	count := 0
	for _, request := range upstream.received() {
		if request.Path != jiraSearchPath {
			continue
		}
		for field := range strings.SplitSeq(request.Query, "&") {
			if field == parameter {
				count++
			}
		}
	}
	return count
}

// jiraHoursMonths returns the first instant of every open month at now in UTC with a close day of
// closeDay: the current month, and the previous month up to its close day.
func jiraHoursMonths(now time.Time, closeDay int) []time.Time {
	current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if now.Day() > closeDay {
		return []time.Time{current}
	}
	return []time.Time{current.AddDate(0, -1, 0), current}
}

// jiraHoursRoutes returns the searches the hours of month make for the project with projectID,
// answered with the work items of ids, and with those of trainingIDs for the training category.
func jiraHoursRoutes(month time.Time, projectID string, ids, trainingIDs []string) []route {
	const dateLayout = "2006-01-02"
	from := month.AddDate(0, 0, -1).Format(dateLayout)
	to := month.AddDate(0, 1, 0).Format(dateLayout)
	selections := []string{
		`worklogDate >= "` + from + `" AND worklogDate <= "` + to + `"`,
		`timespent > 0 AND updated >= "` + from + `"`,
	}

	routes := make([]route, 0, 2*len(selections))
	for _, selection := range selections {
		query := "project = " + projectID + " AND (" + selection + ")"
		routes = append(routes,
			jiraSearchRoute(query, jiraIDPage(ids)),
			jiraSearchRoute(query+" AND (labels = training)", jiraIDPage(trainingIDs)),
		)
	}
	return routes
}

// jiraIDPage returns a search page holding the work items with ids, with their ids alone.
func jiraIDPage(ids []string) string {
	issues := make([]string, 0, len(ids))
	for _, id := range ids {
		issues = append(issues, `{"id":"`+id+`"}`)
	}
	return fmt.Sprintf(`{"issues":[%s],"isLast":true}`, strings.Join(issues, ","))
}

// jiraWorklogRoute answers the worklogs of the work item with id on one page of Jira's default
// size, with the author and the comment the source drops. The route ignores the started range
// the source asks for.
func jiraWorklogRoute(id string, worklogs map[time.Time]int) route {
	entries := make([]string, 0, len(worklogs))
	for started, seconds := range worklogs {
		entries = append(entries, fmt.Sprintf(
			`{"author":{"accountId":"LEAK-worklog-author"},"comment":"LEAK-worklog-comment","started":%q,"timeSpentSeconds":%d,"id":"%d"}`,
			started.Format("2006-01-02T15:04:05.000-0700"), seconds, 20000+len(entries)))
	}
	body := fmt.Sprintf(`{"startAt":0,"maxResults":5000,"total":%d,"worklogs":[%s]}`, len(entries), strings.Join(entries, ","))
	return route{Method: http.MethodGet, Path: "/rest/api/2/issue/" + id + "/worklog", body: []byte(body)}
}

// TestJiraSyncHours covers the hours of ibdm sync jira. The open months depend on the current
// date, so the searches are built by the test and the items are checked without a golden file.
func TestJiraSyncHours(t *testing.T) {
	t.Parallel()

	const closeDay = 5
	now := time.Now().UTC()
	months := jiraHoursMonths(now, closeDay)
	current := months[len(months)-1]

	// Per month, four searches for each project: two selections, with and without the category.
	overrides := make([]route, 0, 3+8*len(months))
	overrides = append(overrides,
		jiraParseRoute(t, `{"queries":["labels = training"]}`, "parse-training.json"),
		jiraWorklogRoute("10001", map[time.Time]int{now: 3600, time.Date(2025, time.January, 10, 9, 0, 0, 0, time.UTC): 7200}),
		jiraWorklogRoute("10002", map[time.Time]int{now: 1800}),
	)
	for _, month := range months {
		overrides = append(overrides, jiraHoursRoutes(month, "10000", []string{"10001", "10002"}, []string{"10001"})...)
		overrides = append(overrides, jiraHoursRoutes(month, "10001", nil, nil)...)
	}

	upstream := newFakeUpstream(t, jiraRoutes(t, overrides...))
	catalog := newFakeCatalog(t)
	env := jiraEnv(upstream, catalog)
	env["JIRA_HOURS_ENABLED"] = "true"
	env["JIRA_HOURS_TIME_ZONE"] = "UTC"
	env["JIRA_HOURS_CLOSE_DAY"] = strconv.Itoa(closeDay)
	env["JIRA_HOURS_CATEGORIES"] = `{"training": "labels = training"}`

	run := runIBDM(t, env, "sync", "jira", "--include-internal-mappings=projects,worklogtotals")
	require.Equal(t, 0, run.exitCode, "stderr:\n%s", run.stderr)
	assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)

	items := catalog.received()
	assertNoJiraLeak(t, items, run.stderr)
	assert.Equal(t, map[string]int{
		jiraLabel(jiraProjectsFamily):      2,
		jiraLabel(jiraWorklogTotalsFamily): 2 * len(months),
		jiraRelationsLabel:                 2 * len(months),
	}, countItems(items), "one hours item per project and open month")
	assertRelationshipsResolve(t, items)
	assert.Equal(t, 1, upstream.calls(http.MethodGet, jiraWorklogPath), "the worklogs of a work item are read once for every month and category")

	for _, item := range itemsOf(items, jiraAPIVersion, jiraWorklogTotalsFamily) {
		spec, ok := item["data"].(map[string]any)
		require.True(t, ok)
		month, err := time.Parse("2006-01", spec["month"].(string))
		require.NoError(t, err)
		assert.Equal(t, "UTC", spec["timeZone"])
		assert.Equal(t, month.AddDate(0, 1, closeDay-1).Format("2006-01-02"), spec["freezeDate"], "the close day of the next month")

		expectedSeconds, expectedTraining := 0, 0
		if spec["project"].(map[string]any)["key"] == "PROJ" && month.Equal(current) {
			expectedSeconds, expectedTraining = 5400, 3600
		}
		assert.InDelta(t, float64(expectedSeconds), spec["totalSeconds"], 0, "%s %s: only the worklogs started in the month count", spec["project"], spec["month"])
		assert.InDelta(t, float64(expectedSeconds)/3600, spec["totalHours"], 0)
		assert.Equal(t, map[string]any{"training": map[string]any{
			"seconds": float64(expectedTraining),
			"hours":   float64(expectedTraining) / 3600,
		}}, spec["categories"])
	}
}

// TestJiraWebhook covers ibdm run jira end to end, and the webhook claims of the dependency
// section of docs/how-to/150_jira-source.md.
func TestJiraWebhook(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		args          []string
		overrides     func(t *testing.T) []route
		payload       string
		secret        string
		unsigned      bool
		expectedCode  int
		expectedItems int
		// settle waits for late items after the expected ones, for the cases that must write
		// nothing else.
		settle  bool
		timeout time.Duration
		golden  string
		check   func(t *testing.T, items []map[string]any, proc *process)
	}{
		"a signed work item update writes the work item": {
			args:          []string{"--include-internal-mappings=projects,issues"},
			payload:       "issue-updated.json",
			expectedCode:  http.StatusOK,
			expectedItems: 2,
			golden:        "jira/webhook-issue-updated",
			check: func(t *testing.T, items []map[string]any, _ *process) {
				t.Helper()
				assert.Equal(t, map[string]int{
					jiraLabel(jiraIssuesFamily): 1,
					jiraRelationsLabel:          1,
				}, countItems(items), "the work item is read again and still matches the work item query")
				assert.Equal(t, []string{"PROJ-1"}, sortedSpecValues(t, itemsOf(items, jiraAPIVersion, jiraIssuesFamily), "key"))
			},
		},
		"a work item update recomputes the signals of its project after the delay": {
			args:          []string{"--include-internal-mappings=issues,qualitysignals"},
			payload:       "issue-updated.json",
			expectedCode:  http.StatusOK,
			expectedItems: 4,
			timeout:       jiraRecomputeTimeout,
			golden:        "jira/webhook-issue-updated-recompute",
			check: func(t *testing.T, items []map[string]any, proc *process) {
				t.Helper()
				assert.Equal(t, map[string]int{
					jiraLabel(jiraIssuesFamily):         1,
					jiraLabel(jiraQualitySignalsFamily): 1,
					jiraRelationsLabel:                  2,
				}, countItems(items), "only the project of the work item is recomputed")
				jiraSpec(t, items, jiraQualitySignalsFamily, "PROJ")
				assert.Equal(t, 1, countLogs(proc.logs(), levelInfo, "webhook events do not keep these mappings current, schedule a sync to refresh them"),
					"the start-up line names the quality signals, whose metrics change with time")
			},
		},
		"a deleted work item is deleted": {
			args:          []string{"--include-internal-mappings=issues"},
			payload:       "issue-deleted.json",
			expectedCode:  http.StatusOK,
			expectedItems: 2,
			golden:        "jira/webhook-issue-deleted",
			check: func(t *testing.T, items []map[string]any, _ *process) {
				t.Helper()
				assert.Equal(t, map[string]int{
					jiraLabel(jiraIssuesFamily): 1,
					jiraRelationsLabel:          1,
				}, countItems(items), "the work item and its part-of relationship")
				for _, item := range items {
					assert.Equal(t, "delete", item["operation"])
				}
			},
		},
		"a deleted project deletes its project and signals items": {
			args:          []string{"--include-internal-mappings=projects,components,qualitysignals,securitysignals"},
			payload:       "project-deleted.json",
			expectedCode:  http.StatusOK,
			expectedItems: 5,
			golden:        "jira/webhook-project-deleted",
			check: func(t *testing.T, items []map[string]any, proc *process) {
				t.Helper()
				assert.Equal(t, map[string]int{
					jiraLabel(jiraProjectsFamily):        1,
					jiraLabel(jiraQualitySignalsFamily):  1,
					jiraLabel(jiraSecuritySignalsFamily): 1,
					jiraRelationsLabel:                   2,
				}, countItems(items), "the signals items with their part-of relationships; the components stay")
				for _, item := range items {
					assert.Equal(t, "delete", item["operation"])
				}
				assert.Equal(t, 2, countLogs(proc.logs(), levelInfo, "webhook events do not keep these mappings current, schedule a sync to refresh them"),
					"the start-up lines name the components and the quality signals")
			},
		},
		"an archived project is written with its status, and nothing is deleted": {
			args: []string{"--include-internal-mappings=projects,components,issues,qualitysignals,securitysignals"},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{jiraRoute(t, "/rest/api/2/project/search", map[string]string{"keys": "OPS"}, http.StatusOK, nil, "projects-ops-archived.json")}
			},
			payload:       "project-archived.json",
			expectedCode:  http.StatusOK,
			expectedItems: 1,
			settle:        true,
			golden:        "jira/webhook-project-archived",
			check: func(t *testing.T, items []map[string]any, _ *process) {
				t.Helper()
				assert.Equal(t, map[string]int{jiraLabel(jiraProjectsFamily): 1}, countItems(items), "the project alone, read again")
				assert.Equal(t, "upsert", items[0]["operation"])
				assert.Equal(t, "archived", jiraSpec(t, items, jiraProjectsFamily, "OPS")["status"])
			},
		},
		"a project moved to the recycle bin is written as deleted, and nothing is deleted": {
			args: []string{"--include-internal-mappings=projects,components,issues,qualitysignals,securitysignals"},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{jiraRoute(t, "/rest/api/2/project/search", map[string]string{"keys": "OPS"}, http.StatusOK, nil, "projects-ops-deleted.json")}
			},
			payload:       "project-soft-deleted.json",
			expectedCode:  http.StatusOK,
			expectedItems: 1,
			settle:        true,
			golden:        "jira/webhook-project-soft-deleted",
			check: func(t *testing.T, items []map[string]any, _ *process) {
				t.Helper()
				assert.Equal(t, map[string]int{jiraLabel(jiraProjectsFamily): 1}, countItems(items), "the project alone, read again")
				assert.Equal(t, "upsert", items[0]["operation"])
				assert.Equal(t, "deleted", jiraSpec(t, items, jiraProjectsFamily, "OPS")["status"])
			},
		},
		"an event of a project outside the configured ones is ignored": {
			args:         []string{"--include-internal-mappings=all"},
			payload:      "issue-updated-other-project.json",
			expectedCode: http.StatusOK,
		},
		"a badly signed delivery is refused": {
			args:         []string{"--include-internal-mappings=all"},
			payload:      "issue-updated.json",
			secret:       "not-the-webhook-secret",
			expectedCode: http.StatusInternalServerError,
		},
		"an unsigned delivery is refused": {
			args:         []string{"--include-internal-mappings=all"},
			payload:      "issue-updated.json",
			unsigned:     true,
			expectedCode: http.StatusInternalServerError,
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var overrides []route
			if test.overrides != nil {
				overrides = test.overrides(t)
			}
			upstream := newFakeUpstream(t, jiraRoutes(t, overrides...))
			catalog := newFakeCatalog(t)
			proc := startIBDM(t, jiraEnv(upstream, catalog), append([]string{"run", "jira"}, test.args...)...)
			startRequests := len(upstream.received())

			secret := test.secret
			if secret == "" {
				secret = jiraSecret
			}
			body := webhookPayload(t, "jira", test.payload)
			header := http.Header{}
			if !test.unsigned {
				header.Set("X-Hub-Signature", githubSignature(body, secret))
			}

			require.Equal(t, test.expectedCode, postWebhook(t, proc, jiraWebhookPath, header, body))
			if test.expectedItems == 0 {
				assertNothingArrives(t, catalog)
				assert.Len(t, upstream.received(), startRequests, "nothing is read after the start")
				assertNoJiraLeak(t, nil, proc.stderr.String())
				return
			}

			timeout := test.timeout
			if timeout == 0 {
				timeout = webhookTimeout
			}
			items := catalog.waitFor(t, test.expectedItems, timeout)
			if test.settle {
				time.Sleep(webhookGracePeriod)
				items = catalog.received()
			}
			require.Len(t, items, test.expectedItems)
			assertNoJiraLeak(t, items, proc.stderr.String())
			test.check(t, items, proc)
			assertGolden(t, test.golden, catalog, upstream, jiraReplacements(t, items, upstream)...)
		})
	}
}
