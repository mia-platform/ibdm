// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// testSelectedFields are the fields a listing or a read of work items asks for when the summary,
// the assignee and Story Points are selected: the summary is one of the fixed fields, asked for
// once.
var testSelectedFields = slices.Sorted(slices.Values(append(slices.Clone(testIssueFields), "assignee", "customfield_10010")))

// testSelectedValues are the values of the summary, the assignee and Story Points of issueJSON,
// by id, as Jira returns them.
var testSelectedValues = map[string]any{
	"summary":           "my summary",
	"assignee":          map[string]any{"name": "my-user"},
	"customfield_10010": float64(3),
}

// testSelectedValuesByName are testSelectedValues by name.
var testSelectedValuesByName = map[string]any{
	"Summary":      "my summary",
	"Assignee":     map[string]any{"name": "my-user"},
	"Story Points": float64(3),
}

// selectionRoutes returns the sync routes with the listings of the default query asking for
// testSelectedFields, beside those asking for the fixed fields only.
func selectionRoutes() map[string][]fakeResponse {
	return withRoutes(syncRoutes(), map[string][]fakeResponse{
		listingRoute(testProjectID, defaultIssuesJQL, 0, testSelectedFields):      {{body: issuePage(pageToken(1), testProjectID, testProjectKey, 10001, 10002)}},
		listingRoute(testProjectID, defaultIssuesJQL, 1, testSelectedFields):      {{body: issuePage("", testProjectID, testProjectKey, 10003)}},
		listingRoute(testOtherProjectID, defaultIssuesJQL, 0, testSelectedFields): {{body: issuePage("", testOtherProjectID, testOtherKey, 10010)}},
	})
}

// searchedFields returns the fields every recorded search of work items asked for.
func searchedFields(fake *fakeJira) []string {
	var fields []string
	for _, request := range fake.recorded() {
		if request.path == testAPIRoot+searchPath {
			fields = append(fields, request.query.Get(queryFields))
		}
	}
	return fields
}

func TestSyncSelectedFields(t *testing.T) {
	t.Parallel()

	t.Run("only the mapping that asks for fields gets them, as jira returns them", func(t *testing.T) {
		t.Parallel()

		result := runSync(t, selectionRoutes(), map[string]source.MappingExtras{issueType: {
			"described": {"fields": []any{"Summary", "assignee", "Story Points"}},
			"plain":     {},
		}})
		require.NoError(t, result.err)

		issues := byType(result.data, issueType)
		require.Len(t, issues, 8)
		for _, d := range issues {
			require.Len(t, d.Mappings, 1)
			issue, ok := d.Values[issueType].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "my summary", issue["summary"], "the summary is a fixed field, read for every mapping")
			switch d.Mappings[0] {
			case "described":
				assert.Equal(t, testSelectedValues, d.Values["fields"])
				assert.Equal(t, testSelectedValuesByName, d.Values["fieldsByName"])
			default:
				assert.Equal(t, map[string]any{}, d.Values["fields"], "a mapping that asked for no field gets none")
				assert.Equal(t, map[string]any{}, d.Values["fieldsByName"])
			}
		}

		searches := searchedFields(result.fake)
		assert.ElementsMatch(t, []string{
			strings.Join(testSelectedFields, ","), strings.Join(testSelectedFields, ","), strings.Join(testSelectedFields, ","),
			strings.Join(testIssueFields, ","), strings.Join(testIssueFields, ","), strings.Join(testIssueFields, ","),
		}, searches, "each listing asks for the fixed fields and those of its mappings only")
		for _, text := range []string{"my summary", "my-user"} {
			assert.NotContains(t, result.logs, text)
		}
	})

	t.Run("from the configuration", func(t *testing.T) {
		t.Parallel()

		result := runSync(t, selectionRoutes(), typesOf(issueType), func(s *sourceSettings) {
			s.issues.fields = []string{"summary", "Assignee", "customfield_10010"}
		})
		require.NoError(t, result.err)
		for _, d := range byType(result.data, issueType) {
			assert.Equal(t, testSelectedValues, d.Values["fields"])
			assert.Equal(t, testSelectedValuesByName, d.Values["fieldsByName"])
		}
		assert.NotContains(t, result.logs, "my summary")
	})

	t.Run("nothing asked for", func(t *testing.T) {
		t.Parallel()

		result := runSync(t, syncRoutes(), typesOf(issueType))
		require.NoError(t, result.err)
		for _, fields := range searchedFields(result.fake) {
			assert.Equal(t, strings.Join(testIssueFields, ","), fields, "only the fixed fields are asked for")
		}
		for _, d := range byType(result.data, issueType) {
			assert.Equal(t, map[string]any{}, d.Values["fields"])
		}
	})
}

func TestWebhookSelectedFieldsPerGroup(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{issueType: {
		"described": {"fields": []any{"summary", "Assignee"}},
		"plain":     {"fields": []any{"Story Points"}},
	}}
	routes := webhookRoutes(issueReadRoute(testIssueID, testSelectedFields, issueJSON(testIssueID, testProjectID, testProjectKey)))
	h := newWebhookHarness(t, routes, types)
	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))

	data := h.emitted()
	require.Len(t, data, 2)
	for _, d := range data {
		assert.Equal(t, "my summary", valueAt(t, d, "issue.summary"), "the summary is a fixed field, kept for every mapping")
		switch {
		case slices.Equal(d.Mappings, []string{"described"}):
			assert.Equal(t, map[string]any{"summary": "my summary", "assignee": map[string]any{"name": "my-user"}}, valueAt(t, d, "fields"))
			assert.Equal(t, map[string]any{"Summary": "my summary", "Assignee": map[string]any{"name": "my-user"}}, valueAt(t, d, "fieldsByName"))
		case slices.Equal(d.Mappings, []string{"plain"}):
			assert.Equal(t, map[string]any{"customfield_10010": float64(3)}, valueAt(t, d, "fields"), "a mapping gets only the fields it asked for")
			assert.Equal(t, map[string]any{"Story Points": float64(3)}, valueAt(t, d, "fieldsByName"))
		default:
			t.Fatalf("unexpected mappings %v", d.Mappings)
		}
	}
	assert.Equal(t, 1, countPaths(h.requests(), issuePath+"10001?"), "the work item is read once for both mappings")
	assert.NotContains(t, h.logs.String(), "my summary")
	assert.NotContains(t, h.logs.String(), "my-user")
}

func TestWebhookIssueWithoutSelectedFields(t *testing.T) {
	t.Parallel()

	h := newWebhookHarness(t, webhookRoutes(), map[string]source.MappingExtras{issueType: {"plain": {}}})
	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))

	data := h.emitted()
	require.Len(t, data, 1, "the read asks for the fixed fields only")
	assert.Equal(t, map[string]any{}, valueAt(t, data[0], "fields"))
	assert.Equal(t, "my summary", valueAt(t, data[0], "issue.summary"), "the summary is one of the fixed fields")
}

func TestSyncSelectedFieldsAddToTheConfiguration(t *testing.T) {
	t.Parallel()

	_, builtIn := builtInMappings(t)
	builtInFields := slices.Sorted(slices.Values(append(slices.Clone(testIssueFields), "customfield_10010")))
	externalFields := slices.Sorted(slices.Values(append(slices.Clone(testIssueFields), "assignee", "customfield_10010")))
	routes := syncRoutes()
	for _, fields := range [][]string{builtInFields, externalFields} {
		routes[listingRoute(testProjectID, defaultIssuesJQL, 0, fields)] = []fakeResponse{{body: issuePage("", testProjectID, testProjectKey, 10001)}}
		routes[listingRoute(testOtherProjectID, defaultIssuesJQL, 0, fields)] = []fakeResponse{{body: issuePage("", testOtherProjectID, testOtherKey, 10010)}}
	}

	types := map[string]source.MappingExtras{issueType: {"external": {"fields": []any{"Assignee", "Story Points"}}}}
	for name, extra := range builtIn[issueType] {
		types[issueType][name] = extra
	}
	result := runSync(t, routes, types, func(s *sourceSettings) {
		s.issues.fields = []string{"Story Points"}
	})
	require.NoError(t, result.err)

	issues := byType(result.data, issueType)
	require.Len(t, issues, 4)
	for _, d := range issues {
		require.Len(t, d.Mappings, 1)
		if d.Mappings[0] == "external" {
			assert.Equal(t, map[string]any{"assignee": map[string]any{"name": "my-user"}, "customfield_10010": float64(3)}, d.Values["fields"],
				"an external mapping reads its fields and those of the configuration, each once")
			continue
		}
		assert.Equal(t, map[string]any{"customfield_10010": float64(3)}, d.Values["fields"],
			"the built-in mapping reads the fields of the configuration only")
		assert.Equal(t, "my summary", valueAt(t, d, "issue.summary"), "the summary is a fixed field")
	}
	assert.ElementsMatch(t, []string{
		strings.Join(builtInFields, ","), strings.Join(builtInFields, ","),
		strings.Join(externalFields, ","), strings.Join(externalFields, ","),
	}, searchedFields(result.fake))
}

func TestSyncInvalidConfiguredFieldInvalidatesEveryIssueMapping(t *testing.T) {
	t.Parallel()

	result := runSync(t, syncRoutes(), map[string]source.MappingExtras{issueType: {
		"declaring": {"fields": []any{"summary"}},
		"plain":     {},
	}}, func(s *sourceSettings) {
		s.issues.fields = []string{"customfield_99999"}
	})

	require.ErrorIs(t, result.err, ErrJiraSource)
	for _, mapping := range []string{"declaring", "plain"} {
		assert.ErrorContains(t, result.err, "mapping "+mapping+`: invalid field: field "customfield_99999" is unknown to the site`)
	}
	assert.Empty(t, byType(result.data, issueType))
}
