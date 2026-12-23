// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/github"
	"github.com/mia-platform/ibdm/internal/source/gitlab"
	"github.com/mia-platform/ibdm/internal/source/jenkins"
)

// jenkinsDocument returns a document of the jenkins integration with connection as its connection
// block and extra fields added to the source block.
func jenkinsDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "jenkins", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// jenkinsConnection returns a jenkins connection block with the URL url and the API token token.
func jenkinsConnection(url, token string) string {
	return `{"authMethod": "api-token", "parameters": {"url": "` + url + `", "username": "my-user"}, "secrets": {"api-token": ` + token + `}}`
}

func TestLoadJenkinsDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "api-token", testTokenValue)
	document := jenkinsDocument(jenkinsConnection("https://ci.example.com/", fileSecret(tokenPath)), `"httpTimeout": "10s"`)

	loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: settings.ModeSync})
	require.NoError(t, err)
	assert.Equal(t, "jenkins", loaded.Integration.Name)
	assert.Empty(t, loaded.Warnings)

	cfg, ok := loaded.Source.(*jenkins.Config)
	require.True(t, ok, "the source block decodes into the configuration of the integration")
	assert.Equal(t, jenkins.AuthMethodAPIToken, cfg.Connection.AuthMethod)
	assert.Equal(t, "https://ci.example.com/", cfg.Connection.Parameters.URL)
	assert.Equal(t, "my-user", cfg.Connection.Parameters.Username)
	assert.Equal(t, testTokenValue, cfg.Connection.Secrets.APIToken.Read())
	assert.Equal(t, "10s", cfg.HTTPTimeout.String())

	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &jenkins.Source{}, src)
}

func TestLoadJenkinsDocumentErrors(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
		expectedMessage    string
	}{
		"schema violations": {
			document: jenkinsDocument(`{"authMethod": "basic", "parameters": {"url": "ci.example.com"}, "secrets": {}}`, `"webhook": {}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'api-token'"},
				{Path: "/source/connection/parameters/url", Message: "must be a valid uri"},
				{Path: "/source/connection/parameters/username", Message: "required"},
				{Path: "/source/connection/secrets/api-token", Message: "required"},
				{Path: "/source/webhook", Message: "unknown field"},
			},
		},
		"rules of the source": {
			document: jenkinsDocument(jenkinsConnection("https://ci.example.com?a=b", `"`+testTokenValue+`"`), `"httpTimeout": "0s"`),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/url", Message: "must not include a query or a fragment"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"run mode": {
			document:        jenkinsDocument(jenkinsConnection("https://ci.example.com", `"`+testTokenValue+`"`), ""),
			mode:            settings.ModeRun,
			expectedMessage: "invalid configuration: invalid setting: jenkins does not support run: it supports sync only",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
			if tc.expectedMessage != "" {
				assert.Equal(t, tc.expectedMessage, err.Error())
			}
			if tc.expectedViolations != nil {
				assert.Equal(t, tc.expectedViolations, settings.FieldErrors(err))
			}
			assert.NotContains(t, err.Error(), testTokenValue, "errors never contain a secret")
		})
	}
}

// githubDocument returns a document of the github integration with connection as its connection
// block and extra fields added to the source block.
func githubDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "github", "connection": ` + connection + `, "organization": "my-org"` + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// githubConnection returns a github connection block with the parameters parameters and the token
// token.
func githubConnection(parameters, token string) string {
	return `{"authMethod": "pat", "parameters": ` + parameters + `, "secrets": {"token": ` + token + `}}`
}

func TestLoadGitHubDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	webhookPath := secretFile(t, "webhook-secret", testWebhookValue)
	document := githubDocument(
		githubConnection(`{"base-url": "https://github.example.com/"}`, fileSecret(tokenPath)),
		`"httpTimeout": "10s", "pageSize": 50, "webhook": {"path": "/webhook/custom", "secret": `+fileSecret(webhookPath)+`}`,
	)

	for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
		loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: mode})
		require.NoError(t, err, "mode %q", mode)
		assert.Equal(t, "github", loaded.Integration.Name)
		assert.Empty(t, loaded.Warnings)

		cfg, ok := loaded.Source.(*github.Config)
		require.True(t, ok, "the source block decodes into the configuration of the integration")
		assert.Equal(t, github.AuthMethodPAT, cfg.Connection.AuthMethod)
		assert.Equal(t, "https://github.example.com/", cfg.Connection.Parameters.BaseURL)
		assert.Empty(t, cfg.Connection.Parameters.APIURL)
		assert.Equal(t, testTokenValue, cfg.Connection.Secrets.Token.Read())
		assert.Equal(t, "my-org", cfg.Organization)
		assert.Equal(t, "10s", cfg.HTTPTimeout.String())
		assert.Equal(t, 50, cfg.PageSize)
		assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
		assert.Equal(t, testWebhookValue, cfg.Webhook.Secret.Read())

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err)
		assert.IsType(t, &github.Source{}, src)
	}
}

func TestLoadGitHubDocumentDefaults(t *testing.T) {
	t.Parallel()

	document := githubDocument(`{"authMethod": "pat", "secrets": {"token": "`+testTokenValue+`"}}`, "")

	loaded, err := Load(strings.NewReader(document), LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Warning{{Mode: settings.ModeRun, Message: "missing setting: /source/webhook/secret: required in run mode"}}, loaded.Warnings,
		"without a mode, the rules of run mode are warnings")

	cfg, ok := loaded.Source.(*github.Config)
	require.True(t, ok)
	assert.Equal(t, "https://github.com", cfg.Connection.Parameters.BaseURL)
	assert.Equal(t, "30s", cfg.HTTPTimeout.String())
	assert.Equal(t, 100, cfg.PageSize)
	assert.Equal(t, "/github/webhook", cfg.Webhook.Path)
	assert.True(t, cfg.Webhook.Secret.IsZero())
}

func TestLoadGitHubDocumentErrors(t *testing.T) {
	t.Parallel()

	literalToken := `"` + testTokenValue + `"`
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"schema violations": {
			document: `{
  "version": 1,
  "source": {
    "type": "github",
    "connection": {"authMethod": "github-app", "parameters": {"base-url": "github.example.com", "url": "https://github.example.com"}, "secrets": {}},
    "pageSize": 0,
    "webhook": {"path": "github/webhook", "token": "` + testWebhookValue + `"}
  },
  "destination": {"type": "stdout"}
}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'pat'"},
				{Path: "/source/connection/parameters/base-url", Message: "must be a valid uri"},
				{Path: "/source/connection/parameters/url", Message: "unknown field"},
				{Path: "/source/connection/secrets/token", Message: "required"},
				{Path: "/source/organization", Message: "required"},
				{Path: "/source/pageSize", Message: "must be at least 1"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/token", Message: "unknown field"},
			},
		},
		"rules of the source": {
			document: githubDocument(githubConnection(`{"api-url": "https://github.example.com/api/v3?a=b"}`, literalToken), `"httpTimeout": "0s"`),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-url", Message: "must not include a query or a fragment"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"api root as base url": {
			document: githubDocument(githubConnection(`{"base-url": "https://github.example.com/api/v3"}`, literalToken), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/base-url", Message: "must be the web root, not the API root; set api-url for the API root"},
			},
		},
		"run mode without a webhook secret": {
			document:           githubDocument(githubConnection(`{}`, literalToken), ""),
			mode:               settings.ModeRun,
			expectedViolations: []settings.FieldError{{Path: "/source/webhook/secret", Message: "required in run mode"}},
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

// gitlabDocument returns a document of the gitlab integration with connection as its connection
// block and extra fields added to the source block.
func gitlabDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "gitlab", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// gitlabConnection returns a gitlab connection block with the parameters parameters and the token
// token.
func gitlabConnection(parameters, token string) string {
	return `{"authMethod": "pat", "parameters": ` + parameters + `, "secrets": {"token": ` + token + `}}`
}

func TestLoadGitLabDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	webhookPath := secretFile(t, "webhook-token", testWebhookValue)
	document := gitlabDocument(
		gitlabConnection(`{"base-url": "https://gitlab.example.com"}`, fileSecret(tokenPath)),
		`"webhook": {"path": "/webhook/custom", "token": `+fileSecret(webhookPath)+`}`,
	)

	for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
		loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: mode})
		require.NoError(t, err, "mode %q", mode)
		assert.Equal(t, "gitlab", loaded.Integration.Name)
		assert.Empty(t, loaded.Warnings)

		cfg, ok := loaded.Source.(*gitlab.Config)
		require.True(t, ok, "the source block decodes into the configuration of the integration")
		assert.Equal(t, gitlab.AuthMethodPAT, cfg.Connection.AuthMethod)
		assert.Equal(t, "https://gitlab.example.com", cfg.Connection.Parameters.BaseURL)
		assert.Equal(t, testTokenValue, cfg.Connection.Secrets.Token.Read())
		assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
		assert.Equal(t, testWebhookValue, cfg.Webhook.Token.Read())

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err)
		assert.IsType(t, &gitlab.Source{}, src)
	}
}

func TestLoadGitLabDocumentDefaults(t *testing.T) {
	t.Parallel()

	document := gitlabDocument(`{"authMethod": "pat", "secrets": {"token": "`+testTokenValue+`"}}`, "")

	loaded, err := Load(strings.NewReader(document), LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Warning{{Mode: settings.ModeRun, Message: "missing setting: /source/webhook/token: required in run mode"}}, loaded.Warnings,
		"without a mode, the rules of run mode are warnings")

	cfg, ok := loaded.Source.(*gitlab.Config)
	require.True(t, ok)
	assert.Equal(t, "https://gitlab.com", cfg.Connection.Parameters.BaseURL)
	assert.Equal(t, "/gitlab/webhook", cfg.Webhook.Path)
	assert.True(t, cfg.Webhook.Token.IsZero())
}

func TestLoadGitLabDocumentErrors(t *testing.T) {
	t.Parallel()

	literalToken := `"` + testTokenValue + `"`
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"schema violations": {
			document: `{
  "version": 1,
  "source": {
    "type": "gitlab",
    "connection": {"authMethod": "oauth", "parameters": {"base-url": "gitlab.example.com", "url": "https://gitlab.example.com"}, "secrets": {}},
    "httpTimeout": "30s",
    "webhook": {"path": "gitlab/webhook", "secret": "` + testWebhookValue + `"}
  },
  "destination": {"type": "stdout"}
}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'pat'"},
				{Path: "/source/connection/parameters/base-url", Message: "must be a valid uri"},
				{Path: "/source/connection/parameters/url", Message: "unknown field"},
				{Path: "/source/connection/secrets/token", Message: "required"},
				{Path: "/source/httpTimeout", Message: "unknown field"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/secret", Message: "unknown field"},
			},
		},
		"rules of the source": {
			document: gitlabDocument(gitlabConnection(`{"base-url": "https://someone@gitlab.example.com"}`, literalToken), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/base-url", Message: "must not include user information"},
			},
		},
		"run mode without a webhook token": {
			document:           gitlabDocument(gitlabConnection(`{}`, literalToken), ""),
			mode:               settings.ModeRun,
			expectedViolations: []settings.FieldError{{Path: "/source/webhook/token", Message: "required in run mode"}},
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

func TestWithTypedConfig(t *testing.T) {
	t.Parallel()

	type config struct {
		Name string `json:"name"`
	}
	type built struct{}

	errBuild := errors.New("cannot build")
	integration := withTypedConfig(Integration{Name: "typed"},
		func() config { return config{Name: "default"} },
		func(cfg config, mode settings.Mode) error {
			if cfg.Name == "" {
				return errors.New(string(mode) + ": name is required")
			}
			return nil
		},
		func(_ context.Context, cfg config) (*built, error) {
			if cfg.Name == "broken" {
				return nil, errBuild
			}
			return &built{}, nil
		},
	)

	cfg, ok := integration.NewConfig().(*config)
	require.True(t, ok, "NewConfig returns a pointer to the defaults")
	assert.Equal(t, "default", cfg.Name)
	require.NoError(t, integration.Validate(cfg, settings.ModeSync))
	require.EqualError(t, integration.Validate(&config{}, settings.ModeSync), "sync: name is required")

	src, err := integration.New(t.Context(), cfg)
	require.NoError(t, err)
	assert.IsType(t, &built{}, src)

	src, err = integration.New(t.Context(), &config{Name: "broken"})
	require.ErrorIs(t, err, errBuild)
	assert.Nil(t, src, "a failed build returns no source, not a typed nil")

	for _, wrong := range []any{config{}, (*config)(nil), "other"} {
		require.ErrorIs(t, integration.Validate(wrong, settings.ModeNone), errInvalidIntegration)
		_, err := integration.New(t.Context(), wrong)
		require.ErrorIs(t, err, errInvalidIntegration)
	}
}
