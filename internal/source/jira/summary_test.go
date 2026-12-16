// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// testSummaryFields are the fields a listing or a read of work items asks for when only the
// summary is selected.
var testSummaryFields = slices.Sorted(slices.Values(append(slices.Clone(testIssueFields), fieldSummary)))

// summaryRoutes returns the sync routes with the listings of the default query asking for the
// summary too, beside those asking for the fixed fields only.
func summaryRoutes() map[string][]fakeResponse {
	return withRoutes(syncRoutes(), map[string][]fakeResponse{
		listingRoute(testProjectID, defaultIssuesJQL, 0, testSummaryFields):      {{body: issuePage(pageToken(1), testProjectID, testProjectKey, 10001, 10002)}},
		listingRoute(testProjectID, defaultIssuesJQL, 1, testSummaryFields):      {{body: issuePage("", testProjectID, testProjectKey, 10003)}},
		listingRoute(testOtherProjectID, defaultIssuesJQL, 0, testSummaryFields): {{body: issuePage("", testOtherProjectID, testOtherKey, 10010)}},
	})
}

func TestSelectFieldsSummary(t *testing.T) {
	t.Parallel()

	summary := selectedField{id: fieldSummary, kind: kindSummary}
	testCases := map[string]struct {
		definitions string
		requested   []string
		expected    []selectedField
	}{
		"by id": {
			definitions: testFieldList,
			requested:   []string{"summary"},
			expected:    []selectedField{summary},
		},
		"by name": {
			definitions: testFieldList,
			requested:   []string{"Summary"},
			expected:    []selectedField{summary},
		},
		"by id and by name, with other fields": {
			definitions: testFieldList,
			requested:   []string{"Summary", "Story Points", "summary"},
			expected:    []selectedField{{id: "customfield_10010", name: "Story Points", kind: kindNumber}, summary},
		},
		"by id on a site whose field list does not describe it": {
			definitions: `[]`,
			requested:   []string{"summary"},
			expected:    []selectedField{summary},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var definitions []fieldDefinition
			require.NoError(t, json.Unmarshal([]byte(tc.definitions), &definitions))
			ctx, logs := contextWithLogger(t)

			selection, err := newFieldCatalogue(definitions).selectFields(ctx, tc.requested)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, selection.fields)
			assert.NotContains(t, logs.String(), "left out of fieldsByName")
		})
	}
}

func TestSelectFieldsOtherFreeTextStaysDenied(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		requested string
		expected  string
	}{
		"description by id":        {requested: "description", expected: `field "description" can hold personal data`},
		"description by name":      {requested: "Description", expected: `field "Description" can hold personal data`},
		"single-line text by id":   {requested: "customfield_10014", expected: `field "customfield_10014" has a type the source does not read`},
		"single-line text by name": {requested: "Notes", expected: `field "Notes" has a type the source does not read`},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := newTestCatalogue(t).selectFields(t.Context(), []string{fieldSummary, tc.requested})
			require.ErrorIs(t, err, errFieldNotAllowed)
			assert.ErrorContains(t, err, tc.expected)
			assert.NotContains(t, err.Error(), `"summary"`, "the summary itself is accepted")
		})
	}
}

func TestRequestFieldsSummary(t *testing.T) {
	t.Parallel()

	catalogue := newTestCatalogue(t)
	assert.NotContains(t, catalogue.requestFields(fieldSelection{}), fieldSummary, "the summary is not read unless asked for")

	withoutSummary, err := catalogue.selectFields(t.Context(), []string{"Story Points"})
	require.NoError(t, err)
	assert.NotContains(t, catalogue.requestFields(withoutSummary), fieldSummary)

	withSummary, err := catalogue.selectFields(t.Context(), []string{"Summary"})
	require.NoError(t, err)
	assert.Equal(t, testSummaryFields, catalogue.requestFields(withSummary))
}

func TestDecodeIssueSummary(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		summary  string
		expected any
		warns    bool
	}{
		"a summary":                {summary: `"my summary"`, expected: "my summary"},
		"an empty summary":         {summary: `""`},
		"a blank summary":          {summary: `"   "`},
		"a null summary":           {summary: `null`},
		"no summary":               {},
		"a summary not a string":   {summary: `{"text":"my secret words"}`, warns: true},
		"a summary that is a list": {summary: `["my secret words"]`, warns: true},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, logs := contextWithLogger(t)
			catalogue := newTestCatalogue(t)
			selection, err := catalogue.selectFields(ctx, []string{"summary", "Story Points"})
			require.NoError(t, err)

			fields := `"customfield_10010":5`
			if tc.summary != "" {
				fields += `,"summary":` + tc.summary
			}
			record, err := catalogue.decodeIssue(ctx, []byte(`{"id":"10001","key":"PROJ-2","fields":{`+fields+`}}`), selection)
			require.NoError(t, err)

			encoded, err := json.Marshal(record)
			require.NoError(t, err)
			var decoded map[string]map[string]any
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			assert.Contains(t, decoded["issue"], fieldSummary, "the key is always present")
			assert.Equal(t, tc.expected, decoded["issue"][fieldSummary])
			assert.Equal(t, map[string]any{"customfield_10010": float64(5)}, decoded["fields"], "the summary is not among the selected fields")
			assert.Equal(t, map[string]any{"Story Points": float64(5)}, decoded["fieldsByName"])

			output := logs.String()
			if tc.warns {
				assert.Contains(t, output, "a field of a work item cannot be decoded, it is left empty")
			}
			assert.NotContains(t, output, "fields of a work item are not allowed and were dropped")
			assert.NotContains(t, output, "my secret words")
			assert.NotContains(t, output, "my summary")
		})
	}

	t.Run("not asked for", func(t *testing.T) {
		t.Parallel()

		ctx, logs := contextWithLogger(t)
		record, err := newTestCatalogue(t).decodeIssue(ctx, []byte(`{"id":"10001","key":"PROJ-2","fields":{"summary":"my summary"}}`), fieldSelection{})
		require.NoError(t, err)
		assert.Nil(t, record.Issue.Summary)
		assert.Contains(t, logs.String(), "fields of a work item are not allowed and were dropped")
		assert.NotContains(t, logs.String(), "my summary")
	})
}

func TestRestrictedToSummary(t *testing.T) {
	t.Parallel()

	catalogue := newTestCatalogue(t)
	union, err := catalogue.selectFields(t.Context(), []string{"summary", "Story Points"})
	require.NoError(t, err)
	onlySummary, err := catalogue.selectFields(t.Context(), []string{"summary"})
	require.NoError(t, err)
	onlyPoints, err := catalogue.selectFields(t.Context(), []string{"Story Points"})
	require.NoError(t, err)

	record, err := catalogue.decodeIssue(t.Context(), []byte(issueJSON(testIssueID, testProjectID, testProjectKey)), union)
	require.NoError(t, err)
	require.NotNil(t, record.Issue.Summary)

	withSummary := record.restrictedTo(onlySummary)
	require.NotNil(t, withSummary.Issue.Summary)
	assert.Equal(t, "my summary", *withSummary.Issue.Summary)
	assert.Empty(t, withSummary.Fields)

	withoutSummary := record.restrictedTo(onlyPoints)
	assert.Nil(t, withoutSummary.Issue.Summary)
	assert.Equal(t, map[string]any{"customfield_10010": float64(3)}, withoutSummary.Fields)
	assert.NotNil(t, record.Issue.Summary, "the shared record is left untouched")
}

func TestResolveIssueQuerySummary(t *testing.T) {
	t.Parallel()

	summary := []selectedField{{id: fieldSummary, kind: kindSummary}}
	testCases := map[string]struct {
		configured []string
		extra      source.Extra
	}{
		"by id in the mapping":         {extra: source.Extra{"fields": []any{"summary"}}},
		"by name in the mapping":       {extra: source.Extra{"fields": []any{"Summary"}}},
		"by id in the configuration":   {configured: []string{"summary"}, extra: source.Extra{}},
		"by name in the configuration": {configured: []string{"Summary"}, extra: source.Extra{}},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, _ := newTestSource(t, http.NotFoundHandler(), func(s *settings) {
				s.issues = issueSettings{jql: defaultIssuesJQL, fields: tc.configured}
			})
			src.fields = newTestCatalogue(t)

			query, err := src.resolveIssueQuery(t.Context(), tc.extra)
			require.NoError(t, err)
			assert.Equal(t, summary, query.selection.fields)
		})
	}
}

func TestLoadSettingsReadsTheSummaryField(t *testing.T) {
	setConfigEnv(t, withEnv(map[string]string{issuesFieldsEnvName: "summary,Summary"}))

	resolved, err := loadSettingsFromEnv()
	require.NoError(t, err)
	assert.Equal(t, []string{"summary", "Summary"}, resolved.issues.fields)
}

func TestSyncIssueSummary(t *testing.T) {
	t.Parallel()

	t.Run("only the mapping that asks for it gets it", func(t *testing.T) {
		t.Parallel()

		result := runSync(t, summaryRoutes(), map[string]source.MappingExtras{issueType: {
			"titled": {"fields": []any{"Summary"}},
			"plain":  {},
		}})
		require.NoError(t, result.err)

		issues := byType(result.data, issueType)
		require.Len(t, issues, 8)
		for _, d := range issues {
			require.Len(t, d.Mappings, 1)
			issue, ok := d.Values[issueType].(map[string]any)
			require.True(t, ok)
			require.Contains(t, issue, fieldSummary, "the key is always present")
			switch d.Mappings[0] {
			case "titled":
				assert.Equal(t, "my summary", issue[fieldSummary])
			default:
				assert.Nil(t, issue[fieldSummary], "a mapping that did not ask for the summary gets null")
			}
			assert.Equal(t, map[string]any{}, d.Values["fields"])
			assert.Equal(t, map[string]any{}, d.Values["fieldsByName"])
		}

		searches := searchedFields(result.fake)
		withSummary := 0
		for _, fields := range searches {
			if slices.Contains(strings.Split(fields, ","), fieldSummary) {
				withSummary++
			}
		}
		assert.Equal(t, 3, withSummary, "only the listings of the mapping asking for it read the summary")
		assert.Len(t, searches, 6)
		assert.NotContains(t, result.logs, "my summary")
	})

	t.Run("from the configuration", func(t *testing.T) {
		t.Parallel()

		result := runSync(t, summaryRoutes(), typesOf(issueType), func(s *settings) {
			s.issues.fields = []string{"summary"}
		})
		require.NoError(t, result.err)
		for _, d := range byType(result.data, issueType) {
			assert.Equal(t, "my summary", valueAt(t, d, "issue.summary"))
		}
		assert.NotContains(t, result.logs, "my summary")
	})

	t.Run("not asked for", func(t *testing.T) {
		t.Parallel()

		result := runSync(t, syncRoutes(), typesOf(issueType))
		require.NoError(t, result.err)
		for _, fields := range searchedFields(result.fake) {
			assert.NotContains(t, strings.Split(fields, ","), fieldSummary)
		}
		for _, d := range byType(result.data, issueType) {
			assert.Nil(t, valueAt(t, d, "issue.summary"))
		}
	})
}

func TestWebhookIssueSummaryPerGroup(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{issueType: {
		"titled": {"fields": []any{"summary"}},
		"plain":  {"fields": []any{"Story Points"}},
	}}
	union := slices.Sorted(slices.Values(append(slices.Clone(testSummaryFields), "customfield_10010")))
	routes := webhookRoutes(issueReadRoute(testIssueID, union, issueJSON(testIssueID, testProjectID, testProjectKey)))
	h := newWebhookHarness(t, routes, types)
	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))

	data := h.emitted()
	require.Len(t, data, 2)
	for _, d := range data {
		switch {
		case slices.Equal(d.Mappings, []string{"titled"}):
			assert.Equal(t, "my summary", valueAt(t, d, "issue.summary"))
			assert.Equal(t, map[string]any{}, valueAt(t, d, "fields"))
		case slices.Equal(d.Mappings, []string{"plain"}):
			assert.Nil(t, valueAt(t, d, "issue.summary"), "a mapping that did not ask for the summary gets null")
			assert.Equal(t, map[string]any{"customfield_10010": float64(3)}, valueAt(t, d, "fields"))
		default:
			t.Fatalf("unexpected mappings %v", d.Mappings)
		}
	}
	assert.Equal(t, 1, countPaths(h.requests(), issuePath+"10001?"), "the work item is read once for both mappings")
}

func TestWebhookIssueWithoutSummary(t *testing.T) {
	t.Parallel()

	h := newWebhookHarness(t, webhookRoutes(), map[string]source.MappingExtras{issueType: {"plain": {}}})
	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))

	data := h.emitted()
	require.Len(t, data, 1, "the read asks for the fixed fields only")
	assert.Nil(t, valueAt(t, data[0], "issue.summary"))
}

func TestSummaryLeaksNowhereElse(t *testing.T) {
	t.Parallel()

	const summaryMarker = leakMarker + "summary"

	page := markLeaves(t, `{"isLast":true,"issues":[`+testFullIssue+`]}`, allowedIssuePaths("issues[].")...)
	page = strings.Replace(page, fmt.Sprintf(`"summary":%q`, leakSummaryOf(t, page)), fmt.Sprintf(`"summary":%q`, summaryMarker), 1)
	require.Contains(t, page, summaryMarker)
	undecodable := `{"isLast":true,"issues":[{"id":"10002","key":"PROJ-3","fields":{"summary":{"text":"` + summaryMarker + `"},` +
		`"project":{"id":"10000","key":"PROJ"}}}]}`

	fake := newFakeJira(withRoutes(syncRoutes(), map[string][]fakeResponse{
		getRoute("/field", nil): {{body: markedFieldList(t)}},
		listingRoute(testProjectID, defaultIssuesJQL, 0, testSummaryFields):  {{body: page}},
		listingRoute(testProjectID, defaultIssuesJQL, 0, testIssueFields):    {{body: page}},
		listingRoute(testProjectID, "labels = broken", 0, testSummaryFields): {{body: undecodable}},
	}))
	src, _ := newTestSource(t, fake, withProjects(testProjectKey))

	typesToSync := map[string]source.MappingExtras{issueType: {
		"titled":  {"fields": []any{"summary"}},
		"plain":   {},
		"broken":  {"jql": "labels = broken", "fields": []any{"summary"}},
		"invalid": {"fields": []any{"summary", "description"}},
	}}

	ctx, logs := contextWithLogger(t)
	results := make(chan source.Data, 100)
	err := src.StartSyncProcess(ctx, typesToSync, results)
	close(results)

	require.ErrorIs(t, err, ErrJiraSource)
	assert.ErrorContains(t, err, `mapping invalid: field not allowed: field "description" can hold personal data`)
	assertNoMarker(t, err.Error())

	data := collectData(t, results)
	require.Len(t, data, 3)
	for _, d := range data {
		encoded, marshalErr := json.Marshal(d)
		require.NoError(t, marshalErr)
		if slices.Equal(d.Mappings, []string{"titled"}) {
			assert.Equal(t, summaryMarker, valueAt(t, d, "issue.summary"))
			assert.Equal(t, 1, strings.Count(string(encoded), leakMarker), "the summary is the only text passed on")
			continue
		}
		assertNoMarker(t, string(encoded))
		assert.Nil(t, valueAt(t, d, "issue.summary"))
	}

	assert.Contains(t, logs.String(), "a field of a work item cannot be decoded, it is left empty")
	assertNoMarker(t, logs.String())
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

// leakSummaryOf returns the marked summary of the work item of page, a marked search page.
func leakSummaryOf(t *testing.T, page string) string {
	t.Helper()

	var decoded struct {
		Issues []struct {
			Fields struct {
				Summary string `json:"summary"`
			} `json:"fields"`
		} `json:"issues"`
	}
	require.NoError(t, json.Unmarshal([]byte(page), &decoded))
	require.Len(t, decoded.Issues, 1)
	require.True(t, strings.HasPrefix(decoded.Issues[0].Fields.Summary, leakMarker))
	return decoded.Issues[0].Fields.Summary
}
