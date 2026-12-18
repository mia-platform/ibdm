// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nexusEnvNames are the variables settingsFromEnv reads.
var nexusEnvNames = []string{
	"NEXUS_URL_SCHEMA",
	"NEXUS_URL_HOST",
	"NEXUS_TOKEN_NAME",
	"NEXUS_TOKEN_PASSCODE",
	"NEXUS_HTTP_TIMEOUT",
	"NEXUS_SPECIFIC_REPOSITORY",
	"NEXUS_WEBHOOK_SECRET",
	"NEXUS_WEBHOOK_PATH",
}

// setNexusEnv removes the variables settingsFromEnv reads, then sets vars, so that variables set
// outside the test do not change its result. The variables are removed rather than emptied, so
// that each case sets exactly the variables it lists; t.Setenv restores them when the test ends.
func setNexusEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range nexusEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

// requiredNexusEnv returns the variables that must be set, with vars added to them.
func requiredNexusEnv(vars map[string]string) map[string]string {
	all := map[string]string{
		"NEXUS_URL_SCHEMA":     "https",
		"NEXUS_URL_HOST":       "nexus.example.com",
		"NEXUS_TOKEN_NAME":     "my-token-name",
		"NEXUS_TOKEN_PASSCODE": "my-token-passcode",
	}
	for name, value := range vars {
		all[name] = value
	}
	return all
}

func TestSettingsFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	defaultAPI := apiSettings{
		URLSchema:     "https",
		URLHost:       "nexus.example.com",
		TokenName:     "my-token-name",
		TokenPasscode: "my-token-passcode",
		HTTPTimeout:   30 * time.Second,
	}
	defaultWebhook := webhookSettings{WebhookPath: "/nexus/webhook", secretName: "NEXUS_WEBHOOK_SECRET"}

	testCases := map[string]struct {
		envVars          map[string]string
		expectedErr      error
		expectedMsg      string
		expectedSettings sourceSettings
	}{
		"required variables use the defaults": {
			envVars:          requiredNexusEnv(nil),
			expectedSettings: sourceSettings{API: defaultAPI, Webhook: defaultWebhook},
		},
		"every variable set": {
			envVars: requiredNexusEnv(map[string]string{
				"NEXUS_URL_SCHEMA":          "http",
				"NEXUS_URL_HOST":            "nexus.example.com:8081",
				"NEXUS_HTTP_TIMEOUT":        "10s",
				"NEXUS_SPECIFIC_REPOSITORY": "docker-hosted",
				"NEXUS_WEBHOOK_SECRET":      "my-webhook-secret",
				"NEXUS_WEBHOOK_PATH":        "/webhook/custom",
			}),
			expectedSettings: sourceSettings{
				API: apiSettings{
					URLSchema:          "http",
					URLHost:            "nexus.example.com:8081",
					TokenName:          "my-token-name",
					TokenPasscode:      "my-token-passcode",
					HTTPTimeout:        10 * time.Second,
					SpecificRepository: "docker-hosted",
				},
				Webhook: webhookSettings{WebhookSecret: "my-webhook-secret", WebhookPath: "/webhook/custom", secretName: "NEXUS_WEBHOOK_SECRET"},
			},
		},
		"host with a path is accepted": {
			envVars:          requiredNexusEnv(map[string]string{"NEXUS_URL_HOST": "nexus.example.com/nexus"}),
			expectedSettings: sourceSettings{API: apiSettings{URLSchema: "https", URLHost: "nexus.example.com/nexus", TokenName: "my-token-name", TokenPasscode: "my-token-passcode", HTTPTimeout: 30 * time.Second}, Webhook: defaultWebhook},
		},
		"any scheme is accepted": {
			envVars:          requiredNexusEnv(map[string]string{"NEXUS_URL_SCHEMA": "ftp"}),
			expectedSettings: sourceSettings{API: apiSettings{URLSchema: "ftp", URLHost: "nexus.example.com", TokenName: "my-token-name", TokenPasscode: "my-token-passcode", HTTPTimeout: 30 * time.Second}, Webhook: defaultWebhook},
		},
		"webhook path without leading slash is accepted": {
			envVars:          requiredNexusEnv(map[string]string{"NEXUS_WEBHOOK_PATH": "nexus/webhook"}),
			expectedSettings: sourceSettings{API: defaultAPI, Webhook: webhookSettings{WebhookPath: "nexus/webhook", secretName: "NEXUS_WEBHOOK_SECRET"}},
		},
		"zero http timeout is accepted": {
			envVars:          requiredNexusEnv(map[string]string{"NEXUS_HTTP_TIMEOUT": "0s"}),
			expectedSettings: sourceSettings{API: apiSettings{URLSchema: "https", URLHost: "nexus.example.com", TokenName: "my-token-name", TokenPasscode: "my-token-passcode"}, Webhook: defaultWebhook},
		},
		"nothing set returns every missing variable": {
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: NEXUS_URL_SCHEMA, NEXUS_URL_HOST, NEXUS_TOKEN_NAME, NEXUS_TOKEN_PASSCODE",
		},
		"missing NEXUS_URL_SCHEMA": {
			envVars:     map[string]string{"NEXUS_URL_HOST": "nexus.example.com", "NEXUS_TOKEN_NAME": "my-token-name", "NEXUS_TOKEN_PASSCODE": "my-token-passcode"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: NEXUS_URL_SCHEMA",
		},
		"missing NEXUS_URL_HOST": {
			envVars:     map[string]string{"NEXUS_URL_SCHEMA": "https", "NEXUS_TOKEN_NAME": "my-token-name", "NEXUS_TOKEN_PASSCODE": "my-token-passcode"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: NEXUS_URL_HOST",
		},
		"missing NEXUS_TOKEN_NAME": {
			envVars:     map[string]string{"NEXUS_URL_SCHEMA": "https", "NEXUS_URL_HOST": "nexus.example.com", "NEXUS_TOKEN_PASSCODE": "my-token-passcode"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: NEXUS_TOKEN_NAME",
		},
		"empty NEXUS_TOKEN_PASSCODE": {
			envVars:     requiredNexusEnv(map[string]string{"NEXUS_TOKEN_PASSCODE": ""}),
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: NEXUS_TOKEN_PASSCODE",
		},
		"unparsable timeout returns error": {
			envVars:     requiredNexusEnv(map[string]string{"NEXUS_HTTP_TIMEOUT": "soon"}),
			expectedMsg: `env: parse error on field "HTTPTimeout" of type "time.Duration": unable to parse duration: time: invalid duration "soon"`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setNexusEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			if tc.expectedMsg != "" {
				require.Error(t, err)
				if tc.expectedErr != nil {
					require.ErrorIs(t, err, tc.expectedErr)
				}
				assert.EqualError(t, err, tc.expectedMsg)
				assert.NotContains(t, err.Error(), "my-token-passcode")
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.expectedSettings, cfg)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("valid configuration", func(t *testing.T) {
		setNexusEnv(t, requiredNexusEnv(map[string]string{
			"NEXUS_URL_HOST":     "nexus.example.com/nexus",
			"NEXUS_HTTP_TIMEOUT": "15s",
		}))

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, "https://nexus.example.com/nexus", src.client.baseURL.String(), "a path in NEXUS_URL_HOST is kept")
		assert.Equal(t, 15*time.Second, src.client.httpClient.Timeout)
		assert.Equal(t, "nexus.example.com/nexus", src.api.URLHost)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/nexus/webhook", webhook.Path)

		headers := http.Header{}
		headers.Set(nexusSignatureHeader, "anysignature")
		err = webhook.Handler(t.Context(), headers, []byte(`{}`))
		require.ErrorIs(t, err, ErrNexusSource)
		assert.EqualError(t, err, "nexus source: received X-Nexus-Webhook-Signature but NEXUS_WEBHOOK_SECRET is not configured")
	})

	invalid := map[string]struct {
		envVars     map[string]string
		expectedErr error
		expectedMsg string
	}{
		"missing variables": {
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "nexus source: missing environment variable: NEXUS_URL_SCHEMA, NEXUS_URL_HOST, NEXUS_TOKEN_NAME, NEXUS_TOKEN_PASSCODE",
		},
		"missing passcode": {
			envVars:     map[string]string{"NEXUS_URL_SCHEMA": "https", "NEXUS_URL_HOST": "nexus.example.com", "NEXUS_TOKEN_NAME": "my-token-name"},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "nexus source: missing environment variable: NEXUS_TOKEN_PASSCODE",
		},
		"invalid scheme": {
			envVars:     requiredNexusEnv(map[string]string{"NEXUS_URL_SCHEMA": "ht tp"}),
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: `nexus source: invalid environment value: invalid NEXUS_URL_SCHEMA or NEXUS_URL_HOST: parse "ht tp://nexus.example.com": first path segment in URL cannot contain colon`,
		},
	}
	for name, tc := range invalid {
		t.Run(name, func(t *testing.T) {
			setNexusEnv(t, tc.envVars)

			src, err := NewSourceFromEnv()
			require.ErrorIs(t, err, ErrNexusSource)
			require.ErrorIs(t, err, tc.expectedErr)
			assert.EqualError(t, err, tc.expectedMsg)
			assert.Nil(t, src)
		})
	}
}
