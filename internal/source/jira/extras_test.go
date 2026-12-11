// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"net/http"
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

	src, _ := newTestSource(t, http.NotFoundHandler(), func(s *settings) {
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
			expectedFields: []string{"customfield_10011", "customfield_10012", "labels"},
		},
		"no field": {
			extra:          source.Extra{"fields": []any{}},
			expectedJQL:    "(issuetype = Bug)",
			expectedFields: []string{},
		},
		"unknown key":          {extra: source.Extra{"metrics": []any{}}, err: errUnknownExtraKey},
		"empty query":          {extra: source.Extra{"jql": " "}, err: errInvalidExtraValue},
		"query not a string":   {extra: source.Extra{"jql": []any{"issuetype = Bug"}}, err: errInvalidExtraValue},
		"fields not a list":    {extra: source.Extra{"fields": "labels"}, err: errInvalidExtraValue},
		"order by":             {extra: source.Extra{"jql": "issuetype = Bug ORDER BY created"}, err: errOrderBy},
		"undefined":            {extra: source.Extra{"jql": "${nope}"}, err: errUndefinedPlaceholder},
		"denied field":         {extra: source.Extra{"fields": []any{"assignee"}}, err: errFieldNotAllowed},
		"denied custom field":  {extra: source.Extra{"fields": []any{"Reviewer"}}, err: errFieldNotAllowed},
		"field unknown":        {extra: source.Extra{"fields": []any{"customfield_99999"}}, err: errFieldNotAllowed},
		"field name ambiguous": {extra: source.Extra{"fields": []any{"Team"}}, err: errFieldNotAllowed},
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

func TestValidateJQL(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute(searchPath, validationQuery("issuetype = Bug")):  {{body: testValidationBody}},
		getRoute(searchPath, validationQuery("issuetype = Epic")): {{body: `{"total":0,"issues":[],"warningMessages":["my secret words"]}`}},
		getRoute(searchPath, validationQuery("my secret words")):  {{status: http.StatusBadRequest, body: testInvalidQueryBody}},
	})
	src, _ := newTestSource(t, fake)

	require.NoError(t, src.client.validateJQL(t.Context(), "issuetype = Bug"))

	err := src.client.validateJQL(t.Context(), "issuetype = Epic")
	require.ErrorIs(t, err, errSearchWarnings)
	assert.NotContains(t, err.Error(), "my secret words")

	err = src.client.validateJQL(t.Context(), "my secret words")
	code, ok := statusCode(err)
	require.True(t, ok)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.NotContains(t, err.Error(), "my secret words")
}
