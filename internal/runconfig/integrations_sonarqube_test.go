// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/sonarqube"
)

// sonarqubeDocument returns a document of the sonarqube integration with connection as its
// connection block and extra fields added to the source block.
func sonarqubeDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "sonarqube", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// sonarqubeConnection returns a sonarqube connection block with the parameters parameters and the
// token token.
func sonarqubeConnection(parameters, token string) string {
	return `{"authMethod": "token", "parameters": ` + parameters + `, "secrets": {"token": ` + token + `}}`
}

func TestLoadSonarQubeDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	webhookSecretPath := secretFile(t, "webhook-secret", testWebhookValue)
	document := sonarqubeDocument(
		sonarqubeConnection(`{"url": "http://sonarqube.internal.example.com:9000", "public-url": "https://sonarqube.example.com"}`, fileSecret(tokenPath)),
		`"httpTimeout": "10s", "issueStatuses": ["OPEN", "ACCEPTED"], "newCodeOnly": true, "maxIssues": 500,
		"projectKeys": ["my-project"], "scm": {"provider": "custom", "urlTemplate": "{repo}/files/{ref}/{path}?highlight={line}"},
		"webhook": {"path": "/webhook/custom", "secret": `+fileSecret(webhookSecretPath)+`}`,
	)

	for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
		loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: mode})
		require.NoError(t, err, "mode %q", mode)
		assert.Equal(t, "sonarqube", loaded.Integration.Name)
		assert.Empty(t, loaded.Warnings)

		cfg, ok := loaded.Source.(*sonarqube.Config)
		require.True(t, ok, "the source block decodes into the configuration of the integration")
		assert.Equal(t, sonarqube.AuthMethodToken, cfg.Connection.AuthMethod)
		assert.Equal(t, "http://sonarqube.internal.example.com:9000", cfg.Connection.Parameters.URL)
		assert.Equal(t, "https://sonarqube.example.com", cfg.Connection.Parameters.PublicURL)
		assert.Equal(t, testTokenValue, cfg.Connection.Secrets.Token.Read())
		assert.Equal(t, "10s", cfg.HTTPTimeout.String())
		assert.Equal(t, []string{"OPEN", "ACCEPTED"}, cfg.IssueStatuses)
		assert.True(t, cfg.NewCodeOnly)
		assert.Equal(t, 500, cfg.MaxIssues)
		assert.Equal(t, []string{"my-project"}, cfg.ProjectKeys)
		assert.Equal(t, sonarqube.SCMConfig{Provider: "custom", URLTemplate: "{repo}/files/{ref}/{path}?highlight={line}"}, cfg.SCM)
		assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
		assert.Equal(t, testWebhookValue, cfg.Webhook.Secret.Read())
		assert.False(t, cfg.Webhook.AllowUnsigned)

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err)
		assert.IsType(t, &sonarqube.Source{}, src)
	}
}

func TestLoadSonarQubeDocumentDefaults(t *testing.T) {
	t.Parallel()

	document := sonarqubeDocument(sonarqubeConnection(`{"url": "https://sonarqube.example.com"}`, `"`+testTokenValue+`"`), "")

	loaded, err := Load(strings.NewReader(document), LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Warning{{Mode: settings.ModeRun, Message: "missing setting: /source/webhook/secret: required in run mode unless allowUnsigned is true"}}, loaded.Warnings,
		"without a mode, the rules of run mode are warnings")

	cfg, ok := loaded.Source.(*sonarqube.Config)
	require.True(t, ok)
	assert.Empty(t, cfg.Connection.Parameters.PublicURL, "the public URL has no default: links follow the delivery or url")
	assert.Equal(t, "30s", cfg.HTTPTimeout.String())
	assert.Equal(t, []string{"OPEN", "CONFIRMED"}, cfg.IssueStatuses)
	assert.False(t, cfg.NewCodeOnly)
	assert.Equal(t, 20000, cfg.MaxIssues)
	assert.Empty(t, cfg.ProjectKeys)
	assert.Equal(t, sonarqube.SCMConfig{Provider: "auto"}, cfg.SCM)
	assert.Equal(t, "/sonarqube/webhook", cfg.Webhook.Path)
	assert.True(t, cfg.Webhook.Secret.IsZero())
	assert.False(t, cfg.Webhook.AllowUnsigned)

	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &sonarqube.Source{}, src)

	loaded, err = Load(strings.NewReader(sonarqubeDocument(
		sonarqubeConnection(`{"url": "https://sonarqube.example.com"}`, `"`+testTokenValue+`"`),
		`"webhook": {"allowUnsigned": true}`,
	)), LoadOptions{Mode: settings.ModeRun})
	require.NoError(t, err, "run mode accepts unsigned deliveries when allowed")
	assert.Empty(t, loaded.Warnings)
}

func TestLoadSonarQubeDocumentErrors(t *testing.T) {
	t.Parallel()

	literalToken := `"` + testTokenValue + `"`
	validConnection := sonarqubeConnection(`{"url": "https://sonarqube.example.com"}`, literalToken)
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"schema violations": {
			document: `{
  "version": 1,
  "source": {
    "type": "sonarqube",
    "connection": {"authMethod": "pat", "parameters": {"base-url": "https://sonarqube.example.com", "public-url": "ftp://sonar.example.com"}, "secrets": {"api-token": "` + testTokenValue + `"}},
    "httpTimeout": "soon",
    "issueStatuses": [],
    "maxIssues": 0,
    "projectKeys": [""],
    "scm": {"provider": "unknown-forge", "urlTemplate": ""},
    "webhook": {"path": "sonarqube/webhook", "allowUnsigned": "yes"}
  },
  "destination": {"type": "stdout"}
}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'token'"},
				{Path: "/source/connection/parameters/base-url", Message: "unknown field"},
				{Path: "/source/connection/parameters/public-url", Message: "must be an http or https URL"},
				{Path: "/source/connection/parameters/url", Message: "required"},
				{Path: "/source/connection/secrets/api-token", Message: "unknown field"},
				{Path: "/source/connection/secrets/token", Message: "required"},
				{Path: "/source/httpTimeout", Message: "must be a duration such as 30s or 1m30s"},
				{Path: "/source/issueStatuses", Message: "must have at least 1 item"},
				{Path: "/source/maxIssues", Message: "must be at least 1"},
				{Path: "/source/projectKeys/0", Message: "must not be empty"},
				{Path: "/source/scm/provider", Message: "value must be one of 'auto', 'gitlab', 'github', 'bitbucket', 'bitbucket-server', 'azure-devops', 'custom', 'none'"},
				{Path: "/source/scm/urlTemplate", Message: "must not be empty"},
				{Path: "/source/webhook/allowUnsigned", Message: "got string, want boolean"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
			},
		},
		"rules of the source": {
			document: sonarqubeDocument(
				sonarqubeConnection(`{"url": "https://someone@sonarqube.example.com", "public-url": "https://sonar.example.com?a=b"}`, literalToken),
				`"httpTimeout": "0s"`,
			),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/url", Message: "must not include user information"},
				{Path: "/source/connection/parameters/public-url", Message: "must not include a query or a fragment"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"web api root as the server url": {
			document: sonarqubeDocument(
				sonarqubeConnection(`{"url": "https://sonarqube.example.com/api/", "public-url": "https://sonar.example.com/api"}`, literalToken),
				"",
			),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/url", Message: "must be the root URL of the server, not of its Web API"},
				{Path: "/source/connection/parameters/public-url", Message: "must be the root URL of the server, not of its Web API"},
			},
		},
		"run mode without a webhook secret": {
			document: sonarqubeDocument(validConnection, ""),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/webhook/secret", Message: "required in run mode unless allowUnsigned is true"},
			},
		},
		"duplicate issue status": {
			document: sonarqubeDocument(validConnection, `"issueStatuses": ["OPEN", "CONFIRMED", "OPEN"]`),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/issueStatuses", Message: "items at 0 and 2 are equal"},
			},
		},
		"lower-case issue status": {
			document: sonarqubeDocument(validConnection, `"issueStatuses": ["OPEN", "confirmed"]`),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/issueStatuses/1", Message: "must match the pattern ^[A-Z_]+$"},
			},
		},
		"comma-separated issue statuses": {
			document: sonarqubeDocument(validConnection, `"issueStatuses": ["OPEN,CONFIRMED", "OPEN, ACCEPTED"]`),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/issueStatuses/0", Message: "must match the pattern ^[A-Z_]+$"},
				{Path: "/source/issueStatuses/1", Message: "must match the pattern ^[A-Z_]+$"},
			},
		},
		"empty token": {
			document: sonarqubeDocument(sonarqubeConnection(`{"url": "https://sonarqube.example.com"}`, `""`), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/token", Message: "required"},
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
