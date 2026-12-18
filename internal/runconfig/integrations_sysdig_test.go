// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/sysdig"
)

// sysdigDocument returns a document of the sysdig integration with connection as its connection
// block and extra fields added to the source block.
func sysdigDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "sysdig", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// sysdigConnection returns a sysdig connection block with the parameters parameters and the
// secrets secrets.
func sysdigConnection(parameters, secrets string) string {
	return `{"authMethod": "api-token", "parameters": ` + parameters + `, "secrets": ` + secrets + `}`
}

func TestLoadSysdigDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "api-token", testTokenValue)
	vulnerabilityTokenPath := secretFile(t, "vulnerability-token", testWebhookValue)
	document := sysdigDocument(
		sysdigConnection(
			`{"url": "https://sysdig.example.com", "vulnerability-url": "https://vulnerability.sysdig.example.com"}`,
			`{"api-token": `+fileSecret(tokenPath)+`, "vulnerability-token": `+fileSecret(vulnerabilityTokenPath)+`}`,
		),
		`"httpTimeout": "10s", "pageSize": 500, "webhook": {"path": "/webhook/custom"}`,
	)

	for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
		loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: mode})
		require.NoError(t, err, "mode %q", mode)
		assert.Equal(t, "sysdig", loaded.Integration.Name)
		assert.Empty(t, loaded.Warnings)

		cfg, ok := loaded.Source.(*sysdig.Config)
		require.True(t, ok, "the source block decodes into the configuration of the integration")
		assert.Equal(t, sysdig.AuthMethodAPIToken, cfg.Connection.AuthMethod)
		assert.Equal(t, "https://sysdig.example.com", cfg.Connection.Parameters.URL)
		assert.Equal(t, "https://vulnerability.sysdig.example.com", cfg.Connection.Parameters.VulnerabilityURL)
		assert.Equal(t, testTokenValue, cfg.Connection.Secrets.APIToken.Read())
		assert.Equal(t, testWebhookValue, cfg.Connection.Secrets.VulnerabilityToken.Read())
		assert.Equal(t, "10s", cfg.HTTPTimeout.String())
		assert.Equal(t, 500, cfg.PageSize)
		assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err)
		assert.IsType(t, &sysdig.Source{}, src)
	}
}

func TestLoadSysdigDocumentDefaults(t *testing.T) {
	t.Parallel()

	document := sysdigDocument(sysdigConnection(`{"url": "https://sysdig.example.com"}`, `{"api-token": "`+testTokenValue+`"}`), "")

	loaded, err := Load(strings.NewReader(document), LoadOptions{})
	require.NoError(t, err)
	assert.Empty(t, loaded.Warnings, "run mode needs nothing more: the Vulnerability API falls back to url and api-token")

	cfg, ok := loaded.Source.(*sysdig.Config)
	require.True(t, ok)
	assert.Empty(t, cfg.Connection.Parameters.VulnerabilityURL)
	assert.True(t, cfg.Connection.Secrets.VulnerabilityToken.IsZero())
	assert.Equal(t, "30s", cfg.HTTPTimeout.String())
	assert.Equal(t, 1000, cfg.PageSize)
	assert.Equal(t, "/sysdig/webhook", cfg.Webhook.Path)

	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &sysdig.Source{}, src)
}

func TestLoadSysdigDocumentErrors(t *testing.T) {
	t.Parallel()

	literalToken := `{"api-token": "` + testTokenValue + `"}`
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"schema violations": {
			document: `{
  "version": 1,
  "source": {
    "type": "sysdig",
    "connection": {"authMethod": "pat", "parameters": {"vulnerability-url": "sysdig.example.com", "base-url": "https://sysdig.example.com"}, "secrets": {"bearer-token": "` + testWebhookValue + `"}},
    "pageSize": 1001,
    "webhook": {"path": "sysdig/webhook", "secret": "` + testWebhookValue + `"}
  },
  "destination": {"type": "stdout"}
}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'api-token'"},
				{Path: "/source/connection/parameters/base-url", Message: "unknown field"},
				{Path: "/source/connection/parameters/url", Message: "required"},
				{Path: "/source/connection/parameters/vulnerability-url", Message: "must be a valid uri"},
				{Path: "/source/connection/secrets/api-token", Message: "required"},
				{Path: "/source/connection/secrets/bearer-token", Message: "unknown field"},
				{Path: "/source/pageSize", Message: "must be at most 1000"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/secret", Message: "unknown field"},
			},
		},
		"rules of the source": {
			document: sysdigDocument(
				sysdigConnection(`{"url": "https://someone@sysdig.example.com", "vulnerability-url": "https://sysdig.example.com#results"}`, literalToken),
				`"httpTimeout": "0s"`,
			),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/url", Message: "must not include user information"},
				{Path: "/source/connection/parameters/vulnerability-url", Message: "must not include a query or a fragment"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"run mode without the api token": {
			document: sysdigDocument(
				sysdigConnection(`{"url": "https://sysdig.example.com"}`, `{"vulnerability-token": "`+testWebhookValue+`"}`),
				"",
			),
			mode: settings.ModeRun,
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
