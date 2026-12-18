// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	testToken        = "my-token"
	testWebhookToken = "my-webhook-token"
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

// testConfig returns a valid configuration for gitlab.com, without a webhook token.
func testConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodPAT
	cfg.Connection.Secrets.Token = testSecret(t, testToken)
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
		Connection: Connection{Parameters: ConnectionParameters{BaseURL: "https://gitlab.com"}},
		Webhook:    WebhookConfig{Path: "/gitlab/webhook"},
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
			document: `{"connection": {"authMethod": "pat", "secrets": {"token": "my-token"}}}`,
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-token", BaseURL: "https://gitlab.com"},
				Webhook: webhookSettings{WebhookPath: "/gitlab/webhook"},
			},
		},
		"base url used as it is": {
			document: `{"connection": {"authMethod": "pat", "parameters": {"base-url": "https://gitlab.example.com/"}, "secrets": {"token": "my-token"}}}`,
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-token", BaseURL: "https://gitlab.example.com/"},
				Webhook: webhookSettings{WebhookPath: "/gitlab/webhook"},
			},
		},
		"every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "gitlab-my-group",
					"title": "GitLab of my-group",
					"description": "The GitLab instance of my-group",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "pat",
					"parameters": {"base-url": "http://gitlab.example.com:8080"},
					"secrets": {"token": "my-token"}
				},
				"webhook": {"path": "/webhook/custom", "token": "my-webhook-token"}
			}`,
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-token", BaseURL: "http://gitlab.example.com:8080"},
				Webhook: webhookSettings{WebhookPath: "/webhook/custom", WebhookToken: "my-webhook-token"},
			},
		},
		"token read from a file": {
			document: `{"connection": {"authMethod": "pat", "secrets": {"token": {"type": "file", "path": ` + string(tokenFileJSON) + `}}}}`,
			expectedSettings: sourceSettings{
				API:     apiSettings{Token: "my-file-token", BaseURL: "https://gitlab.com"},
				Webhook: webhookSettings{WebhookPath: "/gitlab/webhook"},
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

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid": {
			config: testConfig(t),
		},
		"self-managed instance": {
			config: withBaseURL("https://gitlab.example.com"),
		},
		"nothing set": {
			config: Config{},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be pat"},
				{Path: "/source/connection/parameters/base-url", Message: "required"},
				{Path: "/source/connection/secrets/token", Message: "required"},
				{Path: "/source/webhook/path", Message: "must start with /"},
			},
		},
		"unknown method": {
			config:         modify(func(cfg *Config) { cfg.Connection.AuthMethod = "oauth" }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be pat"}},
		},
		"unsupported scheme": {
			config:         withBaseURL("ftp://gitlab.example.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must use the http or https scheme"}},
		},
		"url without host": {
			config:         withBaseURL("https:///gitlab"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must include a host"}},
		},
		"url with user information": {
			config:         withBaseURL("https://someone@gitlab.example.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include user information"}},
		},
		"url with query": {
			config:         withBaseURL("https://gitlab.example.com?a=b"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include a query or a fragment"}},
		},
		"url with fragment": {
			config:         withBaseURL("https://gitlab.example.com#top"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include a query or a fragment"}},
		},
		"unparsable url": {
			config:         withBaseURL("https://gitlab.example.com/%zz"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "not a valid URL"}},
		},
		"webhook path without leading slash": {
			config:         modify(func(cfg *Config) { cfg.Webhook.Path = "hooks/gitlab" }),
			expectedErrors: []settings.FieldError{{Path: "/source/webhook/path", Message: "must start with /"}},
		},
		"empty webhook path": {
			config:         modify(func(cfg *Config) { cfg.Webhook.Path = "" }),
			expectedErrors: []settings.FieldError{{Path: "/source/webhook/path", Message: "must start with /"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			withToken := tc.config
			withToken.Webhook.Token = testSecret(t, testWebhookToken)
			for _, check := range []struct {
				config Config
				mode   settings.Mode
			}{
				{config: tc.config, mode: settings.ModeNone},
				{config: tc.config, mode: settings.ModeSync},
				{config: withToken, mode: settings.ModeRun},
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

func TestConfigValidateWebhookToken(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	require.NoError(t, cfg.Validate(settings.ModeNone))
	require.NoError(t, cfg.Validate(settings.ModeSync), "the webhook token is not needed to sync")

	err := cfg.Validate(settings.ModeRun)
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	assert.Equal(t, []settings.FieldError{{Path: "/source/webhook/token", Message: "required in run mode"}}, settings.FieldErrors(err))

	cfg.Webhook.Token = testSecret(t, testWebhookToken)
	require.NoError(t, cfg.Validate(settings.ModeRun))
}

func TestConfigValidateErrorKinds(t *testing.T) {
	t.Parallel()

	missing := DefaultConfig().Validate(settings.ModeSync)
	require.ErrorIs(t, missing, settings.ErrMissingSetting)
	require.ErrorIs(t, missing, settings.ErrInvalidSetting, "an unknown authentication method is an invalid setting")

	cfg := testConfig(t)
	cfg.Webhook.Path = "hooks/gitlab"
	invalid := cfg.Validate(settings.ModeSync)
	require.ErrorIs(t, invalid, settings.ErrInvalidSetting)
	assert.NotErrorIs(t, invalid, settings.ErrMissingSetting)
}

func TestConfigValidateUnresolvedSecret(t *testing.T) {
	t.Parallel()

	cfg := decodeConfigWithoutResolving(t, `{
		"connection": {"authMethod": "pat", "secrets": {"token": {"type": "file", "path": "/var/run/secrets/ibdm/token"}}},
		"webhook": {"token": {"type": "env", "key": "MY_WEBHOOK_TOKEN"}}
	}`)

	err := cfg.Validate(settings.ModeRun)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/connection/secrets/token", Message: "required"},
		{Path: "/source/webhook/token", Message: "required in run mode"},
	}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
	assert.NotContains(t, err.Error(), "MY_WEBHOOK_TOKEN", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		`{"connection": {"authMethod": "pat", "parameters": {"url": "https://gitlab.example.com"}}}`,
		`{"webhook": {"secret": "my-webhook-token"}}`,
		`{"httpTimeout": "30s"}`,
	} {
		cfg := DefaultConfig()
		require.Error(t, settings.DecodeStrict([]byte(document), &cfg), document)
	}
}

func TestWebhookTokenError(t *testing.T) {
	t.Parallel()

	fromDocument := webhookSettings{}.webhookTokenError()
	require.ErrorIs(t, fromDocument, ErrWebhookTokenMissing)
	require.ErrorIs(t, fromDocument, settings.ErrMissingSetting)
	assert.EqualError(t, fromDocument, "webhook token not configured: missing setting: /source/webhook/token: required in run mode")

	fromEnv := webhookSettings{missingWebhookToken: ErrWebhookTokenMissing}.webhookTokenError()
	assert.Equal(t, ErrWebhookTokenMissing, fromEnv)
}
