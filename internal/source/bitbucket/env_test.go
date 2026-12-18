// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bitbucketEnvNames are the variables settingsFromEnv reads.
var bitbucketEnvNames = []string{
	"BITBUCKET_URL",
	"BITBUCKET_ACCESS_TOKEN",
	"BITBUCKET_API_USERNAME",
	"BITBUCKET_API_TOKEN",
	"BITBUCKET_HTTP_TIMEOUT",
	"BITBUCKET_WORKSPACE",
	"BITBUCKET_WEBHOOK_SECRET",
	"BITBUCKET_WEBHOOK_PATH",
}

// Messages of the errors settingsFromEnv returns when the authentication variables do not select
// exactly one method.
const (
	noMethodEnvMessage       = "missing environment variable: one of BITBUCKET_ACCESS_TOKEN or BITBUCKET_API_USERNAME/BITBUCKET_API_TOKEN must be set"
	bothMethodsEnvMessage    = "invalid environment value: BITBUCKET_ACCESS_TOKEN and BITBUCKET_API_USERNAME/BITBUCKET_API_TOKEN are mutually exclusive"
	partialBasicEnvMessage   = "missing environment variable: BITBUCKET_API_USERNAME and BITBUCKET_API_TOKEN must both be set for basic auth"
	missingSecretEnvMessage  = "missing environment variable: BITBUCKET_WEBHOOK_SECRET"
	unparsableTimeoutMessage = `env: parse error on field "HTTPTimeout" of type "time.Duration": unable to parse duration: time: invalid duration "soon"`
)

// setBitbucketEnv removes the variables settingsFromEnv reads, then sets vars, so that variables
// set outside the test do not change its result. The variables are removed rather than emptied,
// so that each case sets exactly the variables it lists; t.Setenv restores them when the test
// ends.
func setBitbucketEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range bitbucketEnvNames {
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
	withAPI := func(change func(*apiSettings)) apiSettings {
		api := defaultAPISettings()
		change(&api)
		return api
	}
	defaultWebhook := webhookSettings{WebhookPath: "/bitbucket/webhook"}
	accessToken := map[string]string{"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue}

	testCases := map[string]struct {
		envVars          map[string]string
		expectedSettings sourceSettings
	}{
		"access token uses the defaults": {
			envVars:          accessToken,
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"username and api token": {
			envVars: map[string]string{"BITBUCKET_API_USERNAME": testUsername, "BITBUCKET_API_TOKEN": testAPITokenValue},
			expectedSettings: sourceSettings{
				API: withAPI(func(api *apiSettings) {
					api.AccessToken = ""
					api.APIUsername = testUsername
					api.APIToken = testAPITokenValue
				}),
				Webhook: defaultWebhook,
			},
		},
		"every variable set": {
			envVars: map[string]string{
				"BITBUCKET_URL":            "https://bitbucket.example.com",
				"BITBUCKET_ACCESS_TOKEN":   testAccessTokenValue,
				"BITBUCKET_HTTP_TIMEOUT":   "15s",
				"BITBUCKET_WORKSPACE":      testWorkspace,
				"BITBUCKET_WEBHOOK_SECRET": testWebhookSecret,
				"BITBUCKET_WEBHOOK_PATH":   "/webhook/custom",
			},
			expectedSettings: sourceSettings{
				API: apiSettings{
					URL:         "https://bitbucket.example.com",
					AccessToken: testAccessTokenValue,
					HTTPTimeout: 15 * time.Second,
					Workspace:   testWorkspace,
				},
				Webhook: webhookSettings{WebhookPath: "/webhook/custom", WebhookSecret: testWebhookSecret},
			},
		},
		"empty variables with a default use it": {
			envVars: map[string]string{
				"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue,
				"BITBUCKET_URL":          "",
				"BITBUCKET_HTTP_TIMEOUT": "",
				"BITBUCKET_WEBHOOK_PATH": "",
			},
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"empty username and api token are not set": {
			envVars: map[string]string{
				"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue,
				"BITBUCKET_API_USERNAME": "",
				"BITBUCKET_API_TOKEN":    "",
			},
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"url is used as it is": {
			envVars: map[string]string{
				"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue,
				"BITBUCKET_URL":          "https://someone@bitbucket.example.com/2.0/",
			},
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *apiSettings) { api.URL = "https://someone@bitbucket.example.com/2.0/" }),
				Webhook: defaultWebhook,
			},
		},
		"zero http timeout is accepted": {
			envVars: map[string]string{"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue, "BITBUCKET_HTTP_TIMEOUT": "0s"},
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *apiSettings) { api.HTTPTimeout = 0 }),
				Webhook: defaultWebhook,
			},
		},
		"webhook path is not checked": {
			envVars: map[string]string{"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue, "BITBUCKET_WEBHOOK_PATH": "bitbucket/webhook"},
			expectedSettings: sourceSettings{
				API:     defaultAPISettings(),
				Webhook: webhookSettings{WebhookPath: "bitbucket/webhook"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setBitbucketEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			require.NoError(t, err)
			require.ErrorIs(t, cfg.Webhook.missingSecretError(), ErrMissingEnvVariable)
			assert.EqualError(t, cfg.Webhook.missingSecretError(), missingSecretEnvMessage)
			assert.Equal(t, tc.expectedSettings, withoutMissingSecret(cfg))
		})
	}
}

func TestSettingsFromEnvErrors(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars     map[string]string
		expectedErr error
		expectedMsg string
	}{
		"nothing set": {
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: noMethodEnvMessage,
		},
		"empty access token": {
			envVars:     map[string]string{"BITBUCKET_ACCESS_TOKEN": ""},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: noMethodEnvMessage,
		},
		"both methods": {
			envVars: map[string]string{
				"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue,
				"BITBUCKET_API_USERNAME": testUsername,
				"BITBUCKET_API_TOKEN":    testAPITokenValue,
			},
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: bothMethodsEnvMessage,
		},
		"access token and username": {
			envVars:     map[string]string{"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue, "BITBUCKET_API_USERNAME": testUsername},
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: bothMethodsEnvMessage,
		},
		"username without api token": {
			envVars:     map[string]string{"BITBUCKET_API_USERNAME": testUsername},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: partialBasicEnvMessage,
		},
		"api token without username": {
			envVars:     map[string]string{"BITBUCKET_API_TOKEN": testAPITokenValue},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: partialBasicEnvMessage,
		},
		"unparsable timeout": {
			envVars:     map[string]string{"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue, "BITBUCKET_HTTP_TIMEOUT": "soon"},
			expectedMsg: unparsableTimeoutMessage,
		},
		"unparsable timeout is reported before the authentication": {
			envVars:     map[string]string{"BITBUCKET_HTTP_TIMEOUT": "soon"},
			expectedMsg: unparsableTimeoutMessage,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setBitbucketEnv(t, tc.envVars)

			_, err := settingsFromEnv()
			require.Error(t, err)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
			}
			assert.EqualError(t, err, tc.expectedMsg)
			assert.NotContains(t, err.Error(), testAccessTokenValue)
			assert.NotContains(t, err.Error(), testAPITokenValue)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("valid configuration", func(t *testing.T) {
		setBitbucketEnv(t, map[string]string{
			"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue,
			"BITBUCKET_WORKSPACE":    testWorkspace,
			"BITBUCKET_HTTP_TIMEOUT": "15s",
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, "https://api.bitbucket.org", src.client.baseURL)
		assert.Equal(t, testAccessTokenValue, src.client.accessToken)
		assert.Equal(t, 15*time.Second, src.client.httpClient.Timeout)
		assert.Equal(t, testWorkspace, src.workspace)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrBitbucketSource)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		assert.EqualError(t, err, "bitbucket source: "+missingSecretEnvMessage)
	})

	t.Run("webhook secret set", func(t *testing.T) {
		setBitbucketEnv(t, map[string]string{
			"BITBUCKET_API_USERNAME":   testUsername,
			"BITBUCKET_API_TOKEN":      testAPITokenValue,
			"BITBUCKET_WEBHOOK_SECRET": testWebhookSecret,
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		assert.Equal(t, testUsername, src.client.apiUsername)
		assert.Equal(t, testAPITokenValue, src.client.apiToken)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/bitbucket/webhook", webhook.Path)
	})

	t.Run("no authentication", func(t *testing.T) {
		setBitbucketEnv(t, nil)

		src, err := NewSourceFromEnv()
		require.ErrorIs(t, err, ErrBitbucketSource)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		assert.EqualError(t, err, "bitbucket source: "+noMethodEnvMessage)
		assert.Nil(t, src)
	})

	t.Run("both methods", func(t *testing.T) {
		setBitbucketEnv(t, map[string]string{
			"BITBUCKET_ACCESS_TOKEN": testAccessTokenValue,
			"BITBUCKET_API_TOKEN":    testAPITokenValue,
		})

		src, err := NewSourceFromEnv()
		require.ErrorIs(t, err, ErrBitbucketSource)
		require.ErrorIs(t, err, ErrInvalidEnvVariable)
		assert.EqualError(t, err, "bitbucket source: "+bothMethodsEnvMessage)
		assert.Nil(t, src)
	})
}

// TestDocumentMatchesEnv checks that a document holding the values of the variables gives the
// source the same settings, for each authentication method.
func TestDocumentMatchesEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars  map[string]string
		document string
	}{
		"access-token": {
			envVars: map[string]string{
				"BITBUCKET_URL":            "https://bitbucket.example.com",
				"BITBUCKET_ACCESS_TOKEN":   testAccessTokenValue,
				"BITBUCKET_HTTP_TIMEOUT":   "15s",
				"BITBUCKET_WORKSPACE":      testWorkspace,
				"BITBUCKET_WEBHOOK_SECRET": testWebhookSecret,
				"BITBUCKET_WEBHOOK_PATH":   "/webhook/custom",
			},
			document: `{
				"connection": {
					"authMethod": "access-token",
					"parameters": {"api-url": "https://bitbucket.example.com"},
					"secrets": {"access-token": "` + testAccessTokenValue + `"}
				},
				"workspace": "my-workspace",
				"httpTimeout": "15s",
				"webhook": {"path": "/webhook/custom", "secret": "` + testWebhookSecret + `"}
			}`,
		},
		"api-token": {
			envVars: map[string]string{
				"BITBUCKET_API_USERNAME": testUsername,
				"BITBUCKET_API_TOKEN":    testAPITokenValue,
			},
			document: `{
				"connection": {
					"authMethod": "api-token",
					"parameters": {"username": "my-user"},
					"secrets": {"api-token": "` + testAPITokenValue + `"}
				}
			}`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setBitbucketEnv(t, tc.envVars)
			fromEnv, err := settingsFromEnv()
			require.NoError(t, err)

			assert.Equal(t, withoutMissingSecret(fromEnv), decodeConfig(t, tc.document).resolve())
		})
	}
}
