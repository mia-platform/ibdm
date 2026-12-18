// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// githubEnvNames are the variables settingsFromEnv reads.
var githubEnvNames = []string{
	"GITHUB_URL", tokenEnvName, orgEnvName, "GITHUB_HTTP_TIMEOUT", pageSizeEnvName, webhookSecretEnvName, "GITHUB_WEBHOOK_PATH",
}

// setGitHubEnv clears the variables settingsFromEnv reads, then sets vars.
func setGitHubEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range githubEnvNames {
		t.Setenv(name, "")
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

func TestSettingsFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	missingWebhookSecret := "missing environment variable: GITHUB_WEBHOOK_SECRET"

	testCases := map[string]struct {
		envVars          map[string]string
		expectedErr      error
		expectedMsg      string
		expectedSettings sourceSettings
	}{
		"valid full configuration": {
			envVars: map[string]string{
				"GITHUB_TOKEN":          "my-token",
				"GITHUB_ORG":            "my-org",
				"GITHUB_URL":            "https://github.example.com/api/v3",
				"GITHUB_HTTP_TIMEOUT":   "10s",
				"GITHUB_PAGE_SIZE":      "50",
				"GITHUB_WEBHOOK_SECRET": "my-webhook-secret",
				"GITHUB_WEBHOOK_PATH":   "/webhook/custom",
			},
			expectedSettings: sourceSettings{
				URL:           "https://github.example.com/api/v3",
				Token:         "my-token",
				Org:           "my-org",
				HTTPTimeout:   10 * time.Second,
				PageSize:      50,
				WebhookSecret: "my-webhook-secret",
				WebhookPath:   "/webhook/custom",
			},
		},
		"valid minimal configuration uses defaults": {
			envVars: map[string]string{"GITHUB_TOKEN": "my-token", "GITHUB_ORG": "my-org"},
			expectedSettings: sourceSettings{
				URL:         "https://api.github.com",
				Token:       "my-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    100,
				WebhookPath: "/github/webhook",
			},
		},
		"url used as it is": {
			envVars: map[string]string{"GITHUB_TOKEN": "my-token", "GITHUB_ORG": "my-org", "GITHUB_URL": "https://github.example.com/"},
			expectedSettings: sourceSettings{
				URL:         "https://github.example.com/",
				Token:       "my-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    100,
				WebhookPath: "/github/webhook",
			},
		},
		"page size at lower bound is accepted": {
			envVars: map[string]string{"GITHUB_TOKEN": "my-token", "GITHUB_ORG": "my-org", "GITHUB_PAGE_SIZE": "1"},
			expectedSettings: sourceSettings{
				URL:         "https://api.github.com",
				Token:       "my-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    1,
				WebhookPath: "/github/webhook",
			},
		},
		"missing GITHUB_TOKEN returns error": {
			envVars:     map[string]string{"GITHUB_ORG": "my-org"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: GITHUB_TOKEN",
		},
		"missing GITHUB_ORG returns error": {
			envVars:     map[string]string{"GITHUB_TOKEN": "my-token"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: GITHUB_ORG",
		},
		"page size below lower bound returns error": {
			envVars:     map[string]string{"GITHUB_TOKEN": "my-token", "GITHUB_ORG": "my-org", "GITHUB_PAGE_SIZE": "0"},
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: "invalid environment value: GITHUB_PAGE_SIZE must be between 1 and 100, got 0",
		},
		"page size above upper bound returns error": {
			envVars:     map[string]string{"GITHUB_TOKEN": "my-token", "GITHUB_ORG": "my-org", "GITHUB_PAGE_SIZE": "101"},
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: "invalid environment value: GITHUB_PAGE_SIZE must be between 1 and 100, got 101",
		},
		"unparsable timeout returns error": {
			envVars:     map[string]string{"GITHUB_TOKEN": "my-token", "GITHUB_ORG": "my-org", "GITHUB_HTTP_TIMEOUT": "soon"},
			expectedMsg: "invalid duration",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setGitHubEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			if tc.expectedMsg != "" {
				require.Error(t, err)
				if tc.expectedErr != nil {
					require.ErrorIs(t, err, tc.expectedErr)
				}
				assert.ErrorContains(t, err, tc.expectedMsg)
				assert.NotContains(t, err.Error(), "my-token")
				return
			}

			require.NoError(t, err)
			require.EqualError(t, cfg.webhookSecretError(), missingWebhookSecret)
			require.ErrorIs(t, cfg.webhookSecretError(), ErrMissingEnvVariable)
			cfg.missingWebhookSecret = nil
			assert.Equal(t, tc.expectedSettings, cfg)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("valid configuration", func(t *testing.T) {
		setGitHubEnv(t, map[string]string{
			"GITHUB_TOKEN":        "my-token",
			"GITHUB_ORG":          "my-org",
			"GITHUB_URL":          "https://github.example.com/api/v3",
			"GITHUB_HTTP_TIMEOUT": "10s",
			"GITHUB_PAGE_SIZE":    "50",
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, "https://github.example.com/api/v3", src.client.baseURL)
		assert.Equal(t, "my-org", src.client.org)
		assert.Equal(t, "my-token", src.client.token)
		assert.Equal(t, 50, src.client.pageSize)
		assert.Equal(t, 10*time.Second, src.client.httpClient.Timeout)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrGitHubSource)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		assert.EqualError(t, err, "github source: missing environment variable: GITHUB_WEBHOOK_SECRET", "the message names the variable")
	})

	invalid := map[string]map[string]string{
		"missing token":     {"GITHUB_ORG": "my-org"},
		"missing org":       {"GITHUB_TOKEN": "my-token"},
		"invalid page size": {"GITHUB_TOKEN": "my-token", "GITHUB_ORG": "my-org", "GITHUB_PAGE_SIZE": "0"},
	}
	for name, vars := range invalid {
		t.Run(name, func(t *testing.T) {
			setGitHubEnv(t, vars)

			src, err := NewSourceFromEnv()
			require.ErrorIs(t, err, ErrGitHubSource)
			assert.Nil(t, src)
		})
	}
}
