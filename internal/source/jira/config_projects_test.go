// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadSettingsFromEnvAllProjects(t *testing.T) {
	for name, value := range map[string]string{"star": "*", "star with spaces": "  * "} {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(map[string]string{projectKeysEnvName: value}))

			resolved, err := loadSettingsFromEnv()
			require.NoError(t, err)
			assert.True(t, resolved.allProjects)
			assert.Empty(t, resolved.projectKeys)
		})
	}

	t.Run("a list of keys reads those projects only", func(t *testing.T) {
		setConfigEnv(t, withEnv(map[string]string{projectKeysEnvName: "PROJ,OPS"}))

		resolved, err := loadSettingsFromEnv()
		require.NoError(t, err)
		assert.False(t, resolved.allProjects)
		assert.Equal(t, []string{"PROJ", "OPS"}, resolved.projectKeys)
	})

	t.Run("the source reads every project", func(t *testing.T) {
		setConfigEnv(t, withEnv(map[string]string{projectKeysEnvName: "*"}))

		src, err := NewSource()
		require.NoError(t, err)
		assert.True(t, src.allProjects)
		assert.Empty(t, src.projectKeys)
		assert.True(t, src.inProjects("ANY"), "every project is in scope")
	})
}

func TestLoadSettingsFromEnvAllProjectsMixedWithKeys(t *testing.T) {
	testCases := map[string]struct {
		value    string
		expected string
	}{
		"star first":   {"*,PROJ", "JIRA_PROJECT_KEYS: item 1 is *, which selects every project and must be the only value"},
		"star last":    {"PROJ, OPS, *", "JIRA_PROJECT_KEYS: item 3 is *, which selects every project and must be the only value"},
		"star twice":   {"*,*", "JIRA_PROJECT_KEYS: item 1 is *, which selects every project and must be the only value"},
		"star, comma":  {"*,", "JIRA_PROJECT_KEYS: item 1 is *, which selects every project and must be the only value"},
		"star in text": {"PROJ*", "JIRA_PROJECT_KEYS: item 1 is not a project key: an uppercase letter followed by uppercase letters, digits or underscores"},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(map[string]string{projectKeysEnvName: test.value}))

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrInvalidEnvVariable)
			require.EqualError(t, err, "invalid environment value: "+test.expected)
		})
	}

	t.Run("an empty value is still missing", func(t *testing.T) {
		vars := requiredEnv()
		delete(vars, projectKeysEnvName)
		setConfigEnv(t, vars)

		_, err := loadSettingsFromEnv()
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		require.EqualError(t, err, "missing environment variable: JIRA_PROJECT_KEYS")
	})
}

func TestSettingsValidateAllProjects(t *testing.T) {
	t.Parallel()

	s := newSettings(testCloudSiteURL, testAuth())
	s.allProjects = true
	require.NoError(t, s.validate())

	s.projectKeys = []string{testProjectKey}
	err := s.validate()
	require.ErrorIs(t, err, ErrInvalidSettings)
	require.EqualError(t, err, "invalid settings: no project key may be configured when every project is read")

	s = newSettings(testCloudSiteURL, testAuth())
	require.ErrorIs(t, s.validate(), ErrInvalidSettings, "configured projects need at least one key")
}
