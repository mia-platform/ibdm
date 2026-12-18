// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/nexus"
)

// nexusDocument returns a document of the nexus integration with connection as its connection
// block and extra fields added to the source block.
func nexusDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "nexus", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// nexusConnection returns a nexus connection block with the parameters parameters and the secrets
// secrets.
func nexusConnection(parameters, secrets string) string {
	return `{"authMethod": "user-token", "parameters": ` + parameters + `, "secrets": ` + secrets + `}`
}

func TestLoadNexusDocument(t *testing.T) {
	t.Parallel()

	passcodePath := secretFile(t, "token-passcode", testTokenValue)
	webhookSecretPath := secretFile(t, "webhook-secret", testWebhookValue)
	document := nexusDocument(
		nexusConnection(
			`{"url": "http://nexus.example.com:8081/nexus"}`,
			`{"token-name": "my-token-name", "token-passcode": `+fileSecret(passcodePath)+`}`,
		),
		`"httpTimeout": "10s", "specificRepository": "docker-hosted", "webhook": {"path": "/webhook/custom", "secret": `+fileSecret(webhookSecretPath)+`}`,
	)

	for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
		loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: mode})
		require.NoError(t, err, "mode %q", mode)
		assert.Equal(t, "nexus", loaded.Integration.Name)
		assert.Empty(t, loaded.Warnings)

		cfg, ok := loaded.Source.(*nexus.Config)
		require.True(t, ok, "the source block decodes into the configuration of the integration")
		assert.Equal(t, nexus.AuthMethodUserToken, cfg.Connection.AuthMethod)
		assert.Equal(t, "http://nexus.example.com:8081/nexus", cfg.Connection.Parameters.URL)
		assert.Equal(t, "my-token-name", cfg.Connection.Secrets.TokenName.Read())
		assert.Equal(t, testTokenValue, cfg.Connection.Secrets.TokenPasscode.Read())
		assert.Equal(t, "10s", cfg.HTTPTimeout.String())
		assert.Equal(t, "docker-hosted", cfg.SpecificRepository)
		assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
		assert.Equal(t, testWebhookValue, cfg.Webhook.Secret.Read())

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err)
		assert.IsType(t, &nexus.Source{}, src)
	}
}

func TestLoadNexusDocumentDefaults(t *testing.T) {
	t.Parallel()

	document := nexusDocument(
		nexusConnection(`{"url": "https://nexus.example.com"}`, `{"token-name": "my-token-name", "token-passcode": "`+testTokenValue+`"}`),
		"",
	)

	loaded, err := Load(strings.NewReader(document), LoadOptions{})
	require.NoError(t, err)
	assert.Empty(t, loaded.Warnings, "run mode needs nothing more: the webhook secret is optional")

	cfg, ok := loaded.Source.(*nexus.Config)
	require.True(t, ok)
	assert.Equal(t, "30s", cfg.HTTPTimeout.String())
	assert.Empty(t, cfg.SpecificRepository)
	assert.Equal(t, "/nexus/webhook", cfg.Webhook.Path)
	assert.True(t, cfg.Webhook.Secret.IsZero())

	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &nexus.Source{}, src)
}

func TestLoadNexusDocumentErrors(t *testing.T) {
	t.Parallel()

	literalToken := `{"token-name": "my-token-name", "token-passcode": "` + testTokenValue + `"}`
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"schema violations": {
			document: `{
  "version": 1,
  "source": {
    "type": "nexus",
    "connection": {"authMethod": "pat", "parameters": {"host": "nexus.example.com"}, "secrets": {"token": "` + testTokenValue + `"}},
    "specificRepository": "",
    "webhook": {"path": "nexus/webhook", "token": "` + testWebhookValue + `"}
  },
  "destination": {"type": "stdout"}
}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'user-token'"},
				{Path: "/source/connection/parameters/host", Message: "unknown field"},
				{Path: "/source/connection/parameters/url", Message: "required"},
				{Path: "/source/connection/secrets/token", Message: "unknown field"},
				{Path: "/source/connection/secrets/token-name", Message: "required"},
				{Path: "/source/connection/secrets/token-passcode", Message: "required"},
				{Path: "/source/specificRepository", Message: "must not be empty"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/token", Message: "unknown field"},
			},
		},
		"rules of the source": {
			document: nexusDocument(
				nexusConnection(`{"url": "https://nexus.example.com/my%2Fnexus"}`, literalToken),
				`"httpTimeout": "0s"`,
			),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/url", Message: "not a valid URL"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"run mode with user information in url": {
			document: nexusDocument(nexusConnection(`{"url": "https://someone@nexus.example.com"}`, literalToken), ""),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/url", Message: "must not include user information"},
			},
		},
		"url of the rest api": {
			document: nexusDocument(nexusConnection(`{"url": "https://nexus.example.com/nexus/service/rest/"}`, literalToken), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/url", Message: "must be the root URL of the instance, not of its REST API"},
			},
		},
		"empty token name": {
			document: nexusDocument(nexusConnection(`{"url": "https://nexus.example.com"}`, `{"token-name": "", "token-passcode": "`+testTokenValue+`"}`), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/token-name", Message: "required"},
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
