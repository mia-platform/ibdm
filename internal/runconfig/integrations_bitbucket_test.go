// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/bitbucket"
)

// bitbucketDocument returns a document of the bitbucket integration with connection as its
// connection block and extra fields added to the source block.
func bitbucketDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "bitbucket", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// bitbucketConnection returns a bitbucket connection block with the authentication method method,
// the parameters parameters and the secrets secrets.
func bitbucketConnection(method, parameters, secrets string) string {
	return `{"authMethod": "` + method + `", "parameters": ` + parameters + `, "secrets": ` + secrets + `}`
}

func TestLoadBitbucketDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	webhookSecretPath := secretFile(t, "webhook-secret", testWebhookValue)
	settingsBlock := `"workspace": "my-workspace", "httpTimeout": "10s", "webhook": {"path": "/webhook/custom", "secret": ` + fileSecret(webhookSecretPath) + `}`

	testCases := map[string]struct {
		connection string
		check      func(t *testing.T, connection bitbucket.Connection)
	}{
		"access-token": {
			connection: bitbucketConnection("access-token", `{"api-url": "https://bitbucket.example.com"}`, `{"access-token": `+fileSecret(tokenPath)+`}`),
			check: func(t *testing.T, connection bitbucket.Connection) {
				t.Helper()
				assert.Equal(t, bitbucket.AuthMethodAccessToken, connection.AuthMethod)
				assert.Empty(t, connection.Parameters.Username)
				assert.Equal(t, testTokenValue, connection.Secrets.AccessToken.Read())
				assert.True(t, connection.Secrets.APIToken.IsZero())
			},
		},
		"api-token": {
			connection: bitbucketConnection("api-token", `{"api-url": "https://bitbucket.example.com", "username": "my-user"}`, `{"api-token": `+fileSecret(tokenPath)+`}`),
			check: func(t *testing.T, connection bitbucket.Connection) {
				t.Helper()
				assert.Equal(t, bitbucket.AuthMethodAPIToken, connection.AuthMethod)
				assert.Equal(t, "my-user", connection.Parameters.Username)
				assert.True(t, connection.Secrets.AccessToken.IsZero())
				assert.Equal(t, testTokenValue, connection.Secrets.APIToken.Read())
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
				loaded, err := Load(strings.NewReader(bitbucketDocument(tc.connection, settingsBlock)), LoadOptions{Mode: mode})
				require.NoError(t, err, "mode %q", mode)
				assert.Equal(t, "bitbucket", loaded.Integration.Name)
				assert.Empty(t, loaded.Warnings)

				cfg, ok := loaded.Source.(*bitbucket.Config)
				require.True(t, ok, "the source block decodes into the configuration of the integration")
				assert.Equal(t, "https://bitbucket.example.com", cfg.Connection.Parameters.APIURL)
				tc.check(t, cfg.Connection)
				assert.Equal(t, "my-workspace", cfg.Workspace)
				assert.Equal(t, "10s", cfg.HTTPTimeout.String())
				assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
				assert.Equal(t, testWebhookValue, cfg.Webhook.Secret.Read())

				src, err := loaded.Integration.New(t.Context(), loaded.Source)
				require.NoError(t, err)
				assert.IsType(t, &bitbucket.Source{}, src)
			}
		})
	}
}

func TestLoadBitbucketDocumentDefaults(t *testing.T) {
	t.Parallel()

	literalToken := `"` + testTokenValue + `"`
	for name, connection := range map[string]string{
		"access-token": `{"authMethod": "access-token", "secrets": {"access-token": ` + literalToken + `}}`,
		"api-token":    bitbucketConnection("api-token", `{"username": "my-user"}`, `{"api-token": `+literalToken+`}`),
	} {
		loaded, err := Load(strings.NewReader(bitbucketDocument(connection, "")), LoadOptions{})
		require.NoError(t, err, name)
		assert.Equal(t, []Warning{{Mode: settings.ModeRun, Message: "missing setting: /source/webhook/secret: required in run mode"}}, loaded.Warnings,
			"%s: without a mode, the rules of run mode are warnings", name)

		cfg, ok := loaded.Source.(*bitbucket.Config)
		require.True(t, ok, name)
		assert.Equal(t, "https://api.bitbucket.org", cfg.Connection.Parameters.APIURL, name)
		assert.Empty(t, cfg.Workspace, name)
		assert.Equal(t, "30s", cfg.HTTPTimeout.String(), name)
		assert.Equal(t, "/bitbucket/webhook", cfg.Webhook.Path, name)
		assert.True(t, cfg.Webhook.Secret.IsZero(), name)

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err, name)
		assert.IsType(t, &bitbucket.Source{}, src, name)
	}
}

func TestLoadBitbucketDocumentErrors(t *testing.T) {
	t.Parallel()

	literalToken := `"` + testTokenValue + `"`
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"unknown method": {
			document: bitbucketDocument(bitbucketConnection("pat", `{"base-url": "https://bitbucket.example.com"}`, `{"token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be one of 'access-token', 'api-token'"},
				{Path: "/source/connection/parameters/base-url", Message: "unknown field"},
				{Path: "/source/connection/secrets/token", Message: "unknown field"},
			},
		},
		"no method": {
			document: bitbucketDocument(`{"secrets": {"access-token": `+literalToken+`}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "required"},
			},
		},
		"no secrets": {
			document: bitbucketDocument(`{"authMethod": "access-token"}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets", Message: "required"},
			},
		},
		"access-token without its token": {
			document: bitbucketDocument(bitbucketConnection("access-token", `{}`, `{}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/access-token", Message: "required"},
			},
		},
		"access-token with the fields of api-token": {
			document: bitbucketDocument(bitbucketConnection("access-token", `{"username": "my-user"}`, `{"access-token": `+literalToken+`, "api-token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/username", Message: "not allowed"},
				{Path: "/source/connection/secrets/api-token", Message: "not allowed"},
			},
		},
		"access-token with the secret of api-token instead of its own": {
			document: bitbucketDocument(bitbucketConnection("access-token", `{}`, `{"api-token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/access-token", Message: "required"},
				{Path: "/source/connection/secrets/api-token", Message: "not allowed"},
			},
		},
		"api-token without parameters": {
			document: bitbucketDocument(`{"authMethod": "api-token", "secrets": {"api-token": `+literalToken+`}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters", Message: "required"},
			},
		},
		"api-token without its username": {
			document: bitbucketDocument(bitbucketConnection("api-token", `{"api-url": "https://bitbucket.example.com"}`, `{"api-token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/username", Message: "required"},
			},
		},
		"api-token with an empty username": {
			document: bitbucketDocument(bitbucketConnection("api-token", `{"username": ""}`, `{"api-token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/username", Message: "must not be empty"},
			},
		},
		"api-token with the secret of access-token instead of its own": {
			document: bitbucketDocument(bitbucketConnection("api-token", `{"username": "my-user"}`, `{"access-token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/access-token", Message: "not allowed"},
				{Path: "/source/connection/secrets/api-token", Message: "required"},
			},
		},
		"schema violations of the settings": {
			document: bitbucketDocument(
				bitbucketConnection("access-token", `{"api-url": "ftp://api.bitbucket.org"}`, `{"access-token": `+literalToken+`}`),
				`"workspace": "", "httpTimeout": "soon", "pageSize": 100, "webhook": {"path": "bitbucket/webhook", "secret": {"collection": "bitbucket", "key": "webhook"}}`,
			),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-url", Message: "must be an http or https URL"},
				{Path: "/source/httpTimeout", Message: "must be a duration such as 30s or 1m30s"},
				{Path: "/source/pageSize", Message: "unknown field"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/secret/type", Message: "required"},
				{Path: "/source/workspace", Message: "must not be empty"},
			},
		},
		"rules of the source": {
			document: bitbucketDocument(
				bitbucketConnection("access-token", `{"api-url": "https://someone@bitbucket.example.com"}`, `{"access-token": `+literalToken+`}`),
				`"httpTimeout": "0s"`,
			),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-url", Message: "must not include user information"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"version path in the api url": {
			document: bitbucketDocument(bitbucketConnection("access-token", `{"api-url": "https://api.bitbucket.org/2.0/"}`, `{"access-token": `+literalToken+`}`), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-url", Message: "must be the root URL of the REST API, without its version path"},
			},
		},
		"run mode without a webhook secret": {
			document: bitbucketDocument(bitbucketConnection("api-token", `{"username": "my-user"}`, `{"api-token": `+literalToken+`}`), ""),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/webhook/secret", Message: "required in run mode"},
			},
		},
		"empty token": {
			document: bitbucketDocument(bitbucketConnection("api-token", `{"username": "my-user"}`, `{"api-token": ""}`), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/api-token", Message: "required"},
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
