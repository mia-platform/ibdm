// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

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
	testURL                = "https://sysdig.example.com"
	testVulnerabilityURL   = "https://vulnerability.sysdig.example.com"
	testAPIToken           = "my-api-token"
	testVulnerabilityToken = "my-vulnerability-token"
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

// testConfig returns a valid configuration with url and api-token only.
func testConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodAPIToken
	cfg.Connection.Parameters.URL = testURL
	cfg.Connection.Secrets.APIToken = testSecret(t, testAPIToken)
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
		HTTPTimeout: settings.Duration(30 * time.Second),
		PageSize:    1000,
		Webhook:     WebhookConfig{Path: "/sysdig/webhook"},
	}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	tokenFile := filepath.Join(t.TempDir(), "api-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("my-file-token\n"), 0o600))
	tokenFileJSON, err := json.Marshal(tokenFile)
	require.NoError(t, err)

	defaultAPI := apiSettings{URL: testURL, APIToken: testAPIToken, HTTPTimeout: 30 * time.Second, PageSize: 1000}
	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
	}{
		"vulnerability api falls back to url and api-token": {
			document: `{"connection": {"authMethod": "api-token", "parameters": {"url": "https://sysdig.example.com"}, "secrets": {"api-token": "my-api-token"}}}`,
			expectedSettings: sourceSettings{
				API: defaultAPI,
				Webhook: webhookSettings{
					WebhookPath:        "/sysdig/webhook",
					VulnerabilityURL:   testURL,
					VulnerabilityToken: testAPIToken,
				},
			},
		},
		"vulnerability url set, token falls back to api-token": {
			document: `{"connection": {
				"authMethod": "api-token",
				"parameters": {"url": "https://sysdig.example.com", "vulnerability-url": "https://vulnerability.sysdig.example.com"},
				"secrets": {"api-token": "my-api-token"}
			}}`,
			expectedSettings: sourceSettings{
				API: defaultAPI,
				Webhook: webhookSettings{
					WebhookPath:        "/sysdig/webhook",
					VulnerabilityURL:   testVulnerabilityURL,
					VulnerabilityToken: testAPIToken,
				},
			},
		},
		"vulnerability token set, url falls back to url": {
			document: `{"connection": {
				"authMethod": "api-token",
				"parameters": {"url": "https://sysdig.example.com"},
				"secrets": {"api-token": "my-api-token", "vulnerability-token": "my-vulnerability-token"}
			}}`,
			expectedSettings: sourceSettings{
				API: defaultAPI,
				Webhook: webhookSettings{
					WebhookPath:        "/sysdig/webhook",
					VulnerabilityURL:   testURL,
					VulnerabilityToken: testVulnerabilityToken,
				},
			},
		},
		"empty vulnerability token falls back to api-token": {
			document: `{"connection": {
				"authMethod": "api-token",
				"parameters": {"url": "https://sysdig.example.com"},
				"secrets": {"api-token": "my-api-token", "vulnerability-token": ""}
			}}`,
			expectedSettings: sourceSettings{
				API: defaultAPI,
				Webhook: webhookSettings{
					WebhookPath:        "/sysdig/webhook",
					VulnerabilityURL:   testURL,
					VulnerabilityToken: testAPIToken,
				},
			},
		},
		"every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "sysdig-my-org",
					"title": "Sysdig of my-org",
					"description": "The Sysdig Secure account of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "api-token",
					"parameters": {"url": "https://sysdig.example.com/", "vulnerability-url": "http://vulnerability.sysdig.example.com:8080"},
					"secrets": {"api-token": "my-api-token", "vulnerability-token": "my-vulnerability-token"}
				},
				"httpTimeout": "10s",
				"pageSize": 500,
				"webhook": {"path": "/webhook/custom"}
			}`,
			expectedSettings: sourceSettings{
				API: apiSettings{URL: "https://sysdig.example.com/", APIToken: testAPIToken, HTTPTimeout: 10 * time.Second, PageSize: 500},
				Webhook: webhookSettings{
					WebhookPath:        "/webhook/custom",
					VulnerabilityURL:   "http://vulnerability.sysdig.example.com:8080",
					VulnerabilityToken: testVulnerabilityToken,
				},
			},
		},
		"api token read from a file, also for the vulnerability api": {
			document: `{"connection": {"authMethod": "api-token", "parameters": {"url": "https://sysdig.example.com"}, "secrets": {"api-token": {"type": "file", "path": ` + string(tokenFileJSON) + `}}}}`,
			expectedSettings: sourceSettings{
				API: apiSettings{URL: testURL, APIToken: "my-file-token", HTTPTimeout: 30 * time.Second, PageSize: 1000},
				Webhook: webhookSettings{
					WebhookPath:        "/sysdig/webhook",
					VulnerabilityURL:   testURL,
					VulnerabilityToken: "my-file-token",
				},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, tc.document)
			for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun} {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}
			resolved := cfg.resolve()
			assert.Equal(t, tc.expectedSettings, resolved)
			require.NoError(t, resolved.Webhook.check(), "the vulnerability api is always configured")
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
	withURL := func(url string) Config {
		return modify(func(cfg *Config) { cfg.Connection.Parameters.URL = url })
	}
	withVulnerabilityURL := func(url string) Config {
		return modify(func(cfg *Config) { cfg.Connection.Parameters.VulnerabilityURL = url })
	}
	urlError := func(message string) []settings.FieldError {
		return []settings.FieldError{{Path: "/source/connection/parameters/url", Message: message}}
	}
	vulnerabilityURLError := func(message string) []settings.FieldError {
		return []settings.FieldError{{Path: "/source/connection/parameters/vulnerability-url", Message: message}}
	}

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid": {
			config: testConfig(t),
		},
		"every field set": {
			config: modify(func(cfg *Config) {
				cfg.Connection.Parameters.VulnerabilityURL = testVulnerabilityURL
				cfg.Connection.Secrets.VulnerabilityToken = testSecret(t, testVulnerabilityToken)
			}),
		},
		"page size at lower bound": {
			config: modify(func(cfg *Config) { cfg.PageSize = 1 }),
		},
		"page size at upper bound": {
			config: modify(func(cfg *Config) { cfg.PageSize = 1000 }),
		},
		"nothing set": {
			config: Config{},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be api-token"},
				{Path: "/source/connection/parameters/url", Message: "required"},
				{Path: "/source/connection/secrets/api-token", Message: "required"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
				{Path: "/source/pageSize", Message: "must be between 1 and 1000"},
			},
		},
		"unknown method": {
			config:         modify(func(cfg *Config) { cfg.Connection.AuthMethod = "pat" }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be api-token"}},
		},
		"unsupported scheme":        {config: withURL("ftp://sysdig.example.com"), expectedErrors: urlError("must use the http or https scheme")},
		"url without host":          {config: withURL("https:///sysdig"), expectedErrors: urlError("must include a host")},
		"url with user information": {config: withURL("https://someone@sysdig.example.com"), expectedErrors: urlError("must not include user information")},
		"url with query":            {config: withURL("https://sysdig.example.com?a=b"), expectedErrors: urlError("must not include a query or a fragment")},
		"url with fragment":         {config: withURL("https://sysdig.example.com#top"), expectedErrors: urlError("must not include a query or a fragment")},
		"unparsable url":            {config: withURL("https://sysdig.example.com/%zz"), expectedErrors: urlError("not a valid URL")},
		"vulnerability url scheme":  {config: withVulnerabilityURL("ftp://sysdig.example.com"), expectedErrors: vulnerabilityURLError("must use the http or https scheme")},
		"vulnerability url host":    {config: withVulnerabilityURL("https:///sysdig"), expectedErrors: vulnerabilityURLError("must include a host")},
		"vulnerability url user":    {config: withVulnerabilityURL("https://someone@sysdig.example.com"), expectedErrors: vulnerabilityURLError("must not include user information")},
		"vulnerability url query":   {config: withVulnerabilityURL("https://sysdig.example.com?a=b"), expectedErrors: vulnerabilityURLError("must not include a query or a fragment")},
		"vulnerability url invalid": {config: withVulnerabilityURL("https://sysdig.example.com/%zz"), expectedErrors: vulnerabilityURLError("not a valid URL")},
		"zero http timeout":         {config: modify(func(cfg *Config) { cfg.HTTPTimeout = 0 }), expectedErrors: []settings.FieldError{{Path: "/source/httpTimeout", Message: "must be a positive duration"}}},
		"negative http timeout":     {config: modify(func(cfg *Config) { cfg.HTTPTimeout = settings.Duration(-time.Second) }), expectedErrors: []settings.FieldError{{Path: "/source/httpTimeout", Message: "must be a positive duration"}}},
		"page size too small":       {config: modify(func(cfg *Config) { cfg.PageSize = 0 }), expectedErrors: []settings.FieldError{{Path: "/source/pageSize", Message: "must be between 1 and 1000"}}},
		"page size too large":       {config: modify(func(cfg *Config) { cfg.PageSize = 1001 }), expectedErrors: []settings.FieldError{{Path: "/source/pageSize", Message: "must be between 1 and 1000"}}},
		"vulnerability token alone": {config: modify(func(cfg *Config) {
			cfg.Connection.Secrets = ConnectionSecrets{VulnerabilityToken: testSecret(t, testVulnerabilityToken)}
		}), expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/api-token", Message: "required"}}},
		"vulnerability url alone": {config: modify(func(cfg *Config) {
			cfg.Connection.Parameters = ConnectionParameters{VulnerabilityURL: testVulnerabilityURL}
		}), expectedErrors: urlError("required")},
		"webhook path not checked":   {config: modify(func(cfg *Config) { cfg.Webhook.Path = "sysdig/webhook" })},
		"empty webhook path allowed": {config: modify(func(cfg *Config) { cfg.Webhook.Path = "" })},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun} {
				err := tc.config.Validate(mode)
				if tc.expectedErrors == nil {
					require.NoError(t, err, "mode %q", mode)
					continue
				}
				require.Error(t, err)
				assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "errors name the fields in mode %q", mode)
				assert.NotContains(t, err.Error(), testAPIToken, "errors never contain a secret")
				assert.NotContains(t, err.Error(), testVulnerabilityToken, "errors never contain a secret")
			}
		})
	}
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

	cfg := decodeConfigWithoutResolving(t, `{"connection": {
		"authMethod": "api-token",
		"parameters": {"url": "https://sysdig.example.com"},
		"secrets": {
			"api-token": {"type": "file", "path": "/var/run/secrets/ibdm/api-token"},
			"vulnerability-token": {"type": "env", "key": "MY_VULNERABILITY_TOKEN"}
		}
	}}`)

	err := cfg.Validate(settings.ModeRun)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/connection/secrets/api-token", Message: "required"},
	}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
	assert.NotContains(t, err.Error(), "MY_VULNERABILITY_TOKEN", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		`{"connection": {"authMethod": "api-token", "parameters": {"base-url": "https://sysdig.example.com"}}}`,
		`{"connection": {"authMethod": "api-token", "secrets": {"bearer-token": "my-api-token"}}}`,
		`{"webhook": {"secret": "my-webhook-secret"}}`,
		`{"organization": "my-org"}`,
	} {
		cfg := DefaultConfig()
		require.Error(t, settings.DecodeStrict([]byte(document), &cfg), document)
	}
}

func TestWebhookSettingsCheck(t *testing.T) {
	t.Parallel()

	configured := webhookSettings{VulnerabilityURL: testURL, VulnerabilityToken: testAPIToken}
	require.NoError(t, configured.check())

	testCases := map[string]struct {
		webhook        webhookSettings
		expectedErrors []settings.FieldError
	}{
		"missing url": {
			webhook:        webhookSettings{VulnerabilityToken: testAPIToken},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "required"}},
		},
		"missing token": {
			webhook:        webhookSettings{VulnerabilityURL: testURL},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/api-token", Message: "required"}},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.webhook.check()
			require.ErrorIs(t, err, settings.ErrMissingSetting)
			assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "the errors name the field the value falls back to")
		})
	}
}
