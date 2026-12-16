// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// jiraDescribedFamily is the item family of the external mapping that reads the description, the
// assignee and the reviewer of the work items.
const jiraDescribedFamily = "describedworkitems"

// TestJiraSyncSelectedFields covers an external mapping that reads fields the built-in issues
// mapping does not: its items carry them as Jira returns them, only its listings ask Jira for
// them, the built-in items do not carry them, and no value reaches the logs.
func TestJiraSyncSelectedFields(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, jiraRoutes(t))
	catalog := newFakeCatalog(t)

	mapping := filepath.Join("testdata", "mappings", "jira", "fields")
	run := runIBDM(t, jiraEnv(upstream, catalog), "sync", "jira", "--include-internal-mappings=issues", "--mapping-file", mapping)
	require.Equal(t, 0, run.exitCode, "stderr:\n%s", run.stderr)
	assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)

	items := catalog.received()
	assert.NotContains(t, run.stderr, jiraLeakMarker, "no value read from jira reaches the logs")
	for _, summary := range jiraSummaries {
		assert.NotContains(t, run.stderr, summary, "no summary reaches the logs")
	}

	described := itemsOf(items, externalAPIVersion, jiraDescribedFamily)
	require.Len(t, described, 3)
	assert.ElementsMatch(t, []any{"LEAK-description-proj1", "LEAK-description-proj2", "LEAK-description-ops1"},
		specValues(t, described, "description"), "the description is passed on as jira returns it")
	assert.Contains(t, specValues(t, described, "assignee"), map[string]any{
		"accountId":    "LEAK-assignee-proj1",
		"displayName":  "LEAK-assignee-name-proj1",
		"emailAddress": "LEAK-assignee-proj1@example.com",
	}, "a person is passed on whole, as jira returns it")
	assert.Contains(t, specValues(t, described, "reviewer"), map[string]any{
		"accountId":   "LEAK-reviewer-proj1",
		"displayName": "LEAK-reviewer-name-proj1",
	}, "a user picker custom field is passed on as jira returns it")

	issues := itemsOf(items, jiraAPIVersion, jiraIssuesFamily)
	require.Len(t, issues, 3)
	encoded, err := json.Marshal(issues)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), jiraLeakMarker, "the built-in mapping does not get the fields of the external one")
	assert.ElementsMatch(t, []any{"Example story one", "Example story two", "Example operations story"}, specValues(t, issues, "summary"))

	asked := 0
	for _, request := range upstream.received() {
		if request.Path != jiraSearchPath {
			continue
		}
		query, err := url.ParseQuery(request.Query)
		require.NoError(t, err)
		fields := strings.Split(query.Get("fields"), ",")
		assert.NotContains(t, fields, "*all", "jira is never asked for every field")
		assert.Contains(t, fields, "summary", "the summary is one of the fixed fields every listing asks for")
		if slices.Contains(fields, "description") {
			assert.Subset(t, fields, []string{"assignee", "customfield_10013"})
			asked++
		}
	}
	assert.Equal(t, 2, asked, "only the listings of the external mapping ask for its fields, one per project")
}
