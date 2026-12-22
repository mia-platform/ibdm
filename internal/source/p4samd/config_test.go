// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requiredEnv returns the smallest valid environment, with overrides applied.
func requiredEnv(overrides map[string]string) map[string]string {
	env := map[string]string{
		"P4SAMD_URL":           "https://p4samd.example.com",
		"P4SAMD_CLIENT_ID":     "test-client",
		"P4SAMD_CLIENT_SECRET": "test-secret",
	}
	for key, value := range overrides {
		env[key] = value
	}
	return env
}

func TestLoadConfigFromEnv(t *testing.T) {
	testCases := map[string]struct {
		env      map[string]string
		expected config
	}{
		"defaults": {
			expected: config{
				URL:             "https://p4samd.example.com",
				PublicURL:       "https://p4samd.example.com",
				ClientID:        "test-client",
				ClientSecret:    "test-secret",
				ProjectIDs:      []string{},
				TestScope:       testScopeLinked,
				HTTPTimeout:     30 * time.Second,
				MaxConcurrency:  4,
				WebhookPath:     "/p4samd/webhook",
				WebhookDebounce: 2 * time.Second,
			},
		},
		"every variable, normalised": {
			env: map[string]string{
				"P4SAMD_URL":              " http://p4samd:8080/base/ ",
				"P4SAMD_PUBLIC_URL":       "https://public.example.com/",
				"P4SAMD_PROJECT_IDS":      " 000000A1-0000-4000-8000-000000000000 ,, 000000a1-0000-4000-8000-000000000000,000000a2-0000-4000-8000-000000000000",
				"P4SAMD_TEST_SCOPE":       " ALL",
				"P4SAMD_HTTP_TIMEOUT":     "5s",
				"P4SAMD_MAX_CONCURRENCY":  "1",
				"P4SAMD_WEBHOOK_SECRET":   " " + webhookTestSecret + " ",
				"P4SAMD_WEBHOOK_PATH":     "/hooks/p4samd",
				"P4SAMD_WEBHOOK_DEBOUNCE": "0s",
			},
			expected: config{
				URL:            "http://p4samd:8080/base",
				PublicURL:      "https://public.example.com",
				ClientID:       "test-client",
				ClientSecret:   "test-secret",
				ProjectIDs:     []string{cardioID, glucoseID},
				TestScope:      testScopeAll,
				HTTPTimeout:    5 * time.Second,
				MaxConcurrency: 1,
				WebhookSecret:  webhookTestSecret,
				WebhookPath:    "/hooks/p4samd",
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			for key, value := range requiredEnv(test.env) {
				t.Setenv(key, value)
			}

			cfg, err := loadConfigFromEnv()
			require.NoError(t, err)
			assert.Equal(t, test.expected, cfg)
		})
	}
}

func TestNewSource(t *testing.T) {
	t.Run("a valid configuration", func(t *testing.T) {
		for key, value := range requiredEnv(nil) {
			t.Setenv(key, value)
		}

		s, err := NewSource()
		require.NoError(t, err)
		assert.NotNil(t, s.client)
	})

	testCases := map[string]struct {
		env      map[string]string
		expected error
		message  string
	}{
		"the missing variables are named together": {
			env:      map[string]string{"P4SAMD_URL": "", "P4SAMD_CLIENT_ID": "", "P4SAMD_CLIENT_SECRET": ""},
			expected: ErrMissingEnvVariable,
			message:  "P4SAMD_URL, P4SAMD_CLIENT_ID, P4SAMD_CLIENT_SECRET",
		},
		"a URL that does not parse": {
			env: map[string]string{"P4SAMD_URL": "https://hidden\x7f"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_URL",
		},
		"a relative URL": {
			env: map[string]string{"P4SAMD_URL": "hidden.example.com"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_URL",
		},
		"a URL with a password": {
			env: map[string]string{"P4SAMD_URL": "https://user:hidden@p4samd.example.com"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_URL",
		},
		"a public URL with a query": {
			env: map[string]string{"P4SAMD_PUBLIC_URL": "https://p4samd.example.com?hidden=1"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_PUBLIC_URL",
		},
		"an unknown test scope": {
			env: map[string]string{"P4SAMD_TEST_SCOPE": "some"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_TEST_SCOPE",
		},
		"a timeout of zero": {
			env: map[string]string{"P4SAMD_HTTP_TIMEOUT": "0s"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_HTTP_TIMEOUT",
		},
		"no concurrency": {
			env: map[string]string{"P4SAMD_MAX_CONCURRENCY": "0"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_MAX_CONCURRENCY",
		},
		"a product id that is not a UUID": {
			env: map[string]string{"P4SAMD_PROJECT_IDS": "cardio"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_PROJECT_IDS",
		},
		"a webhook secret without the prefix": {
			env: map[string]string{"P4SAMD_WEBHOOK_SECRET": "aGlkZGVu"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_WEBHOOK_SECRET",
		},
		"a webhook secret that is not base64": {
			env: map[string]string{"P4SAMD_WEBHOOK_SECRET": "whsec_hidden!"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_WEBHOOK_SECRET",
		},
		"a negative webhook debounce": {
			env: map[string]string{"P4SAMD_WEBHOOK_DEBOUNCE": "-1s"}, expected: ErrInvalidEnvVariable, message: "P4SAMD_WEBHOOK_DEBOUNCE",
		},
		"a value of the wrong type": {
			env: map[string]string{"P4SAMD_MAX_CONCURRENCY": "many"}, message: "MaxConcurrency",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			for key, value := range requiredEnv(test.env) {
				t.Setenv(key, value)
			}

			_, err := NewSource()
			require.ErrorIs(t, err, ErrP4SaMDSource)
			if test.expected != nil {
				require.ErrorIs(t, err, test.expected)
			}
			require.ErrorContains(t, err, test.message)
			assert.NotContains(t, err.Error(), "hidden")
		})
	}
}
