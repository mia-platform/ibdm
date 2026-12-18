// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sysdigEnvNames are the variables settingsFromEnv reads.
var sysdigEnvNames = []string{
	"SYSDIG_URL",
	"SYSDIG_API_TOKEN",
	"SYSDIG_HTTP_TIMEOUT",
	"SYSDIG_PAGE_SIZE",
	"SYSDIG_WEBHOOK_URL",
	"SYSDIG_BASE_URL",
	"SYSDIG_BEARER_TOKEN",
}

// setSysdigEnv removes the variables settingsFromEnv reads, then sets vars, so that variables set
// outside the test do not change its result. The variables are removed rather than emptied, so
// that each case sets exactly the variables it lists; t.Setenv restores them when the test ends.
func setSysdigEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range sysdigEnvNames {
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
				"SYSDIG_URL":          "https://sysdig.example.com",
				"SYSDIG_API_TOKEN":    "my-api-token",
				"SYSDIG_HTTP_TIMEOUT": "15s",
				"SYSDIG_PAGE_SIZE":    "500",
				"SYSDIG_WEBHOOK_URL":  "/custom/webhook",
				"SYSDIG_BASE_URL":     "https://vulnerability.sysdig.example.com",
				"SYSDIG_BEARER_TOKEN": "my-vulnerability-token",
			},
			expectedSettings: sourceSettings{
				API: apiSettings{URL: "https://sysdig.example.com", APIToken: "my-api-token", HTTPTimeout: 15 * time.Second, PageSize: 500},
				Webhook: webhookSettings{
					WebhookPath:        "/custom/webhook",
					VulnerabilityURL:   "https://vulnerability.sysdig.example.com",
					VulnerabilityToken: "my-vulnerability-token",
				},
			},
		},
		"valid minimal configuration uses defaults and no fallback": {
			envVars: map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token"},
			expectedSettings: sourceSettings{
				API:     apiSettings{URL: "https://sysdig.example.com", APIToken: "my-api-token", HTTPTimeout: 30 * time.Second, PageSize: 1000},
				Webhook: webhookSettings{WebhookPath: "/sysdig/webhook"},
			},
		},
		"urls used as they are": {
			envVars: map[string]string{
				"SYSDIG_URL":       "https://sysdig.example.com/",
				"SYSDIG_API_TOKEN": "my-api-token",
				"SYSDIG_BASE_URL":  "https://vulnerability.sysdig.example.com/",
			},
			expectedSettings: sourceSettings{
				API:     apiSettings{URL: "https://sysdig.example.com/", APIToken: "my-api-token", HTTPTimeout: 30 * time.Second, PageSize: 1000},
				Webhook: webhookSettings{WebhookPath: "/sysdig/webhook", VulnerabilityURL: "https://vulnerability.sysdig.example.com/"},
			},
		},
		"webhook path without leading slash is accepted": {
			envVars: map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token", "SYSDIG_WEBHOOK_URL": "custom/webhook"},
			expectedSettings: sourceSettings{
				API:     apiSettings{URL: "https://sysdig.example.com", APIToken: "my-api-token", HTTPTimeout: 30 * time.Second, PageSize: 1000},
				Webhook: webhookSettings{WebhookPath: "custom/webhook"},
			},
		},
		"zero http timeout is accepted": {
			envVars: map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token", "SYSDIG_HTTP_TIMEOUT": "0s"},
			expectedSettings: sourceSettings{
				API:     apiSettings{URL: "https://sysdig.example.com", APIToken: "my-api-token", PageSize: 1000},
				Webhook: webhookSettings{WebhookPath: "/sysdig/webhook"},
			},
		},
		"nothing set returns error": {
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: SYSDIG_URL",
		},
		"missing SYSDIG_API_TOKEN returns error": {
			envVars:     map[string]string{"SYSDIG_URL": "https://sysdig.example.com"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: SYSDIG_API_TOKEN",
		},
		"empty SYSDIG_URL returns error": {
			envVars:     map[string]string{"SYSDIG_URL": "", "SYSDIG_API_TOKEN": "my-api-token"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: SYSDIG_URL",
		},
		"page size too small returns error": {
			envVars:     map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token", "SYSDIG_PAGE_SIZE": "0"},
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: "invalid environment value: SYSDIG_PAGE_SIZE must be between 1 and 1000, got 0",
		},
		"page size too large returns error": {
			envVars:     map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token", "SYSDIG_PAGE_SIZE": "1001"},
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: "invalid environment value: SYSDIG_PAGE_SIZE must be between 1 and 1000, got 1001",
		},
		"unparsable timeout returns error": {
			envVars:     map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token", "SYSDIG_HTTP_TIMEOUT": "soon"},
			expectedMsg: `env: parse error on field "HTTPTimeout" of type "time.Duration": unable to parse duration: time: invalid duration "soon"`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setSysdigEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			if tc.expectedMsg != "" {
				require.Error(t, err)
				if tc.expectedErr != nil {
					require.ErrorIs(t, err, tc.expectedErr)
				}
				assert.EqualError(t, err, tc.expectedMsg)
				assert.NotContains(t, err.Error(), "my-api-token")
				return
			}

			require.NoError(t, err)
			cfg.Webhook.missingVulnerabilityURL = nil
			cfg.Webhook.missingVulnerabilityToken = nil
			assert.Equal(t, tc.expectedSettings, cfg)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("valid configuration", func(t *testing.T) {
		setSysdigEnv(t, map[string]string{
			"SYSDIG_URL":          "https://sysdig.example.com",
			"SYSDIG_API_TOKEN":    "my-api-token",
			"SYSDIG_HTTP_TIMEOUT": "15s",
			"SYSDIG_BASE_URL":     "https://vulnerability.sysdig.example.com",
			"SYSDIG_BEARER_TOKEN": "my-vulnerability-token",
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, knownTypes, src.queries, "the sync reads every supported data type")
		assert.Equal(t, 15*time.Second, src.client.Timeout)
		assert.Equal(t, "https://vulnerability.sysdig.example.com", src.vulnClient.baseURL)
		assert.Equal(t, "my-vulnerability-token", src.vulnClient.bearerToken)
		assert.Equal(t, 15*time.Second, src.vulnClient.httpClient.Timeout)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/sysdig/webhook", webhook.Path)
	})

	webhookErrors := map[string]struct {
		envVars     map[string]string
		expectedMsg string
	}{
		"missing SYSDIG_BASE_URL": {
			envVars:     map[string]string{"SYSDIG_BEARER_TOKEN": "my-vulnerability-token"},
			expectedMsg: "sysdig source: missing environment variable: SYSDIG_BASE_URL",
		},
		"missing SYSDIG_BEARER_TOKEN": {
			envVars:     map[string]string{"SYSDIG_BASE_URL": "https://vulnerability.sysdig.example.com"},
			expectedMsg: "sysdig source: missing environment variable: SYSDIG_BEARER_TOKEN",
		},
		"missing both": {
			expectedMsg: "sysdig source: missing environment variable: SYSDIG_BASE_URL",
		},
	}
	for name, tc := range webhookErrors {
		t.Run("webhook "+name, func(t *testing.T) {
			vars := map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token"}
			for key, value := range tc.envVars {
				vars[key] = value
			}
			setSysdigEnv(t, vars)

			src, err := NewSourceFromEnv()
			require.NoError(t, err, "the vulnerability api is checked only when the webhook is requested")

			_, err = src.GetWebhook(t.Context(), nil, nil)
			require.ErrorIs(t, err, ErrSysdigSource)
			require.ErrorIs(t, err, ErrMissingEnvVariable)
			assert.EqualError(t, err, tc.expectedMsg, "no fallback to SYSDIG_URL or SYSDIG_API_TOKEN")
		})
	}

	invalid := map[string]struct {
		envVars     map[string]string
		expectedErr error
		expectedMsg string
	}{
		"missing variables": {
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "sysdig source: missing environment variable: SYSDIG_URL",
		},
		"missing token": {
			envVars:     map[string]string{"SYSDIG_URL": "https://sysdig.example.com"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "sysdig source: missing environment variable: SYSDIG_API_TOKEN",
		},
		"invalid page size": {
			envVars:     map[string]string{"SYSDIG_URL": "https://sysdig.example.com", "SYSDIG_API_TOKEN": "my-api-token", "SYSDIG_PAGE_SIZE": "2000"},
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: "sysdig source: invalid environment value: SYSDIG_PAGE_SIZE must be between 1 and 1000, got 2000",
		},
	}
	for name, tc := range invalid {
		t.Run(name, func(t *testing.T) {
			setSysdigEnv(t, tc.envVars)

			src, err := NewSourceFromEnv()
			require.ErrorIs(t, err, ErrSysdigSource)
			require.ErrorIs(t, err, tc.expectedErr)
			assert.EqualError(t, err, tc.expectedMsg)
			assert.Nil(t, src)
		})
	}
}
