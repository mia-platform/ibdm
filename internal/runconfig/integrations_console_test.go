// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/console"
)

// consoleDocument returns a document of the console integration with connection as its connection
// block and extra fields added to the source block.
func consoleDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "console", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// consoleConnection returns a console connection block with the authentication method method,
// the parameters parameters and the secrets secrets.
func consoleConnection(method, parameters, secrets string) string {
	return `{"authMethod": "` + method + `", "parameters": ` + parameters + `, "secrets": ` + secrets + `}`
}

func TestLoadConsoleDocument(t *testing.T) {
	t.Parallel()

	clientSecretPath := secretFile(t, "client-secret", testTokenValue)
	webhookSecretPath := secretFile(t, "webhook-secret", testWebhookValue)
	settingsBlock := `"httpTimeout": "10s", "webhook": {"path": "/webhook/custom", "secret": ` + fileSecret(webhookSecretPath) + `}`

	testCases := map[string]struct {
		connection string
		check      func(t *testing.T, connection console.Connection)
	}{
		"client-credentials": {
			connection: consoleConnection("client-credentials",
				`{"endpoint": "https://console.example.com/api", "auth-endpoint": "https://auth.example.com/oauth/token", "client-id": "my-client"}`,
				`{"client-secret": `+fileSecret(clientSecretPath)+`}`),
			check: func(t *testing.T, connection console.Connection) {
				t.Helper()
				assert.Equal(t, console.AuthMethodClientCredentials, connection.AuthMethod)
				assert.Equal(t, "https://auth.example.com/oauth/token", connection.Parameters.AuthEndpoint)
				assert.Equal(t, "my-client", connection.Parameters.ClientID)
				assert.Equal(t, testTokenValue, connection.Secrets.ClientSecret.Read())
			},
		},
		"none": {
			connection: `{"authMethod": "none", "parameters": {"endpoint": "https://console.example.com/api"}}`,
			check: func(t *testing.T, connection console.Connection) {
				t.Helper()
				assert.Equal(t, console.AuthMethodNone, connection.AuthMethod)
				assert.Empty(t, connection.Parameters.AuthEndpoint)
				assert.Empty(t, connection.Parameters.ClientID)
				assert.True(t, connection.Secrets.ClientSecret.IsZero())
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
				loaded, err := Load(strings.NewReader(consoleDocument(tc.connection, settingsBlock)), LoadOptions{Mode: mode})
				require.NoError(t, err, "mode %q", mode)
				assert.Equal(t, "console", loaded.Integration.Name)
				assert.Empty(t, loaded.Warnings)

				cfg, ok := loaded.Source.(*console.Config)
				require.True(t, ok, "the source block decodes into the configuration of the integration")
				assert.Equal(t, "https://console.example.com/api", cfg.Connection.Parameters.Endpoint)
				tc.check(t, cfg.Connection)
				assert.Equal(t, "10s", cfg.HTTPTimeout.String())
				assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
				assert.Equal(t, testWebhookValue, cfg.Webhook.Secret.Read())

				src, err := loaded.Integration.New(t.Context(), loaded.Source)
				require.NoError(t, err)
				assert.IsType(t, &console.Source{}, src)
			}
		})
	}
}

func TestLoadConsoleDocumentSyncOnly(t *testing.T) {
	t.Parallel()

	loaded, err := Load(strings.NewReader(consoleDocument(`{"authMethod": "none", "parameters": {"endpoint": "https://console.example.com/api"}}`, "")),
		LoadOptions{Mode: settings.ModeSync})
	require.NoError(t, err)
	assert.Empty(t, loaded.Warnings, "a sync needs no webhook secret")
}

func TestLoadConsoleDocumentDefaults(t *testing.T) {
	t.Parallel()

	literalSecret := `"` + testTokenValue + `"`
	for name, connection := range map[string]string{
		"client-credentials": consoleConnection("client-credentials", `{"endpoint": "https://console.example.com/api", "client-id": "my-client"}`, `{"client-secret": `+literalSecret+`}`),
		"none":               `{"authMethod": "none", "parameters": {"endpoint": "https://console.example.com/api"}}`,
	} {
		loaded, err := Load(strings.NewReader(consoleDocument(connection, "")), LoadOptions{})
		require.NoError(t, err, name)
		assert.Equal(t, []Warning{{Mode: settings.ModeRun, Message: "missing setting: /source/webhook/secret: required in run mode"}}, loaded.Warnings,
			"%s: without a mode, the rules of run mode are warnings", name)

		cfg, ok := loaded.Source.(*console.Config)
		require.True(t, ok, name)
		assert.Empty(t, cfg.Connection.Parameters.AuthEndpoint, "%s: the token endpoint is derived when the source is built", name)
		assert.Equal(t, "30s", cfg.HTTPTimeout.String(), name)
		assert.Equal(t, "/console/webhook", cfg.Webhook.Path, name)
		assert.True(t, cfg.Webhook.Secret.IsZero(), name)

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err, name)
		assert.IsType(t, &console.Source{}, src, name)
	}
}

func TestLoadConsoleDocumentErrors(t *testing.T) {
	t.Parallel()

	literalSecret := `"` + testTokenValue + `"`
	endpoint := `"endpoint": "https://console.example.com/api"`
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"unknown method": {
			document: consoleDocument(consoleConnection("pat", `{`+endpoint+`, "base-url": "https://console.example.com"}`, `{"token": `+literalSecret+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be one of 'client-credentials', 'none'"},
				{Path: "/source/connection/parameters/base-url", Message: "unknown field"},
				{Path: "/source/connection/secrets/token", Message: "unknown field"},
			},
		},
		"no method": {
			document: consoleDocument(`{"parameters": {`+endpoint+`}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "required"},
			},
		},
		"no parameters": {
			document: consoleDocument(`{"authMethod": "none"}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters", Message: "required"},
			},
		},
		"no endpoint": {
			document: consoleDocument(`{"authMethod": "none", "parameters": {}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/endpoint", Message: "required"},
			},
		},
		"client-credentials without secrets": {
			document: consoleDocument(`{"authMethod": "client-credentials", "parameters": {`+endpoint+`, "client-id": "my-client"}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets", Message: "required"},
			},
		},
		"client-credentials without its fields": {
			document: consoleDocument(consoleConnection("client-credentials", `{`+endpoint+`}`, `{}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/client-id", Message: "required"},
				{Path: "/source/connection/secrets/client-secret", Message: "required"},
			},
		},
		"client-credentials with an empty client id": {
			document: consoleDocument(consoleConnection("client-credentials", `{`+endpoint+`, "client-id": ""}`, `{"client-secret": `+literalSecret+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/client-id", Message: "must not be empty"},
			},
		},
		"none with the fields of client-credentials": {
			document: consoleDocument(consoleConnection("none", `{`+endpoint+`, "client-id": "my-client"}`, `{"client-secret": `+literalSecret+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/client-id", Message: "not allowed"},
				{Path: "/source/connection/secrets/client-secret", Message: "not allowed"},
			},
		},
		"schema violations of the settings": {
			document: consoleDocument(
				consoleConnection("client-credentials", `{"endpoint": "ftp://console.example.com/api", "auth-endpoint": "console.example.com", "client-id": "my-client"}`, `{"client-secret": `+literalSecret+`}`),
				`"httpTimeout": "soon", "pageSize": 100, "webhook": {"path": "console/webhook", "secret": {"collection": "console", "key": "webhook"}}`,
			),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/auth-endpoint", Message: "must be a valid uri"},
				{Path: "/source/connection/parameters/endpoint", Message: "must be an http or https URL"},
				{Path: "/source/httpTimeout", Message: "must be a duration such as 30s or 1m30s"},
				{Path: "/source/pageSize", Message: "unknown field"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/secret/type", Message: "required"},
			},
		},
		"rules of the source": {
			document: consoleDocument(
				consoleConnection("client-credentials",
					`{"endpoint": "https://someone@console.example.com/api", "auth-endpoint": "https://auth.example.com/oauth/token?a=b", "client-id": "my-client"}`,
					`{"client-secret": `+literalSecret+`}`),
				`"httpTimeout": "0s"`,
			),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/endpoint", Message: "must not include user information"},
				{Path: "/source/connection/parameters/auth-endpoint", Message: "must not include a query or a fragment"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"zero timeout in run mode": {
			document: consoleDocument(`{"authMethod": "none", "parameters": {`+endpoint+`}}`, `"httpTimeout": "0s", "webhook": {"secret": "`+testWebhookValue+`"}`),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"api path as the endpoint": {
			document: consoleDocument(`{"authMethod": "none", "parameters": {"endpoint": "https://console.example.com/api/backend/"}}`, ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/endpoint", Message: "must be the URL of the Console API, not of one of its paths"},
			},
		},
		"run mode without a webhook secret": {
			document: consoleDocument(`{"authMethod": "none", "parameters": {`+endpoint+`}}`, ""),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/webhook/secret", Message: "required in run mode"},
			},
		},
		"empty client secret": {
			document: consoleDocument(consoleConnection("client-credentials", `{`+endpoint+`, "client-id": "my-client"}`, `{"client-secret": ""}`), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/client-secret", Message: "required"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
			assert.Equal(t, tc.expectedViolations, settings.FieldErrors(err))
			assert.NotContains(t, err.Error(), testTokenValue, "errors never contain a secret")
			assert.NotContains(t, err.Error(), testWebhookValue, "errors never contain a secret")
		})
	}
}
