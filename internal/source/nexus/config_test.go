// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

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
	testURL           = "https://nexus.example.com"
	testTokenName     = "my-token-name"
	testTokenPasscode = "my-token-passcode"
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

// testConfig returns a valid configuration with url and the user token only.
func testConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodUserToken
	cfg.Connection.Parameters.URL = testURL
	cfg.Connection.Secrets.TokenName = testSecret(t, testTokenName)
	cfg.Connection.Secrets.TokenPasscode = testSecret(t, testTokenPasscode)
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

// connectionDocument returns a source block whose connection has url as its URL and the test user
// token.
func connectionDocument(url string) string {
	return `{"connection": {
		"authMethod": "user-token",
		"parameters": {"url": "` + url + `"},
		"secrets": {"token-name": "my-token-name", "token-passcode": "my-token-passcode"}
	}}`
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		HTTPTimeout: settings.Duration(30 * time.Second),
		Webhook:     WebhookConfig{Path: "/nexus/webhook"},
	}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	passcodeFile := filepath.Join(t.TempDir(), "token-passcode")
	require.NoError(t, os.WriteFile(passcodeFile, []byte("my-file-passcode\n"), 0o600))
	passcodeFileJSON, err := json.Marshal(passcodeFile)
	require.NoError(t, err)

	api := func(scheme, host string) apiSettings {
		return apiSettings{
			URLSchema:     scheme,
			URLHost:       host,
			TokenName:     testTokenName,
			TokenPasscode: testTokenPasscode,
			HTTPTimeout:   30 * time.Second,
		}
	}
	defaultWebhook := webhookSettings{WebhookPath: "/nexus/webhook"}

	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
		expectedBaseURL  string
	}{
		"https": {
			document:         connectionDocument("https://nexus.example.com"),
			expectedSettings: sourceSettings{API: api("https", "nexus.example.com"), Webhook: defaultWebhook},
			expectedBaseURL:  "https://nexus.example.com",
		},
		"http with an explicit port": {
			document:         connectionDocument("http://nexus.example.com:8081"),
			expectedSettings: sourceSettings{API: api("http", "nexus.example.com:8081"), Webhook: defaultWebhook},
			expectedBaseURL:  "http://nexus.example.com:8081",
		},
		"trailing slash": {
			document:         connectionDocument("https://nexus.example.com/"),
			expectedSettings: sourceSettings{API: api("https", "nexus.example.com"), Webhook: defaultWebhook},
			expectedBaseURL:  "https://nexus.example.com",
		},
		"upper case scheme": {
			document:         connectionDocument("HTTPS://nexus.example.com"),
			expectedSettings: sourceSettings{API: api("https", "nexus.example.com"), Webhook: defaultWebhook},
			expectedBaseURL:  "https://nexus.example.com",
		},
		"context path": {
			document:         connectionDocument("https://nexus.example.com/nexus"),
			expectedSettings: sourceSettings{API: api("https", "nexus.example.com/nexus"), Webhook: defaultWebhook},
			expectedBaseURL:  "https://nexus.example.com/nexus",
		},
		"context path with a trailing slash": {
			document:         connectionDocument("https://nexus.example.com/nexus/"),
			expectedSettings: sourceSettings{API: api("https", "nexus.example.com/nexus"), Webhook: defaultWebhook},
			expectedBaseURL:  "https://nexus.example.com/nexus",
		},
		"port and nested context path": {
			document:         connectionDocument("http://nexus.example.com:8081/tools/nexus//"),
			expectedSettings: sourceSettings{API: api("http", "nexus.example.com:8081/tools/nexus"), Webhook: defaultWebhook},
			expectedBaseURL:  "http://nexus.example.com:8081/tools/nexus",
		},
		"only slashes": {
			document:         connectionDocument("https://nexus.example.com//"),
			expectedSettings: sourceSettings{API: api("https", "nexus.example.com"), Webhook: defaultWebhook},
			expectedBaseURL:  "https://nexus.example.com",
		},
		"ipv6 host with a port": {
			document:         connectionDocument("http://[2001:db8::1]:8081"),
			expectedSettings: sourceSettings{API: api("http", "[2001:db8::1]:8081"), Webhook: defaultWebhook},
			expectedBaseURL:  "http://[2001:db8::1]:8081",
		},
		"every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "nexus-my-org",
					"title": "Nexus of my-org",
					"description": "The Nexus instance of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "user-token",
					"parameters": {"url": "https://nexus.example.com:8443"},
					"secrets": {"token-name": "my-token-name", "token-passcode": {"type": "file", "path": ` + string(passcodeFileJSON) + `}}
				},
				"httpTimeout": "10s",
				"specificRepository": "docker-hosted",
				"webhook": {"path": "/webhook/custom", "secret": "my-webhook-secret"}
			}`,
			expectedSettings: sourceSettings{
				API: apiSettings{
					URLSchema:          "https",
					URLHost:            "nexus.example.com:8443",
					TokenName:          testTokenName,
					TokenPasscode:      "my-file-passcode",
					HTTPTimeout:        10 * time.Second,
					SpecificRepository: "docker-hosted",
				},
				Webhook: webhookSettings{WebhookPath: "/webhook/custom", WebhookSecret: testWebhookSecret},
			},
			expectedBaseURL: "https://nexus.example.com:8443",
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

			c, err := newClient(resolved.API)
			require.NoError(t, err, "the scheme and host make a valid URL")
			assert.Equal(t, tc.expectedBaseURL, c.baseURL.String())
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
	urlError := func(message string) []settings.FieldError {
		return []settings.FieldError{{Path: "/source/connection/parameters/url", Message: message}}
	}
	timeoutError := []settings.FieldError{{Path: "/source/httpTimeout", Message: "must be a positive duration"}}

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid": {
			config: testConfig(t),
		},
		"every field set": {
			config: modify(func(cfg *Config) {
				cfg.SpecificRepository = "docker-hosted"
				cfg.Webhook.Secret = testSecret(t, testWebhookSecret)
			}),
		},
		"nothing set": {
			config: Config{},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be user-token"},
				{Path: "/source/connection/parameters/url", Message: "required"},
				{Path: "/source/connection/secrets/token-name", Message: "required"},
				{Path: "/source/connection/secrets/token-passcode", Message: "required"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"unknown method": {
			config:         modify(func(cfg *Config) { cfg.Connection.AuthMethod = "pat" }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be user-token"}},
		},
		"missing token name": {
			config:         modify(func(cfg *Config) { cfg.Connection.Secrets.TokenName = secret.Ref{} }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/token-name", Message: "required"}},
		},
		"empty token passcode": {
			config:         modify(func(cfg *Config) { cfg.Connection.Secrets.TokenPasscode = testSecret(t, "") }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/token-passcode", Message: "required"}},
		},
		"unsupported scheme":        {config: withURL("ftp://nexus.example.com"), expectedErrors: urlError("must use the http or https scheme")},
		"host without scheme":       {config: withURL("nexus.example.com"), expectedErrors: urlError("must use the http or https scheme")},
		"url without host":          {config: withURL("https:///nexus"), expectedErrors: urlError("must include a host")},
		"url with user information": {config: withURL("https://someone@nexus.example.com"), expectedErrors: urlError("must not include user information")},
		"url with query":            {config: withURL("https://nexus.example.com?a=b"), expectedErrors: urlError("must not include a query or a fragment")},
		"url with fragment":         {config: withURL("https://nexus.example.com#top"), expectedErrors: urlError("must not include a query or a fragment")},
		"url with a context path":   {config: withURL("https://nexus.example.com/nexus")},
		"context path with a slash": {config: withURL("https://nexus.example.com/nexus/")},
		"url with a double slash":   {config: withURL("https://nexus.example.com//")},
		"escaped context path":      {config: withURL("https://nexus.example.com/my%2Fnexus"), expectedErrors: urlError("not a valid URL")},
		"context path with a space": {config: withURL("https://nexus.example.com/my nexus"), expectedErrors: urlError("not a valid URL")},
		"non ascii context path":    {config: withURL("https://nexus.example.com/nexüs"), expectedErrors: urlError("not a valid URL")},
		"empty path segment":        {config: withURL("https://nexus.example.com//nexus"), expectedErrors: urlError("not a valid URL")},
		"dot path segment":          {config: withURL("https://nexus.example.com/tools/../nexus"), expectedErrors: urlError("not a valid URL")},
		"parent path segment only":  {config: withURL("https://nexus.example.com/.."), expectedErrors: urlError("not a valid URL")},
		"unparsable url":            {config: withURL("https://nexus.example.com:port"), expectedErrors: urlError("not a valid URL")},
		"rest api path":             {config: withURL("https://nexus.example.com/service/rest"), expectedErrors: urlError("must be the root URL of the instance, not of its REST API")},
		"rest api path with slash":  {config: withURL("https://nexus.example.com/service/rest/"), expectedErrors: urlError("must be the root URL of the instance, not of its REST API")},
		"rest api path in context":  {config: withURL("https://nexus.example.com/nexus/service/rest"), expectedErrors: urlError("must be the root URL of the instance, not of its REST API")},
		"rest api path upper case":  {config: withURL("https://nexus.example.com/SERVICE/REST"), expectedErrors: urlError("must be the root URL of the instance, not of its REST API")},
		"rest api version path":     {config: withURL("https://nexus.example.com/service/rest/v1"), expectedErrors: urlError("must be the root URL of the instance, not of its REST API")},
		"context path service":      {config: withURL("https://nexus.example.com/service")},
		"context path restore":      {config: withURL("https://nexus.example.com/service/restore")},
		"ipv6 host with a zone":     {config: withURL("http://[fe80::1%25en0]:8081"), expectedErrors: urlError("not a valid URL")},
		"zero http timeout":         {config: modify(func(cfg *Config) { cfg.HTTPTimeout = 0 }), expectedErrors: timeoutError},
		"negative http timeout":     {config: modify(func(cfg *Config) { cfg.HTTPTimeout = settings.Duration(-time.Second) }), expectedErrors: timeoutError},
		"webhook path not checked":  {config: modify(func(cfg *Config) { cfg.Webhook.Path = "nexus/webhook" })},
		"no webhook secret":         {config: modify(func(cfg *Config) { cfg.Webhook.Secret = secret.Ref{} })},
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
				assert.NotContains(t, err.Error(), testTokenName, "errors never contain a secret")
				assert.NotContains(t, err.Error(), testTokenPasscode, "errors never contain a secret")
				assert.NotContains(t, err.Error(), "nexus.example.com", "errors never contain a value")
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
	cfg.Connection.Parameters.URL = "https://nexus.example.com/my%2Fnexus"
	invalid := cfg.Validate(settings.ModeSync)
	require.ErrorIs(t, invalid, settings.ErrInvalidSetting)
	assert.NotErrorIs(t, invalid, settings.ErrMissingSetting)
}

func TestConfigValidateUnresolvedSecret(t *testing.T) {
	t.Parallel()

	cfg := decodeConfigWithoutResolving(t, `{"connection": {
		"authMethod": "user-token",
		"parameters": {"url": "https://nexus.example.com"},
		"secrets": {
			"token-name": {"type": "file", "path": "/var/run/secrets/ibdm/token-name"},
			"token-passcode": {"type": "env", "key": "MY_TOKEN_PASSCODE"}
		}
	}}`)

	err := cfg.Validate(settings.ModeRun)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/connection/secrets/token-name", Message: "required"},
		{Path: "/source/connection/secrets/token-passcode", Message: "required"},
	}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
	assert.NotContains(t, err.Error(), "MY_TOKEN_PASSCODE", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		`{"connection": {"authMethod": "user-token", "parameters": {"host": "nexus.example.com"}}}`,
		`{"connection": {"authMethod": "user-token", "parameters": {"scheme": "https"}}}`,
		`{"connection": {"authMethod": "user-token", "secrets": {"token": "my-token-name"}}}`,
		`{"webhook": {"token": "my-webhook-secret"}}`,
		`{"pageSize": 100}`,
	} {
		cfg := DefaultConfig()
		require.Error(t, settings.DecodeStrict([]byte(document), &cfg), document)
	}
}

func TestWebhookSecretName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/source/webhook/secret", webhookSettings{}.webhookSecretName(), "a document names the field")
	assert.Equal(t, "NEXUS_WEBHOOK_SECRET", webhookSettings{secretName: "NEXUS_WEBHOOK_SECRET"}.webhookSecretName())
}
