// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveQuery(t *testing.T) {
	t.Parallel()

	definitions := map[string]string{
		"bug":  "issuetype = Bug",
		"open": "statusCategory != Done",
		"team": "labels in (team-a, team-b)",
	}

	testCases := map[string]struct {
		jql      string
		expected string
		err      error
		message  string
	}{
		"no placeholder": {
			jql:      "issuetype = Story",
			expected: "issuetype = Story",
		},
		"placeholders in parentheses": {
			jql:      "${bug} AND ${open} OR ${team}",
			expected: "(issuetype = Bug) AND (statusCategory != Done) OR (labels in (team-a, team-b))",
		},
		"the same placeholder twice": {
			jql:      "${bug} OR ${bug}",
			expected: "(issuetype = Bug) OR (issuetype = Bug)",
		},
		"a dollar sign alone is kept": {
			jql:      `labels = "cost$"`,
			expected: `labels = "cost$"`,
		},
		"undefined placeholders, each named once": {
			jql:     "${nope} AND ${bug} AND ${other} AND ${nope}",
			err:     errUndefinedPlaceholder,
			message: "undefined placeholder: nope, other",
		},
		"placeholder name not a word": {
			jql: "${my secret words}",
			err: errMalformedPlaceholder,
		},
		"empty placeholder": {
			jql: "${} AND ${bug}",
			err: errMalformedPlaceholder,
		},
		"unterminated placeholder": {
			jql: "${bug} AND ${open",
			err: errMalformedPlaceholder,
		},
		"order by": {
			jql: "issuetype = Bug ORDER BY created",
			err: errOrderBy,
		},
		"order by in lower case over several spaces": {
			jql: "issuetype = Bug order\t  by created",
			err: errOrderBy,
		},
		"order by brought by a definition": {
			jql: "${sorted}",
			err: errOrderBy,
		},
		"order without by is a word like any other": {
			jql:      `labels = border AND labels = "work order"`,
			expected: `labels = border AND labels = "work order"`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			withSorted := map[string]string{"sorted": "issuetype = Bug ORDER BY id"}
			for key, value := range definitions {
				withSorted[key] = value
			}

			resolved, err := resolveQuery(tc.jql, withSorted)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Empty(t, resolved)
				assert.NotContains(t, err.Error(), "my secret words")
				if tc.message != "" {
					assert.EqualError(t, err, tc.message)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, resolved)
		})
	}
}

func TestProjectQuery(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "project = 10000 AND (issuetype = Bug OR issuetype = Story)", projectQuery("10000", "issuetype = Bug OR issuetype = Story"))
	assert.Equal(t, "project = 10000", projectQuery("10000", " "))
}
