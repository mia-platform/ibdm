// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
)

// builtInIssueFields are the fields the listings of the built-in issues mapping ask for: the
// fixed ones and the summary.
var builtInIssueFields = slices.Sorted(slices.Values(append(slices.Clone(testIssueFields), "summary")))

// TestBuiltInIssuesMappingWithoutASummary renders the built-in issues mapping for a work item
// whose summary is null or missing: the summary is null and the title is the key.
func TestBuiltInIssuesMappingWithoutASummary(t *testing.T) {
	t.Parallel()

	mappers, types := builtInMappings(t)
	item := findItem(t, renderSync(t, mappers, types, testSiteURL), issueType, hashOf(t, "jira-issue", testSiteKey, "10001"))

	testCases := map[string]map[string]any{
		"null summary":    {"summary": nil},
		"missing summary": {},
	}
	for name, fields := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			values := maps.Clone(item.data.Values)
			values["fields"] = fields
			output, _, err := mappers[issueType].ApplyTemplates(values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"title": "PROJ-1"}, output.Metadata)
			require.Contains(t, output.Spec, "summary")
			assert.Nil(t, output.Spec["summary"])
		})
	}
}
