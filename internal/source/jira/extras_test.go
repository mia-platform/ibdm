// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestCheckExtraKeys(t *testing.T) {
	t.Parallel()

	require.NoError(t, checkExtraKeys(projectType, source.Extra{}))
	require.NoError(t, checkExtraKeys(issueType, source.Extra{"jql": "issuetype = Bug", "fields": []any{}}))

	err := checkExtraKeys(componentType, source.Extra{"scope": "project", "jql": "issuetype = Bug"})
	require.ErrorIs(t, err, errUnknownExtraKey)
	assert.EqualError(t, err, "unknown extra key: jql, scope")
}

func TestStringList(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		value    any
		expected []string
		ok       bool
	}{
		"strings":               {value: []string{"labels", "Story Points"}, expected: []string{"labels", "Story Points"}, ok: true},
		"values":                {value: []any{"labels", "Story Points"}, expected: []string{"labels", "Story Points"}, ok: true},
		"empty list":            {value: []any{}, expected: []string{}, ok: true},
		"an empty string":       {value: []string{"labels", ""}, expected: []string{"labels", ""}},
		"an empty value":        {value: []any{"labels", ""}},
		"a value not a string":  {value: []any{"labels", 10}},
		"a string, not a list":  {value: "labels"},
		"a map, not a list":     {value: map[string]any{"labels": true}},
		"nothing":               {value: nil},
		"a number, not a list":  {value: 5},
		"a list of lists":       {value: []any{[]any{"labels"}}},
		"a boolean, not a list": {value: true},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			list, ok := stringList(tc.value)
			assert.Equal(t, tc.ok, ok)
			if tc.ok {
				assert.Equal(t, tc.expected, list)
			}
		})
	}
}

func TestResolveIssueQuery(t *testing.T) {
	t.Parallel()

	src, _ := newTestSource(t, http.NotFoundHandler(), func(s *sourceSettings) {
		s.issues = issueSettings{jql: "${bug}", fields: []string{"Story Points"}}
	})
	src.fields = newTestCatalogue(t)

	testCases := map[string]struct {
		extra          source.Extra
		expectedJQL    string
		expectedFields []string
		err            error
	}{
		"the configuration for every key absent": {
			extra:          source.Extra{},
			expectedJQL:    "(issuetype = Bug)",
			expectedFields: []string{"customfield_10010"},
		},
		"a query of the mapping": {
			extra:          source.Extra{"jql": "${open} AND labels = backend"},
			expectedJQL:    "(statusCategory != Done) AND labels = backend",
			expectedFields: []string{"customfield_10010"},
		},
		"fields of the mapping, by id and by name": {
			extra:          source.Extra{"fields": []any{"Target Date", "customfield_10012", "labels"}},
			expectedJQL:    "(issuetype = Bug)",
			expectedFields: []string{"customfield_10010", "customfield_10011", "customfield_10012", "labels"},
		},
		"people and free text, by id and by name": {
			extra:          source.Extra{"fields": []any{"assignee", "Reviewer", "description", "Notes", "Summary"}},
			expectedJQL:    "(issuetype = Bug)",
			expectedFields: []string{"assignee", "customfield_10010", "customfield_10013", "customfield_10014", "description", "summary"},
		},
		"no field of the mapping": {
			extra:          source.Extra{"fields": []any{}},
			expectedJQL:    "(issuetype = Bug)",
			expectedFields: []string{"customfield_10010"},
		},
		"a field of the mapping that the configuration also reads": {
			extra:          source.Extra{"fields": []any{"customfield_10010", "Story Points", "summary"}},
			expectedJQL:    "(issuetype = Bug)",
			expectedFields: []string{"customfield_10010", "summary"},
		},
		"unknown key":          {extra: source.Extra{"metrics": []any{}}, err: errUnknownExtraKey},
		"empty query":          {extra: source.Extra{"jql": " "}, err: errInvalidExtraValue},
		"query not a string":   {extra: source.Extra{"jql": []any{"issuetype = Bug"}}, err: errInvalidExtraValue},
		"fields not a list":    {extra: source.Extra{"fields": "labels"}, err: errInvalidExtraValue},
		"order by":             {extra: source.Extra{"jql": "issuetype = Bug ORDER BY created"}, err: errOrderBy},
		"undefined":            {extra: source.Extra{"jql": "${nope}"}, err: errUndefinedPlaceholder},
		"field unknown":        {extra: source.Extra{"fields": []any{"customfield_99999"}}, err: errInvalidField},
		"field name ambiguous": {extra: source.Extra{"fields": []any{"Team"}}, err: errInvalidField},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			query, err := src.resolveIssueQuery(t.Context(), tc.extra)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectedJQL, query.jql)
			ids := make([]string, 0, len(query.selection.fields))
			for _, field := range query.selection.fields {
				ids = append(ids, field.id)
			}
			assert.Equal(t, tc.expectedFields, ids)
		})
	}
}

func TestIssueQueryKey(t *testing.T) {
	t.Parallel()

	src, _ := newTestSource(t, http.NotFoundHandler())
	src.fields = newTestCatalogue(t)

	key := func(extra source.Extra) string {
		t.Helper()
		query, err := src.resolveIssueQuery(t.Context(), extra)
		require.NoError(t, err)
		return query.key()
	}

	assert.Equal(t, key(source.Extra{}), key(source.Extra{"jql": defaultIssuesJQL}), "a declared default is the same read")
	assert.Equal(t, key(source.Extra{"fields": []any{"Story Points", "labels"}}), key(source.Extra{"fields": []any{"labels", "customfield_10010"}}))
	assert.NotEqual(t, key(source.Extra{}), key(source.Extra{"fields": []any{"labels"}}))
	assert.NotEqual(t, key(source.Extra{}), key(source.Extra{"jql": "${bug}"}))
}

func TestParseJQL(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		queryOutcomeRoute("my secret words"):  {{body: testInvalidQueryOutcome}},
		queryOutcomeRoute("issuetype = Epic"): {{body: `{"warnings":["The value 'my secret words' does not exist for the field 'issuetype'."]}`}},
	})
	src, _ := newTestSource(t, fake)

	outcomes, err := src.client.parseJQL(t.Context(), []string{"issuetype = Bug", "my secret words", "issuetype = Epic"})
	require.NoError(t, err)
	require.Len(t, outcomes, 3)
	require.NoError(t, outcomes[0])
	require.ErrorIs(t, outcomes[1], errInvalidQuery)
	assert.EqualError(t, outcomes[1], "jira refused the query (1 errors)")
	require.ErrorIs(t, outcomes[2], errQueryWarnings)
	assert.EqualError(t, outcomes[2], "jira validated the query with warnings (1 warnings)")

	requests := fake.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, http.MethodPost, requests[0].method)
	assert.Equal(t, testAPIRoot+"/jql/parse", requests[0].path)
	assert.Equal(t, url.Values{"validation": {"strict"}}, requests[0].query)
	assert.Equal(t, "application/json", requests[0].header.Get("Content-Type"))
	assert.JSONEq(t, `{"queries":["issuetype = Bug","my secret words","issuetype = Epic"]}`, requests[0].body)
}

func TestParseJQLFailures(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		response fakeResponse
		target   error
		expected string
	}{
		"a malformed request keeps only the count": {
			response: fakeResponse{status: http.StatusBadRequest, body: testInvalidQueryBody},
			expected: "jira API returned status 400 for /jql/parse: invalid request (1 error)",
		},
		"an outcome missing": {
			response: fakeResponse{body: `{"queries":[{"query":"my secret words","errors":["my secret words"]}]}`},
			target:   errParseMismatch,
			expected: "jira did not validate every query: 1 outcomes for 2 queries",
		},
		"a server failure": {
			response: failingResponse,
			expected: "jira API returned status 500 for /jql/parse",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, _ := newTestSource(t, newFakeJira(map[string][]fakeResponse{parseRoute: {tc.response}}), func(s *sourceSettings) {
				s.retry.maxAttempts = 1
			})

			outcomes, err := src.client.parseJQL(t.Context(), []string{"my secret words", "issuetype = Bug"})
			require.Error(t, err)
			assert.Nil(t, outcomes)
			if tc.target != nil {
				require.ErrorIs(t, err, tc.target)
			}
			assert.Contains(t, err.Error(), tc.expected)
			assert.NotContains(t, err.Error(), "my secret words")
		})
	}
}

func TestParsedQueryErr(t *testing.T) {
	t.Parallel()

	require.NoError(t, parsedQuery{}.err())
	assert.EqualError(t, parsedQuery{Errors: []json.RawMessage{[]byte(`"a"`), []byte(`"b"`)}, Warnings: []json.RawMessage{[]byte(`"c"`)}}.err(),
		"jira refused the query (2 errors)", "errors win over warnings")
}
