// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package service

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// consoleEnvNames are the variables SettingsFromEnv reads.
var consoleEnvNames = []string{
	"CONSOLE_ENDPOINT",
	"CONSOLE_AUTH_ENDPOINT",
	"CONSOLE_CLIENT_ID",
	"CONSOLE_CLIENT_SECRET",
}

// setConsoleEnv removes the variables SettingsFromEnv reads, then sets vars, so that variables
// set outside the test do not change its result. The variables are removed rather than emptied:
// an empty CONSOLE_ENDPOINT gives a different error than a missing one. t.Setenv restores them
// when the test ends.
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

func TestSettingsFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars          map[string]string
		expectedSettings Settings
	}{
		"endpoint only": {
			envVars: map[string]string{"CONSOLE_ENDPOINT": "https://console.example.com/api"},
			expectedSettings: Settings{
				Endpoint:     "https://console.example.com/api",
				AuthEndpoint: "https://console.example.com/api/m2m/oauth/token",
			},
		},
		"trailing slashes are trimmed before the token endpoint is derived": {
			envVars: map[string]string{"CONSOLE_ENDPOINT": "https://console.example.com/api//"},
			expectedSettings: Settings{
				Endpoint:     "https://console.example.com/api",
				AuthEndpoint: "https://console.example.com/api/m2m/oauth/token",
			},
		},
		"client credentials": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":      "https://console.example.com/api",
				"CONSOLE_CLIENT_ID":     "my-client",
				"CONSOLE_CLIENT_SECRET": "my-client-secret",
			},
			expectedSettings: Settings{
				Endpoint:     "https://console.example.com/api",
				AuthEndpoint: "https://console.example.com/api/m2m/oauth/token",
				ClientID:     "my-client",
				ClientSecret: "my-client-secret",
			},
		},
		"every variable set": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":      "https://console.example.com/api",
				"CONSOLE_AUTH_ENDPOINT": "https://auth.example.com/oauth/token/",
				"CONSOLE_CLIENT_ID":     "my-client",
				"CONSOLE_CLIENT_SECRET": "my-client-secret",
			},
			expectedSettings: Settings{
				Endpoint:     "https://console.example.com/api",
				AuthEndpoint: "https://auth.example.com/oauth/token/",
				ClientID:     "my-client",
				ClientSecret: "my-client-secret",
			},
		},
		"empty credentials are not set": {
			envVars: map[string]string{
				"CONSOLE_ENDPOINT":      "https://console.example.com/api",
				"CONSOLE_AUTH_ENDPOINT": "",
				"CONSOLE_CLIENT_ID":     "",
				"CONSOLE_CLIENT_SECRET": "",
			},
			expectedSettings: Settings{
				Endpoint:     "https://console.example.com/api",
				AuthEndpoint: "https://console.example.com/api/m2m/oauth/token",
			},
		},
		"endpoint is used as written": {
			envVars: map[string]string{"CONSOLE_ENDPOINT": "ftp://someone@console.example.com?a=b"},
			expectedSettings: Settings{
				Endpoint:     "ftp://someone@console.example.com?a=b",
				AuthEndpoint: "ftp://someone@console.example.com?a=b/m2m/oauth/token",
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setConsoleEnv(t, tc.envVars)

			settings, err := SettingsFromEnv()
			require.NoError(t, err)
			assert.Equal(t, tc.expectedSettings, settings)
		})
	}
}

func TestSettingsFromEnvErrors(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars     map[string]string
		expectedMsg string
	}{
		"endpoint not set": {
			expectedMsg: `console: required environment variable "CONSOLE_ENDPOINT" is not set`,
		},
		"empty endpoint": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": ""},
			expectedMsg: "console: CONSOLE_ENDPOINT is required",
		},
		"unparsable endpoint": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": "://console.example.com"},
			expectedMsg: `console: invalid CONSOLE_ENDPOINT: parse "://console.example.com": missing protocol scheme`,
		},
		"client id without client secret": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": "https://console.example.com/api", "CONSOLE_CLIENT_ID": "my-client"},
			expectedMsg: "console: CONSOLE_CLIENT_SECRET is required when CONSOLE_CLIENT_ID is set",
		},
		"client secret without client id": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": "https://console.example.com/api", "CONSOLE_CLIENT_SECRET": "my-client-secret"},
			expectedMsg: "console: CONSOLE_CLIENT_ID is required when CONSOLE_CLIENT_SECRET is set",
		},
		"unparsable auth endpoint": {
			envVars:     map[string]string{"CONSOLE_ENDPOINT": "https://console.example.com/api", "CONSOLE_AUTH_ENDPOINT": "://auth.example.com"},
			expectedMsg: `console: invalid CONSOLE_AUTH_ENDPOINT: parse "://auth.example.com": missing protocol scheme`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setConsoleEnv(t, tc.envVars)

			settings, err := SettingsFromEnv()
			var consoleErr *ConsoleError
			require.ErrorAs(t, err, &consoleErr)
			assert.EqualError(t, err, tc.expectedMsg)
			assert.NotContains(t, err.Error(), "my-client-secret")
			assert.Equal(t, Settings{}, settings)
		})
	}
}

func TestSettingsFromEnvHaveNoTimeout(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	setConsoleEnv(t, map[string]string{
		"CONSOLE_ENDPOINT":      "https://console.example.com/api",
		"CONSOLE_CLIENT_ID":     "my-client",
		"CONSOLE_CLIENT_SECRET": "my-client-secret",
	})

	settings, err := SettingsFromEnv()
	require.NoError(t, err)
	assert.Zero(t, settings.HTTPTimeout, "no variable sets the timeout")
	assert.Zero(t, NewConsoleService(settings).getClient(t.Context()).Timeout, "requests built from the environment have no timeout")
}
