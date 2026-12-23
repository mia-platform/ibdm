// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	testToken         = "my-token"
	testOrganization  = "my-org"
	testWebhookSecret = "my-webhook-secret"
)

// testSecret returns a secret.Ref holding value, as a plain string in a document decodes to.
func testSecret(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

// testConfig returns a valid configuration for github.com, without a webhook secret.
func testConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodPAT
	cfg.Connection.Secrets.Token = testSecret(t, testToken)
	cfg.Organization = testOrganization
	return cfg
}

// decodeConfig decodes document, a source block without its type, over the defaults and resolves
// its secrets, as the configuration loader does.
func decodeConfig(t *testing.T, document string) Config {
	t.Helper()

	cfg := decodeConfigWithoutResolving(t, document)
	require.NoError(t, settings.ResolveSecrets(&cfg))
	return cfg
}

// decodeConfigWithoutResolving decodes document over the defaults without reading its secrets.
func decodeConfigWithoutResolving(t *testing.T, document string) Config {
	t.Helper()

	cfg := DefaultConfig()
	require.NoError(t, settings.DecodeStrict([]byte(document), &cfg))
	return cfg
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		Connection:  Connection{Parameters: ConnectionParameters{BaseURL: "https://github.com"}},
		HTTPTimeout: settings.Duration(30 * time.Second),
		PageSize:    100,
		Webhook:     WebhookConfig{Path: "/github/webhook"},
	}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("my-file-token\n"), 0o600))
	tokenFileJSON, err := json.Marshal(tokenFile)
	require.NoError(t, err)

	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
	}{
		"defaults": {
			document: `{
				"connection": {"authMethod": "pat", "secrets": {"token": "my-token"}},
				"organization": "my-org"
			}`,
			expectedSettings: sourceSettings{
				URL:         "https://api.github.com",
				Token:       "my-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    100,
				WebhookPath: "/github/webhook",
			},
		},
		"github.com with a trailing slash": {
			document: `{
				"connection": {"authMethod": "pat", "parameters": {"base-url": "https://github.com/"}, "secrets": {"token": "my-token"}},
				"organization": "my-org"
			}`,
			expectedSettings: sourceSettings{
				URL:         "https://api.github.com",
				Token:       "my-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    100,
				WebhookPath: "/github/webhook",
			},
		},
		"enterprise server": {
			document: `{
				"connection": {"authMethod": "pat", "parameters": {"base-url": "https://github.example.com"}, "secrets": {"token": "my-token"}},
				"organization": "my-org"
			}`,
			expectedSettings: sourceSettings{
				URL:         "https://github.example.com/api/v3",
				Token:       "my-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    100,
				WebhookPath: "/github/webhook",
			},
		},
		"enterprise server with a trailing slash": {
			document: `{
				"connection": {"authMethod": "pat", "parameters": {"base-url": "https://github.example.com/"}, "secrets": {"token": "my-token"}},
				"organization": "my-org"
			}`,
			expectedSettings: sourceSettings{
				URL:         "https://github.example.com/api/v3",
				Token:       "my-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    100,
				WebhookPath: "/github/webhook",
			},
		},
		"api url wins over base url, every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "github-my-org",
					"title": "GitHub of my-org",
					"description": "The organization of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "pat",
					"parameters": {"base-url": "https://github.example.com", "api-url": "http://api.example.com:8080/github/"},
					"secrets": {"token": "my-token"}
				},
				"organization": "my-org",
				"httpTimeout": "10s",
				"pageSize": 50,
				"webhook": {"path": "/webhook/custom", "secret": "my-webhook-secret"}
			}`,
			expectedSettings: sourceSettings{
				URL:           "http://api.example.com:8080/github",
				Token:         "my-token",
				Org:           "my-org",
				HTTPTimeout:   10 * time.Second,
				PageSize:      50,
				WebhookSecret: "my-webhook-secret",
				WebhookPath:   "/webhook/custom",
			},
		},
		"token read from a file": {
			document: `{
				"connection": {"authMethod": "pat", "secrets": {"token": {"type": "file", "path": ` + string(tokenFileJSON) + `}}},
				"organization": "my-org"
			}`,
			expectedSettings: sourceSettings{
				URL:         "https://api.github.com",
				Token:       "my-file-token",
				Org:         "my-org",
				HTTPTimeout: 30 * time.Second,
				PageSize:    100,
				WebhookPath: "/github/webhook",
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, tc.document)
			require.NoError(t, cfg.Validate(settings.ModeSync))
			assert.Equal(t, tc.expectedSettings, cfg.resolve())
		})
	}
}

func TestAPIRoot(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		parameters ConnectionParameters
		expected   string
	}{
		"github.com":                       {parameters: ConnectionParameters{BaseURL: "https://github.com"}, expected: "https://api.github.com"},
		"github.com with a trailing slash": {parameters: ConnectionParameters{BaseURL: "https://github.com/"}, expected: "https://api.github.com"},
		"github.com in upper case":         {parameters: ConnectionParameters{BaseURL: "https://GitHub.com"}, expected: "https://api.github.com"},
		"enterprise server":                {parameters: ConnectionParameters{BaseURL: "https://github.example.com"}, expected: "https://github.example.com/api/v3"},
		"enterprise server with a slash":   {parameters: ConnectionParameters{BaseURL: "https://github.example.com/"}, expected: "https://github.example.com/api/v3"},
		"enterprise server under a path":   {parameters: ConnectionParameters{BaseURL: "https://example.com/github"}, expected: "https://example.com/github/api/v3"},
		"api url over github.com":          {parameters: ConnectionParameters{BaseURL: "https://github.com", APIURL: "https://api.example.com"}, expected: "https://api.example.com"},
		"api url with a trailing slash":    {parameters: ConnectionParameters{BaseURL: "https://github.example.com", APIURL: "https://github.example.com/api/v3/"}, expected: "https://github.example.com/api/v3"},
		"api url without base url":         {parameters: ConnectionParameters{APIURL: "http://127.0.0.1:8080"}, expected: "http://127.0.0.1:8080"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.expected, apiRoot(tc.parameters))
		})
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	modify := func(change func(*Config)) Config {
		cfg := testConfig(t)
		change(&cfg)
		return cfg
	}
	withBaseURL := func(url string) Config {
		return modify(func(cfg *Config) { cfg.Connection.Parameters.BaseURL = url })
	}
	const apiRootMessage = "must be the web root, not the API root; set api-url for the API root"

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid": {
			config: testConfig(t),
		},
		"page size limits": {
			config: modify(func(cfg *Config) { cfg.PageSize = 1 }),
		},
		"api url without base url": {
			config: modify(func(cfg *Config) {
				cfg.Connection.Parameters = ConnectionParameters{APIURL: "https://github.example.com/api/v3"}
			}),
		},
		"nothing set": {
			config: Config{},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be pat"},
				{Path: "/source/connection/parameters/base-url", Message: "required"},
				{Path: "/source/connection/secrets/token", Message: "required"},
				{Path: "/source/organization", Message: "required"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
				{Path: "/source/pageSize", Message: "must be between 1 and 100"},
			},
		},
		"unknown method": {
			config:         modify(func(cfg *Config) { cfg.Connection.AuthMethod = "github-app" }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be pat"}},
		},
		"unsupported scheme": {
			config:         withBaseURL("ftp://github.example.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must use the http or https scheme"}},
		},
		"url without host": {
			config:         withBaseURL("https:///github"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must include a host"}},
		},
		"url with user information": {
			config:         withBaseURL("https://someone@github.example.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include user information"}},
		},
		"url with query": {
			config:         withBaseURL("https://github.example.com?a=b"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include a query or a fragment"}},
		},
		"unparsable url": {
			config:         withBaseURL("https://github.example.com/%zz"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "not a valid URL"}},
		},
		"api root of github.com as base url": {
			config:         withBaseURL("https://api.github.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: apiRootMessage}},
		},
		"api root of github.com with a trailing slash as base url": {
			config:         withBaseURL("https://api.github.com/"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: apiRootMessage}},
		},
		"api root of github.com in mixed case as base url": {
			config:         withBaseURL("https://API.GitHub.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: apiRootMessage}},
		},
		"enterprise api root as base url": {
			config:         withBaseURL("https://github.example.com/api/v3"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: apiRootMessage}},
		},
		"enterprise api root with a trailing slash as base url": {
			config:         withBaseURL("https://github.example.com/api/v3/"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: apiRootMessage}},
		},
		"enterprise api root in upper case as base url": {
			config:         withBaseURL("https://github.example.com/API/V3"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: apiRootMessage}},
		},
		"enterprise web root": {
			config: withBaseURL("https://github.example.com"),
		},
		"web root with an api path": {
			config: withBaseURL("https://github.example.com/api"),
		},
		"web root with a path that only starts like the api root": {
			config: withBaseURL("https://github.example.com/api/v3x"),
		},
		"api root as api url without base url": {
			config: modify(func(cfg *Config) {
				cfg.Connection.Parameters = ConnectionParameters{APIURL: "https://api.github.com"}
			}),
		},
		"invalid api url": {
			config: modify(func(cfg *Config) {
				cfg.Connection.Parameters.APIURL = "https://github.example.com/api/v3#top"
			}),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/api-url", Message: "must not include a query or a fragment"}},
		},
		"non positive timeout": {
			config:         modify(func(cfg *Config) { cfg.HTTPTimeout = 0 }),
			expectedErrors: []settings.FieldError{{Path: "/source/httpTimeout", Message: "must be a positive duration"}},
		},
		"page size too large": {
			config:         modify(func(cfg *Config) { cfg.PageSize = 101 }),
			expectedErrors: []settings.FieldError{{Path: "/source/pageSize", Message: "must be between 1 and 100"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			withSecret := tc.config
			withSecret.Webhook.Secret = testSecret(t, testWebhookSecret)
			for _, check := range []struct {
				config Config
				mode   settings.Mode
			}{
				{config: tc.config, mode: settings.ModeNone},
				{config: tc.config, mode: settings.ModeSync},
				{config: withSecret, mode: settings.ModeRun},
			} {
				err := check.config.Validate(check.mode)
				if tc.expectedErrors == nil {
					require.NoError(t, err, "mode %q", check.mode)
					continue
				}
				require.Error(t, err)
				assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "errors name the fields in mode %q", check.mode)
				assert.NotContains(t, err.Error(), testToken, "errors never contain a secret")
			}
		})
	}
}

func TestConfigValidateWebhookSecret(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	require.NoError(t, cfg.Validate(settings.ModeNone))
	require.NoError(t, cfg.Validate(settings.ModeSync), "the webhook secret is not needed to sync")

	err := cfg.Validate(settings.ModeRun)
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	assert.Equal(t, []settings.FieldError{{Path: "/source/webhook/secret", Message: "required in run mode"}}, settings.FieldErrors(err))

	cfg.Webhook.Secret = testSecret(t, testWebhookSecret)
	require.NoError(t, cfg.Validate(settings.ModeRun))
}

func TestConfigValidateErrorKinds(t *testing.T) {
	t.Parallel()

	missing := DefaultConfig().Validate(settings.ModeSync)
	require.ErrorIs(t, missing, settings.ErrMissingSetting)
	require.ErrorIs(t, missing, settings.ErrInvalidSetting, "an unknown authentication method is an invalid setting")

	cfg := testConfig(t)
	cfg.PageSize = 0
	invalid := cfg.Validate(settings.ModeSync)
	require.ErrorIs(t, invalid, settings.ErrInvalidSetting)
	assert.NotErrorIs(t, invalid, settings.ErrMissingSetting)
}

func TestConfigValidateUnresolvedSecret(t *testing.T) {
	t.Parallel()

	cfg := decodeConfigWithoutResolving(t, `{
		"connection": {"authMethod": "pat", "secrets": {"token": {"type": "file", "path": "/var/run/secrets/ibdm/token"}}},
		"organization": "my-org",
		"webhook": {"secret": {"type": "env", "key": "MY_WEBHOOK_SECRET"}}
	}`)

	err := cfg.Validate(settings.ModeRun)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/connection/secrets/token", Message: "required"},
		{Path: "/source/webhook/secret", Message: "required in run mode"},
	}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
	assert.NotContains(t, err.Error(), "MY_WEBHOOK_SECRET", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		`{"connection": {"authMethod": "pat", "parameters": {"url": "https://github.example.com"}}}`,
		`{"webhook": {"token": "my-webhook-secret"}}`,
		`{"org": "my-org"}`,
	} {
		cfg := DefaultConfig()
		require.Error(t, settings.DecodeStrict([]byte(document), &cfg), document)
	}
}
