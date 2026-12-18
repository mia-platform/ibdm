// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitlabEnvNames are the variables settingsFromEnv reads.
var gitlabEnvNames = []string{"GITLAB_TOKEN", "GITLAB_BASE_URL", "GITLAB_WEBHOOK_PATH", "GITLAB_WEBHOOK_TOKEN"}

// setGitLabEnv removes the variables settingsFromEnv reads, then sets vars. The variables are
// removed rather than emptied because GITLAB_TOKEN and GITLAB_BASE_URL are required to be set, not
// to be non-empty; t.Setenv restores them when the test ends.
func setGitLabEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range gitlabEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

func TestSettingsFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars          map[string]string
		expectedErr      error
		expectedMsg      string
		expectedSettings sourceSettings
	}{
		"valid full configuration": {
			envVars: map[string]string{
				"GITLAB_TOKEN":         "my-token",
				"GITLAB_BASE_URL":      "https://gitlab.example.com",
				"GITLAB_WEBHOOK_PATH":  "/hooks/gitlab",
				"GITLAB_WEBHOOK_TOKEN": "my-webhook-token",
			},
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-token", BaseURL: "https://gitlab.example.com"},
				Webhook: webhookSettings{WebhookPath: "/hooks/gitlab", WebhookToken: "my-webhook-token"},
			},
		},
		"valid minimal configuration uses defaults": {
			envVars: map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": "https://gitlab.example.com"},
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-token", BaseURL: "https://gitlab.example.com"},
				Webhook: webhookSettings{WebhookPath: "/gitlab/webhook"},
			},
		},
		"empty webhook path uses the default": {
			envVars: map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": "https://gitlab.example.com", "GITLAB_WEBHOOK_PATH": ""},
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-token", BaseURL: "https://gitlab.example.com"},
				Webhook: webhookSettings{WebhookPath: "/gitlab/webhook"},
			},
		},
		"empty token is accepted": {
			envVars: map[string]string{"GITLAB_TOKEN": "", "GITLAB_BASE_URL": "https://gitlab.example.com"},
			expectedSettings: sourceSettings{
				API:     apiSettings{BaseURL: "https://gitlab.example.com"},
				Webhook: webhookSettings{WebhookPath: "/gitlab/webhook"},
			},
		},
		"base url used as it is": {
			envVars: map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": "https://gitlab.example.com/api/v4"},
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-token", BaseURL: "https://gitlab.example.com/api/v4"},
				Webhook: webhookSettings{WebhookPath: "/gitlab/webhook"},
			},
		},
		"nothing set returns error": {
			expectedMsg: `env: required environment variable "GITLAB_TOKEN" is not set; required environment variable "GITLAB_BASE_URL" is not set`,
		},
		"missing GITLAB_BASE_URL returns error": {
			envVars:     map[string]string{"GITLAB_TOKEN": "my-token"},
			expectedMsg: `env: required environment variable "GITLAB_BASE_URL" is not set`,
		},
		"empty GITLAB_BASE_URL returns error": {
			envVars:     map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": ""},
			expectedErr: ErrSourceConfigNotValid,
			expectedMsg: "gitlab source configuration not valid: GITLAB_BASE_URL is required",
		},
		"webhook path without leading slash returns error": {
			envVars:     map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": "https://gitlab.example.com", "GITLAB_WEBHOOK_PATH": "hooks/gitlab"},
			expectedErr: ErrWebhookConfigNotValid,
			expectedMsg: "gitlab webhook configuration not valid: GITLAB_WEBHOOK_PATH must start with '/'",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setGitLabEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			if tc.expectedMsg != "" {
				require.Error(t, err)
				if tc.expectedErr != nil {
					require.ErrorIs(t, err, tc.expectedErr)
				}
				assert.EqualError(t, err, tc.expectedMsg)
				assert.NotContains(t, err.Error(), "my-token")
				return
			}

			require.NoError(t, err)
			assert.Equal(t, ErrWebhookTokenMissing, cfg.Webhook.webhookTokenError(), "the error names no field of the document")
			cfg.Webhook.missingWebhookToken = nil
			assert.Equal(t, tc.expectedSettings, cfg)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("valid configuration", func(t *testing.T) {
		setGitLabEnv(t, map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": "https://gitlab.example.com"})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, apiSettings{Token: "my-token", BaseURL: "https://gitlab.example.com"}, src.c.config)
		assert.Equal(t, defaultTimeout, src.c.http.Timeout)
		assert.Equal(t, "/gitlab/webhook", src.webhook.WebhookPath)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrWebhookTokenMissing)
		assert.EqualError(t, err, "webhook token not configured", "the message is the one of the variables")
	})

	invalid := map[string]struct {
		envVars     map[string]string
		expectedErr error
		expectedMsg string
	}{
		"missing variables": {
			expectedMsg: `source creation error: env: required environment variable "GITLAB_TOKEN" is not set; required environment variable "GITLAB_BASE_URL" is not set`,
		},
		"empty base url": {
			envVars:     map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": ""},
			expectedErr: ErrSourceConfigNotValid,
			expectedMsg: "source creation error: gitlab source configuration not valid: GITLAB_BASE_URL is required",
		},
		"invalid webhook path": {
			envVars:     map[string]string{"GITLAB_TOKEN": "my-token", "GITLAB_BASE_URL": "https://gitlab.example.com", "GITLAB_WEBHOOK_PATH": "no-leading-slash"},
			expectedErr: ErrWebhookConfigNotValid,
			expectedMsg: "source creation error: gitlab webhook configuration not valid: GITLAB_WEBHOOK_PATH must start with '/'",
		},
	}
	for name, tc := range invalid {
		t.Run(name, func(t *testing.T) {
			setGitLabEnv(t, tc.envVars)

			src, err := NewSourceFromEnv()
			require.ErrorIs(t, err, ErrSourceCreation)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
			}
			assert.EqualError(t, err, tc.expectedMsg)
			assert.Nil(t, src)
		})
	}
}
