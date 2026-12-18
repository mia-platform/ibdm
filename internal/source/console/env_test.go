// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source/console/service"
)

// consoleEnvNames are the variables settingsFromEnv reads.
var consoleEnvNames = []string{
	"CONSOLE_ENDPOINT",
	"CONSOLE_AUTH_ENDPOINT",
	"CONSOLE_CLIENT_ID",
	"CONSOLE_CLIENT_SECRET",
	"CONSOLE_WEBHOOK_PATH",
	"CONSOLE_WEBHOOK_SECRET",
}

// Messages of the errors NewSourceFromEnv returns.
const (
	missingEndpointEnvMessage    = `source creation error: console: required environment variable "CONSOLE_ENDPOINT" is not set`
	emptyEndpointEnvMessage      = "source creation error: console: CONSOLE_ENDPOINT is required"
	missingSecretEnvMessage      = "source creation error: console: CONSOLE_CLIENT_SECRET is required when CONSOLE_CLIENT_ID is set"
	missingClientIDEnvMessage    = "source creation error: console: CONSOLE_CLIENT_ID is required when CONSOLE_CLIENT_SECRET is set"
	invalidWebhookPathEnvMessage = "source creation error: console source configuration not valid: CONSOLE_WEBHOOK_PATH must start with '/'"
)

// setConsoleEnv removes the variables settingsFromEnv reads, then sets vars, so that variables set
// outside the test do not change its result. The variables are removed rather than emptied, so
// that each case sets exactly the variables it lists; t.Setenv restores them when the test ends.
func setConsoleEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range consoleEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

// withoutMissingSecret returns cfg without the error GetWebhook returns when no webhook secret is
// configured, so that settings can be compared with ==.
func withoutMissingSecret(cfg sourceSettings) sourceSettings {
	cfg.Webhook.missingSecret = nil
	return cfg
}

func TestSettingsFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	defaultWebhook := webhookSettings{WebhookPath: "/console/webhook"}
	noneAPI := service.Settings{Endpoint: testEndpoint, AuthEndpoint: testAuthEndpoint}

	testCases := map[string]struct {
		envVars          map[string]string
		expectedSettings sourceSettings
	}{
		"endpoint only": {
			envVars:          map[string]string{"CONSOLE_ENDPOINT": testEndpoint},
			expectedSettings: sourceSettings{API: noneAPI, Webhook: defaultWebhook},
		},
		"client credentials": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":      testEndpoint,
				"CONSOLE_CLIENT_ID":     testClientID,
				"CONSOLE_CLIENT_SECRET": testClientSecret,
			},
			expectedSettings: sourceSettings{
				API: service.Settings{
					Endpoint:     testEndpoint,
					AuthEndpoint: testAuthEndpoint,
					ClientID:     testClientID,
					ClientSecret: testClientSecret,
				},
				Webhook: defaultWebhook,
			},
		},
		"every variable set": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":       "https://console.example.com/api/",
				"CONSOLE_AUTH_ENDPOINT":  "https://auth.example.com/oauth/token",
				"CONSOLE_CLIENT_ID":      testClientID,
				"CONSOLE_CLIENT_SECRET":  testClientSecret,
				"CONSOLE_WEBHOOK_PATH":   "/webhook/custom",
				"CONSOLE_WEBHOOK_SECRET": testWebhookSecret,
			},
			expectedSettings: sourceSettings{
				API: service.Settings{
					Endpoint:     testEndpoint,
					AuthEndpoint: "https://auth.example.com/oauth/token",
					ClientID:     testClientID,
					ClientSecret: testClientSecret,
				},
				Webhook: webhookSettings{WebhookPath: "/webhook/custom", WebhookSecret: testWebhookSecret},
			},
		},
		"an empty webhook path uses the default": {
			envVars:          map[string]string{"CONSOLE_ENDPOINT": testEndpoint, "CONSOLE_WEBHOOK_PATH": ""},
			expectedSettings: sourceSettings{API: noneAPI, Webhook: defaultWebhook},
		},
		"empty credentials are not set": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":      testEndpoint,
				"CONSOLE_CLIENT_ID":     "",
				"CONSOLE_CLIENT_SECRET": "",
			},
			expectedSettings: sourceSettings{API: noneAPI, Webhook: defaultWebhook},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setConsoleEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			require.NoError(t, err)
			assert.Equal(t, ErrWebhookSecretMissing, cfg.Webhook.missingSecretError(), "the env path keeps the bare sentinel")
			assert.Equal(t, tc.expectedSettings, withoutMissingSecret(cfg))
		})
	}
}

func TestNewSourceFromEnvErrors(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars     map[string]string
		expectedMsg string
	}{
		"nothing set": {
			expectedMsg: missingEndpointEnvMessage,
		},
		"empty endpoint": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": ""},
			expectedMsg: emptyEndpointEnvMessage,
		},
		"client id without client secret": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": testEndpoint, "CONSOLE_CLIENT_ID": testClientID},
			expectedMsg: missingSecretEnvMessage,
		},
		"client secret without client id": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": testEndpoint, "CONSOLE_CLIENT_SECRET": testClientSecret},
			expectedMsg: missingClientIDEnvMessage,
		},
		"webhook path without a slash": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": testEndpoint, "CONSOLE_WEBHOOK_PATH": "console/webhook"},
			expectedMsg: invalidWebhookPathEnvMessage,
		},
		"the webhook path is checked before the endpoint": {
			envVars:     map[string]string{"CONSOLE_WEBHOOK_PATH": "console/webhook"},
			expectedMsg: invalidWebhookPathEnvMessage,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setConsoleEnv(t, tc.envVars)

			src, err := NewSourceFromEnv()
			require.ErrorIs(t, err, ErrSourceCreation)
			assert.EqualError(t, err, tc.expectedMsg)
			assert.NotContains(t, err.Error(), testClientSecret)
			assert.Nil(t, src)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("without a webhook secret", func(t *testing.T) {
		setConsoleEnv(t, map[string]string{"CONSOLE_ENDPOINT": testEndpoint})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, src)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrWebhookSecretMissing)
		assert.EqualError(t, err, "webhook secret not configured")
	})

	t.Run("with a webhook secret", func(t *testing.T) {
		setConsoleEnv(t, map[string]string{
			"CONSOLE_ENDPOINT":       testEndpoint,
			"CONSOLE_WEBHOOK_PATH":   "/webhook/custom",
			"CONSOLE_WEBHOOK_SECRET": testWebhookSecret,
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/webhook/custom", webhook.Path)
	})
}

// TestDocumentMatchesEnv checks that a document holding the values of the variables gives the
// source the same settings, for each authentication method, except for the HTTP timeout: no
// variable sets it, so the source built from the environment has none, and the one built from a
// document has the default.
func TestDocumentMatchesEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars  map[string]string
		document string
	}{
		"client-credentials": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":       "https://console.example.com/api/",
				"CONSOLE_AUTH_ENDPOINT":  "https://auth.example.com/oauth/token",
				"CONSOLE_CLIENT_ID":      testClientID,
				"CONSOLE_CLIENT_SECRET":  testClientSecret,
				"CONSOLE_WEBHOOK_PATH":   "/webhook/custom",
				"CONSOLE_WEBHOOK_SECRET": testWebhookSecret,
			},
			document: `{
				"connection": {
					"authMethod": "client-credentials",
					"parameters": {
						"endpoint": "https://console.example.com/api/",
						"auth-endpoint": "https://auth.example.com/oauth/token",
						"client-id": "my-client"
					},
					"secrets": {"client-secret": "` + testClientSecret + `"}
				},
				"webhook": {"path": "/webhook/custom", "secret": "` + testWebhookSecret + `"}
			}`,
		},
		"client-credentials with the default auth endpoint": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":      testEndpoint,
				"CONSOLE_CLIENT_ID":     testClientID,
				"CONSOLE_CLIENT_SECRET": testClientSecret,
			},
			document: clientCredentialsDocument("", ""),
		},
		"none": {
			envVars:  map[string]string{"CONSOLE_ENDPOINT": testEndpoint},
			document: `{"connection": {"authMethod": "none", "parameters": {"endpoint": "` + testEndpoint + `"}}}`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setConsoleEnv(t, tc.envVars)
			fromEnv, err := settingsFromEnv()
			require.NoError(t, err)

			fromDocument := decodeConfig(t, tc.document).resolve()
			assert.Zero(t, fromEnv.API.HTTPTimeout, "requests built from the environment have no timeout")
			assert.Equal(t, DefaultHTTPTimeout, fromDocument.API.HTTPTimeout)

			fromDocument.API.HTTPTimeout = 0
			assert.Equal(t, withoutMissingSecret(fromEnv), fromDocument)
		})
	}
}
