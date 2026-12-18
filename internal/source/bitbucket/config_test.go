// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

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
	testAccessTokenValue = "my-access-token"
	testAPITokenValue    = "my-api-token"
	testUsername         = "my-user"
	testWebhookSecret    = "my-webhook-secret"
	testWorkspace        = "my-workspace"
)

// allModes are the modes Validate is checked in when a rule applies to every mode.
var allModes = []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun}

// secretRef returns a secret.Ref holding value, as a plain string in a document decodes to.
func secretRef(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

// accessTokenConfig returns a configuration of the access-token method with the webhook secret,
// valid in every mode.
func accessTokenConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodAccessToken
	cfg.Connection.Secrets.AccessToken = secretRef(t, testAccessTokenValue)
	cfg.Webhook.Secret = secretRef(t, testWebhookSecret)
	return cfg
}

// apiTokenConfig returns a configuration of the api-token method with the webhook secret, valid
// in every mode.
func apiTokenConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodAPIToken
	cfg.Connection.Parameters.Username = testUsername
	cfg.Connection.Secrets.APIToken = secretRef(t, testAPITokenValue)
	cfg.Webhook.Secret = secretRef(t, testWebhookSecret)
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

// accessTokenDocument returns a source block of the access-token method with parameters as the
// parameters of its connection, and extra fields added to the source block.
func accessTokenDocument(parameters, extra string) string {
	if extra != "" {
		extra = ", " + extra
	}
	return `{"connection": {
		"authMethod": "access-token",
		"parameters": ` + parameters + `,
		"secrets": {"access-token": "` + testAccessTokenValue + `"}
	}` + extra + `}`
}

// defaultAPISettings returns the API settings of a document of the access-token method with
// nothing else set.
func defaultAPISettings() apiSettings {
	return apiSettings{
		URL:         "https://api.bitbucket.org",
		AccessToken: testAccessTokenValue,
		HTTPTimeout: 30 * time.Second,
	}
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		Connection:  Connection{Parameters: ConnectionParameters{APIURL: "https://api.bitbucket.org"}},
		HTTPTimeout: settings.Duration(30 * time.Second),
		Webhook:     WebhookConfig{Path: "/bitbucket/webhook"},
	}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	tokenFile := filepath.Join(t.TempDir(), "api-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("my-file-token\n"), 0o600))
	tokenFileJSON, err := json.Marshal(tokenFile)
	require.NoError(t, err)

	withAPI := func(change func(*apiSettings)) apiSettings {
		api := defaultAPISettings()
		change(&api)
		return api
	}
	defaultWebhook := webhookSettings{WebhookPath: "/bitbucket/webhook"}

	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
	}{
		"access-token defaults": {
			document:         accessTokenDocument(`{}`, ""),
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"access-token without parameters": {
			document:         `{"connection": {"authMethod": "access-token", "secrets": {"access-token": "` + testAccessTokenValue + `"}}}`,
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"api-token": {
			document: `{"connection": {
				"authMethod": "api-token",
				"parameters": {"username": "my-user"},
				"secrets": {"api-token": "` + testAPITokenValue + `"}
			}}`,
			expectedSettings: sourceSettings{
				API: withAPI(func(api *apiSettings) {
					api.AccessToken = ""
					api.APIUsername = testUsername
					api.APIToken = testAPITokenValue
				}),
				Webhook: defaultWebhook,
			},
		},
		"trailing slashes are trimmed from the api url": {
			document:         accessTokenDocument(`{"api-url": "https://api.bitbucket.org//"}`, ""),
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"a path in the api url is kept": {
			document: accessTokenDocument(`{"api-url": "https://proxy.example.com/bitbucket/"}`, ""),
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *apiSettings) { api.URL = "https://proxy.example.com/bitbucket" }),
				Webhook: defaultWebhook,
			},
		},
		"every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "bitbucket-my-workspace",
					"title": "Bitbucket of my-workspace",
					"description": "The Bitbucket workspace of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "api-token",
					"parameters": {"api-url": "https://bitbucket.example.com", "username": "my-user"},
					"secrets": {"api-token": {"type": "file", "path": ` + string(tokenFileJSON) + `}}
				},
				"workspace": "my-workspace",
				"httpTimeout": "15s",
				"webhook": {"path": "/webhook/custom", "secret": "my-webhook-secret"}
			}`,
			expectedSettings: sourceSettings{
				API: apiSettings{
					URL:         "https://bitbucket.example.com",
					APIUsername: testUsername,
					APIToken:    "my-file-token",
					HTTPTimeout: 15 * time.Second,
					Workspace:   testWorkspace,
				},
				Webhook: webhookSettings{WebhookPath: "/webhook/custom", WebhookSecret: testWebhookSecret},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, tc.document)
			for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync} {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}
			assert.Equal(t, tc.expectedSettings, cfg.resolve())
		})
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	modify := func(cfg Config, change func(*Config)) Config {
		change(&cfg)
		return cfg
	}
	withAPIURL := func(rawURL string) Config {
		return modify(accessTokenConfig(t), func(cfg *Config) { cfg.Connection.Parameters.APIURL = rawURL })
	}
	fieldErrors := func(path, message string) []settings.FieldError {
		return []settings.FieldError{{Path: path, Message: message}}
	}
	urlError := func(message string) []settings.FieldError {
		return fieldErrors("/source/connection/parameters/api-url", message)
	}
	versionError := urlError("must be the root URL of the REST API, without its version path")
	timeoutError := fieldErrors("/source/httpTimeout", "must be a positive duration")

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid access-token": {
			config: accessTokenConfig(t),
		},
		"valid api-token": {
			config: apiTokenConfig(t),
		},
		"nothing set": {
			config: Config{Webhook: WebhookConfig{Secret: secretRef(t, testWebhookSecret)}},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be one of access-token or api-token"},
				{Path: "/source/connection/parameters/api-url", Message: "required"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"unknown method": {
			config:         modify(accessTokenConfig(t), func(cfg *Config) { cfg.Connection.AuthMethod = "pat" }),
			expectedErrors: fieldErrors("/source/connection/authMethod", "must be one of access-token or api-token"),
		},
		"access-token without its token": {
			config:         modify(accessTokenConfig(t), func(cfg *Config) { cfg.Connection.Secrets.AccessToken = secret.Ref{} }),
			expectedErrors: fieldErrors("/source/connection/secrets/access-token", "required"),
		},
		"access-token with an empty token": {
			config:         modify(accessTokenConfig(t), func(cfg *Config) { cfg.Connection.Secrets.AccessToken = secretRef(t, "") }),
			expectedErrors: fieldErrors("/source/connection/secrets/access-token", "required"),
		},
		"access-token with the fields of api-token": {
			config: modify(accessTokenConfig(t), func(cfg *Config) {
				cfg.Connection.Parameters.Username = testUsername
				cfg.Connection.Secrets.APIToken = secretRef(t, testAPITokenValue)
			}),
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/username", Message: "not allowed"},
				{Path: "/source/connection/secrets/api-token", Message: "not allowed"},
			},
		},
		"access-token with an empty api token": {
			config:         modify(accessTokenConfig(t), func(cfg *Config) { cfg.Connection.Secrets.APIToken = secretRef(t, "") }),
			expectedErrors: fieldErrors("/source/connection/secrets/api-token", "not allowed"),
		},
		"api-token without its username": {
			config:         modify(apiTokenConfig(t), func(cfg *Config) { cfg.Connection.Parameters.Username = "" }),
			expectedErrors: fieldErrors("/source/connection/parameters/username", "required"),
		},
		"api-token without its token": {
			config:         modify(apiTokenConfig(t), func(cfg *Config) { cfg.Connection.Secrets.APIToken = secret.Ref{} }),
			expectedErrors: fieldErrors("/source/connection/secrets/api-token", "required"),
		},
		"api-token with the access token": {
			config:         modify(apiTokenConfig(t), func(cfg *Config) { cfg.Connection.Secrets.AccessToken = secretRef(t, testAccessTokenValue) }),
			expectedErrors: fieldErrors("/source/connection/secrets/access-token", "not allowed"),
		},
		"api-token with nothing": {
			config: modify(apiTokenConfig(t), func(cfg *Config) {
				cfg.Connection.Parameters.Username = ""
				cfg.Connection.Secrets.APIToken = secret.Ref{}
			}),
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/username", Message: "required"},
				{Path: "/source/connection/secrets/api-token", Message: "required"},
			},
		},
		"empty api url":                      {config: withAPIURL(""), expectedErrors: urlError("required")},
		"api url with a path":                {config: withAPIURL("https://proxy.example.com/bitbucket")},
		"api url with an explicit port":      {config: withAPIURL("http://bitbucket.example.com:8080")},
		"api url without scheme":             {config: withAPIURL("api.bitbucket.org"), expectedErrors: urlError("must use the http or https scheme")},
		"api url with a non-http scheme":     {config: withAPIURL("ftp://api.bitbucket.org"), expectedErrors: urlError("must use the http or https scheme")},
		"api url without host":               {config: withAPIURL("https:///2.0"), expectedErrors: urlError("must include a host")},
		"api url with user information":      {config: withAPIURL("https://someone@api.bitbucket.org"), expectedErrors: urlError("must not include user information")},
		"api url with a query":               {config: withAPIURL("https://api.bitbucket.org?a=b"), expectedErrors: urlError("must not include a query or a fragment")},
		"api url with a fragment":            {config: withAPIURL("https://api.bitbucket.org#top"), expectedErrors: urlError("must not include a query or a fragment")},
		"unparsable api url":                 {config: withAPIURL("https://api.bitbucket.org:port"), expectedErrors: urlError("not a valid URL")},
		"api url of the version":             {config: withAPIURL("https://api.bitbucket.org/2.0"), expectedErrors: versionError},
		"api url of the version with slash":  {config: withAPIURL("https://api.bitbucket.org/2.0/"), expectedErrors: versionError},
		"api url of the version below path":  {config: withAPIURL("https://proxy.example.com/bitbucket/2.0"), expectedErrors: versionError},
		"api url below the version":          {config: withAPIURL("https://api.bitbucket.org/2.0/repositories"), expectedErrors: versionError},
		"invalid api url of the version":     {config: withAPIURL("https://someone@api.bitbucket.org/2.0"), expectedErrors: urlError("must not include user information")},
		"api url with a path ending in 2.0":  {config: withAPIURL("https://proxy.example.com/v12.0")},
		"api url with a path starting 2.0":   {config: withAPIURL("https://proxy.example.com/2.01")},
		"zero http timeout":                  {config: modify(accessTokenConfig(t), func(cfg *Config) { cfg.HTTPTimeout = 0 }), expectedErrors: timeoutError},
		"negative http timeout":              {config: modify(accessTokenConfig(t), func(cfg *Config) { cfg.HTTPTimeout = settings.Duration(-time.Second) }), expectedErrors: timeoutError},
		"empty workspace reads every one":    {config: modify(accessTokenConfig(t), func(cfg *Config) { cfg.Workspace = "" })},
		"webhook path not checked":           {config: modify(accessTokenConfig(t), func(cfg *Config) { cfg.Webhook.Path = "bitbucket/webhook" })},
		"api-token with registry metadata":   {config: modify(apiTokenConfig(t), func(cfg *Config) { cfg.Connection.Name = "bitbucket-my-workspace" })},
		"access-token with a custom api url": {config: modify(accessTokenConfig(t), func(cfg *Config) { cfg.Connection.Parameters.APIURL = "https://bitbucket.example.com" })},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range allModes {
				err := tc.config.Validate(mode)
				if tc.expectedErrors == nil {
					require.NoError(t, err, "mode %q", mode)
					continue
				}
				require.Error(t, err)
				assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "errors name the fields in mode %q", mode)
				assert.NotContains(t, err.Error(), testAccessTokenValue, "errors never contain a secret")
				assert.NotContains(t, err.Error(), testAPITokenValue, "errors never contain a secret")
				assert.NotContains(t, err.Error(), "example.com", "errors never contain a value")
				assert.NotContains(t, err.Error(), testUsername, "errors never contain a value")
			}
		})
	}
}

func TestConfigValidateWebhookSecret(t *testing.T) {
	t.Parallel()

	for name, cfg := range map[string]Config{
		"access-token": accessTokenConfig(t),
		"api-token":    apiTokenConfig(t),
	} {
		cfg.Webhook.Secret = secret.Ref{}
		for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync} {
			require.NoError(t, cfg.Validate(mode), "%s: the webhook secret is not needed in mode %q", name, mode)
		}

		err := cfg.Validate(settings.ModeRun)
		require.ErrorIs(t, err, settings.ErrMissingSetting, name)
		assert.Equal(t, []settings.FieldError{
			{Path: "/source/webhook/secret", Message: "required in run mode"},
		}, settings.FieldErrors(err), name)

		cfg.Webhook.Secret = secretRef(t, "")
		assert.Equal(t, []settings.FieldError{
			{Path: "/source/webhook/secret", Message: "required in run mode"},
		}, settings.FieldErrors(cfg.Validate(settings.ModeRun)), "%s: an empty secret is no secret", name)
	}
}

func TestConfigValidateErrorKinds(t *testing.T) {
	t.Parallel()

	missing := DefaultConfig().Validate(settings.ModeSync)
	require.ErrorIs(t, missing, settings.ErrInvalidSetting, "an unknown authentication method is an invalid setting")
	assert.NotErrorIs(t, missing, settings.ErrMissingSetting)

	cfg := apiTokenConfig(t)
	cfg.Connection.Parameters.Username = ""
	require.ErrorIs(t, cfg.Validate(settings.ModeSync), settings.ErrMissingSetting)

	cfg = accessTokenConfig(t)
	cfg.HTTPTimeout = 0
	invalid := cfg.Validate(settings.ModeSync)
	require.ErrorIs(t, invalid, settings.ErrInvalidSetting)
	assert.NotErrorIs(t, invalid, settings.ErrMissingSetting)
}

func TestConfigValidateUnresolvedSecret(t *testing.T) {
	t.Parallel()

	cfg := decodeConfigWithoutResolving(t, `{
		"connection": {
			"authMethod": "api-token",
			"parameters": {"username": "my-user"},
			"secrets": {"api-token": {"type": "file", "path": "/var/run/secrets/ibdm/bitbucket-api-token"}}
		},
		"webhook": {"secret": {"type": "env", "key": "MY_WEBHOOK_SECRET"}}
	}`)

	err := cfg.Validate(settings.ModeRun)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/connection/secrets/api-token", Message: "required"},
		{Path: "/source/webhook/secret", Message: "required in run mode"},
	}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
	assert.NotContains(t, err.Error(), "MY_WEBHOOK_SECRET", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		`{"connection": {"authMethod": "access-token", "parameters": {"base-url": "https://bitbucket.example.com"}}}`,
		`{"connection": {"authMethod": "access-token", "secrets": {"token": "my-access-token"}}}`,
		`{"webhook": {"token": "my-webhook-secret"}}`,
		`{"pageSize": 100}`,
	} {
		cfg := DefaultConfig()
		require.Error(t, settings.DecodeStrict([]byte(document), &cfg), document)
	}
}

func TestMissingSecretError(t *testing.T) {
	t.Parallel()

	err := webhookSettings{}.missingSecretError()
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	assert.EqualError(t, err, "missing setting: /source/webhook/secret: required in run mode", "a document names the field")
}
