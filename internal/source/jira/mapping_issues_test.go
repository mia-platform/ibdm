// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
)

// builtInIssueFields are the fields the listings of the built-in issues mapping ask for: the
// fixed ones only, as it declares no field.
var builtInIssueFields = testIssueFields

// TestBuiltInIssuesMappingWithoutASummary renders the built-in issues mapping for a work item
// whose summary is null: the summary is null and the title is the key, whatever the selected
// fields hold.
func TestBuiltInIssuesMappingWithoutASummary(t *testing.T) {
	t.Parallel()

	mappers, types := builtInMappings(t)
	item := findItem(t, renderSync(t, mappers, types, testSiteURL), issueType, hashOf(t, "jira-issue", testSiteKey, "10001"))
	require.Equal(t, "my summary", item.output.Spec["summary"], "the summary is read from the fixed fields")

	testCases := map[string]map[string]any{
		"no field selected":          {},
		"the summary field selected": {"summary": "my other summary"},
	}
	for name, fields := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			issue, ok := item.data.Values[issueType].(map[string]any)
			require.True(t, ok)
			issue = maps.Clone(issue)
			issue["summary"] = nil
			values := maps.Clone(item.data.Values)
			values[issueType] = issue
			values["fields"] = fields

			output, _, err := mappers[issueType].ApplyTemplates(values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"title": "PROJ-1"}, output.Metadata)
			require.Contains(t, output.Spec, "summary")
			assert.Nil(t, output.Spec["summary"])
		})
	}
}
