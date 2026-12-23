// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
)

// renderWorkflowRun runs a completed event of run through the webhook processor and renders it
// with the internal workflow runs mapping.
func renderWorkflowRun(t *testing.T, m mapper.Mapper, run map[string]any) mapper.MappedData {
	t.Helper()

	data := processOne(t, &workflowRunProcessor{}, workflowRunType, eventBody(t, "completed", "workflow_run", run))
	output, _, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
	require.NoError(t, err)
	return output
}

func TestWorkflowRunsMappingQuoting(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, workflowRunsMappingName, workflowRunType)
	expectedIdentifier := githubHash(testRunID, testRunURL)

	t.Run("a name carrying yaml syntax stays one string, in the title too", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"Build: release", "[nightly] build", "Build # main", "true", "1.10", `Build "quoted" \ path`} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				run := decodeObject(t, testWorkflowRunJSON)
				run["name"] = name

				output := renderWorkflowRun(t, m, run)
				assert.Equal(t, expectedIdentifier, output.Identifier)
				assert.Equal(t, map[string]any{"title": "my-org/my-service " + name + " #42"}, output.Metadata)
				assert.Equal(t, name, output.Spec["name"])
			})
		}
	})

	t.Run("a head branch or a head sha that reads as another yaml type stays a string", func(t *testing.T) {
		t.Parallel()

		for _, value := range []string{"1.10", "2024-01-01", "true", "0123456789012345678901234567890123456789"} {
			t.Run(value, func(t *testing.T) {
				t.Parallel()

				run := decodeObject(t, testWorkflowRunJSON)
				run["head_branch"] = value
				run["head_sha"] = value

				output := renderWorkflowRun(t, m, run)
				assert.Equal(t, expectedIdentifier, output.Identifier)
				assert.Equal(t, value, output.Spec["headBranch"])
				assert.Equal(t, value, output.Spec["headSha"])
			})
		}
	})

	t.Run("a null name or head branch renders as an empty string", func(t *testing.T) {
		t.Parallel()

		run := decodeObject(t, testWorkflowRunJSON)
		run["name"] = nil
		run["head_branch"] = nil

		output := renderWorkflowRun(t, m, run)
		assert.Equal(t, expectedIdentifier, output.Identifier)
		for _, field := range []string{"name", "headBranch"} {
			assert.IsType(t, "", output.Spec[field], field)
			assert.Empty(t, output.Spec[field], field)
		}
	})
}
