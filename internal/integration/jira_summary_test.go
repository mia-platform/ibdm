// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// jiraTitledFamily is the item family of the external mapping that reads the summary.
	jiraTitledFamily = "titledworkitems"
	// jiraSummaryFields are the fields of a listing of work items that asks for the summary.
	jiraSummaryFields = "components,created,duedate,fixVersions,issuetype,labels,parent,priority,project," +
		"resolution,resolutiondate,security,status,summary,updated,versions"
)

// jiraSummaryRoute answers the listing of the work items of jql that asks for the summary with
// body: the listing of the same query without the summary is answered by the fixtures.
func jiraSummaryRoute(jql, body string) route {
	return route{
		Method: http.MethodGet,
		Path:   jiraSearchPath,
		Query:  map[string]string{"jql": jql, "fields": jiraSummaryFields},
		body:   []byte(body),
	}
}

// TestJiraSyncSummary covers an external mapping that reads the summary of the work items: only
// its listings ask Jira for the summary, its items carry it, and the internal mapping of the same
// type does not.
func TestJiraSyncSummary(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, jiraRoutes(t,
		jiraSummaryRoute("project = 10000 AND (issuetype = Story)",
			`{"isLast":true,"issues":[{"id":"10001","key":"PROJ-1","fields":{"summary":"Example story",`+
				`"project":{"id":"10000","key":"PROJ"},"issuetype":{"id":"10001","name":"Story"}}}]}`),
		jiraSummaryRoute("project = 10001 AND (issuetype = Story)",
			`{"isLast":true,"issues":[{"id":"10010","key":"OPS-1","fields":{"summary":"",`+
				`"project":{"id":"10001","key":"OPS"},"issuetype":{"id":"10001","name":"Story"}}}]}`),
	))
	catalog := newFakeCatalog(t)

	mapping := filepath.Join("testdata", "mappings", "jira", "summary")
	run := runIBDM(t, jiraEnv(upstream, catalog), "sync", "jira", "--include-internal-mappings=issues", "--mapping-file", mapping)
	require.Equal(t, 0, run.exitCode, "stderr:\n%s", run.stderr)
	assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)

	items := catalog.received()
	assertNoJiraLeak(t, items, run.stderr)
	assert.NotContains(t, run.stderr, "Example story", "the summary never reaches the logs")

	titled := itemsOf(items, externalAPIVersion, jiraTitledFamily)
	titles := make([]string, 0, len(titled))
	for _, item := range titled {
		metadata, ok := item["metadata"].(map[string]any)
		require.True(t, ok, "item without metadata: %v", item)
		title, ok := metadata["title"].(string)
		require.True(t, ok, "item without a title: %v", item)
		titles = append(titles, title)
	}
	slices.Sort(titles)
	assert.Equal(t, []string{"OPS-1", "PROJ-1: Example story"}, titles, "an empty summary falls back to the key")
	assert.ElementsMatch(t, []any{"Example story", nil}, specValues(t, titled, "summary"))

	issues := itemsOf(items, jiraAPIVersion, jiraIssuesFamily)
	assert.Len(t, issues, 3, "the internal mapping is not affected")
	for _, item := range issues {
		spec, ok := item["data"].(map[string]any)
		require.True(t, ok, "item without a spec: %v", item)
		assert.NotContains(t, spec, "summary", "the internal mapping does not read the summary")
	}

	withSummary := 0
	for _, request := range upstream.received() {
		if request.Path != jiraSearchPath {
			continue
		}
		query, err := url.ParseQuery(request.Query)
		require.NoError(t, err)
		if slices.Contains(strings.Split(query.Get("fields"), ","), "summary") {
			withSummary++
		}
	}
	assert.Equal(t, 2, withSummary, "only the listings of the external mapping ask for the summary, one per project")
}
