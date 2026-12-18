// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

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
	"github.com/mia-platform/ibdm/internal/source/console/service"
)

const (
	testEndpoint      = "https://console.example.com/api"
	testAuthEndpoint  = "https://console.example.com/api/m2m/oauth/token"
	testClientID      = "my-client"
	testClientSecret  = "my-client-secret"
	testWebhookSecret = "my-webhook-secret"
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

// noneConfig returns a configuration of the none method with the Console API at endpoint and no
// webhook secret, valid in sync mode.
func noneConfig(t *testing.T, endpoint string) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodNone
	cfg.Connection.Parameters.Endpoint = endpoint
	return cfg
}

// clientCredentialsConfig returns a configuration of the client-credentials method with the
// webhook secret, valid in every mode.
func clientCredentialsConfig(t *testing.T) Config {
	t.Helper()

	cfg := noneConfig(t, testEndpoint)
	cfg.Connection.AuthMethod = AuthMethodClientCredentials
	cfg.Connection.Parameters.ClientID = testClientID
	cfg.Connection.Secrets.ClientSecret = secretRef(t, testClientSecret)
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

// clientCredentialsDocument returns a source block of the client-credentials method with
// parameters added to the parameters of its connection, after the endpoint and the client id, and
// extra fields added to the source block.
func clientCredentialsDocument(parameters, extra string) string {
	if parameters != "" {
		parameters = ", " + parameters
	}
	if extra != "" {
		extra = ", " + extra
	}
	return `{"connection": {
		"authMethod": "client-credentials",
		"parameters": {"endpoint": "` + testEndpoint + `", "client-id": "` + testClientID + `"` + parameters + `},
		"secrets": {"client-secret": "` + testClientSecret + `"}
	}` + extra + `}`
}

// defaultAPISettings returns the settings of the Console API of a document of the
// client-credentials method with nothing else set.
func defaultAPISettings() service.Settings {
	return service.Settings{
		Endpoint:     testEndpoint,
		AuthEndpoint: testAuthEndpoint,
		ClientID:     testClientID,
		ClientSecret: testClientSecret,
		HTTPTimeout:  30 * time.Second,
	}
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		HTTPTimeout: settings.Duration(30 * time.Second),
		Webhook:     WebhookConfig{Path: "/console/webhook"},
	}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	secretFile := filepath.Join(t.TempDir(), "client-secret")
	require.NoError(t, os.WriteFile(secretFile, []byte("my-file-secret\n"), 0o600))
	secretFileJSON, err := json.Marshal(secretFile)
	require.NoError(t, err)

	withAPI := func(change func(*service.Settings)) service.Settings {
		api := defaultAPISettings()
		change(&api)
		return api
	}
	defaultWebhook := webhookSettings{WebhookPath: "/console/webhook"}
	noneAPI := service.Settings{Endpoint: testEndpoint, AuthEndpoint: testAuthEndpoint, HTTPTimeout: 30 * time.Second}

	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
	}{
		"client-credentials defaults": {
			document:         clientCredentialsDocument("", ""),
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"none": {
			document:         `{"connection": {"authMethod": "none", "parameters": {"endpoint": "` + testEndpoint + `"}}}`,
			expectedSettings: sourceSettings{API: noneAPI, Webhook: defaultWebhook},
		},
		"none with an auth endpoint keeps it": {
			document: `{"connection": {"authMethod": "none", "parameters": {"endpoint": "` + testEndpoint + `", "auth-endpoint": "https://auth.example.com/oauth/token"}}}`,
			expectedSettings: sourceSettings{
				API:     service.Settings{Endpoint: testEndpoint, AuthEndpoint: "https://auth.example.com/oauth/token", HTTPTimeout: 30 * time.Second},
				Webhook: defaultWebhook,
			},
		},
		"trailing slashes are trimmed from the endpoint before the auth endpoint is derived": {
			document: `{"connection": {
				"authMethod": "client-credentials",
				"parameters": {"endpoint": "https://console.example.com/api//", "client-id": "my-client"},
				"secrets": {"client-secret": "` + testClientSecret + `"}
			}}`,
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook},
		},
		"the auth endpoint is used as written": {
			document: clientCredentialsDocument(`"auth-endpoint": "https://auth.example.com/oauth/token/"`, ""),
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *service.Settings) { api.AuthEndpoint = "https://auth.example.com/oauth/token/" }),
				Webhook: defaultWebhook,
			},
		},
		"every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "console-my-org",
					"title": "Console of my-org",
					"description": "The Console of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "client-credentials",
					"parameters": {
						"endpoint": "http://console.example.com:8080/api",
						"auth-endpoint": "https://auth.example.com/oauth/token",
						"client-id": "my-client"
					},
					"secrets": {"client-secret": {"type": "file", "path": ` + string(secretFileJSON) + `}}
				},
				"httpTimeout": "15s",
				"webhook": {"path": "/webhook/custom", "secret": "my-webhook-secret"}
			}`,
			expectedSettings: sourceSettings{
				API: service.Settings{
					Endpoint:     "http://console.example.com:8080/api",
					AuthEndpoint: "https://auth.example.com/oauth/token",
					ClientID:     testClientID,
					ClientSecret: "my-file-secret",
					HTTPTimeout:  15 * time.Second,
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
	withEndpoint := func(rawURL string) Config {
		return modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Connection.Parameters.Endpoint = rawURL })
	}
	withAuthEndpoint := func(rawURL string) Config {
		return modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Connection.Parameters.AuthEndpoint = rawURL })
	}
	fieldErrors := func(path, message string) []settings.FieldError {
		return []settings.FieldError{{Path: path, Message: message}}
	}
	endpointError := func(message string) []settings.FieldError {
		return fieldErrors("/source/connection/parameters/endpoint", message)
	}
	authEndpointError := func(message string) []settings.FieldError {
		return fieldErrors("/source/connection/parameters/auth-endpoint", message)
	}
	none := modify(noneConfig(t, testEndpoint), func(cfg *Config) { cfg.Webhook.Secret = secretRef(t, testWebhookSecret) })

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid client-credentials": {
			config: clientCredentialsConfig(t),
		},
		"valid none": {
			config: none,
		},
		"nothing set": {
			config: Config{Webhook: WebhookConfig{Secret: secretRef(t, testWebhookSecret)}},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be one of client-credentials or none"},
				{Path: "/source/connection/parameters/endpoint", Message: "required"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
				{Path: "/source/webhook/path", Message: "must start with /"},
			},
		},
		"unknown method": {
			config:         modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Connection.AuthMethod = "pat" }),
			expectedErrors: fieldErrors("/source/connection/authMethod", "must be one of client-credentials or none"),
		},
		"client-credentials without its client id": {
			config:         modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Connection.Parameters.ClientID = "" }),
			expectedErrors: fieldErrors("/source/connection/parameters/client-id", "required"),
		},
		"client-credentials without its client secret": {
			config:         modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Connection.Secrets.ClientSecret = secret.Ref{} }),
			expectedErrors: fieldErrors("/source/connection/secrets/client-secret", "required"),
		},
		"client-credentials with an empty client secret": {
			config:         modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Connection.Secrets.ClientSecret = secretRef(t, "") }),
			expectedErrors: fieldErrors("/source/connection/secrets/client-secret", "required"),
		},
		"client-credentials with nothing": {
			config: modify(clientCredentialsConfig(t), func(cfg *Config) {
				cfg.Connection.Parameters.ClientID = ""
				cfg.Connection.Secrets.ClientSecret = secret.Ref{}
			}),
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/client-id", Message: "required"},
				{Path: "/source/connection/secrets/client-secret", Message: "required"},
			},
		},
		"none with the fields of client-credentials": {
			config: modify(none, func(cfg *Config) {
				cfg.Connection.Parameters.ClientID = testClientID
				cfg.Connection.Secrets.ClientSecret = secretRef(t, testClientSecret)
			}),
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/client-id", Message: "not allowed"},
				{Path: "/source/connection/secrets/client-secret", Message: "not allowed"},
			},
		},
		"none with an empty client secret": {
			config:         modify(none, func(cfg *Config) { cfg.Connection.Secrets.ClientSecret = secretRef(t, "") }),
			expectedErrors: fieldErrors("/source/connection/secrets/client-secret", "not allowed"),
		},
		"none with an auth endpoint": {
			config: modify(none, func(cfg *Config) { cfg.Connection.Parameters.AuthEndpoint = "https://auth.example.com/oauth/token" }),
		},
		"empty endpoint":                     {config: withEndpoint(""), expectedErrors: endpointError("required")},
		"endpoint with an explicit port":     {config: withEndpoint("http://console.example.com:8080/api")},
		"endpoint without a path":            {config: withEndpoint("https://console.example.com")},
		"endpoint without scheme":            {config: withEndpoint("console.example.com/api"), expectedErrors: endpointError("must use the http or https scheme")},
		"endpoint with a non-http scheme":    {config: withEndpoint("ftp://console.example.com/api"), expectedErrors: endpointError("must use the http or https scheme")},
		"endpoint without host":              {config: withEndpoint("https:///api"), expectedErrors: endpointError("must include a host")},
		"endpoint with user information":     {config: withEndpoint("https://someone@console.example.com/api"), expectedErrors: endpointError("must not include user information")},
		"endpoint with a query":              {config: withEndpoint("https://console.example.com/api?a=b"), expectedErrors: endpointError("must not include a query or a fragment")},
		"endpoint with a fragment":           {config: withEndpoint("https://console.example.com/api#top"), expectedErrors: endpointError("must not include a query or a fragment")},
		"unparsable endpoint":                {config: withEndpoint("https://console.example.com:port/api"), expectedErrors: endpointError("not a valid URL")},
		"auth endpoint":                      {config: withAuthEndpoint("https://auth.example.com/oauth/token")},
		"auth endpoint with a non-http one":  {config: withAuthEndpoint("ftp://auth.example.com/oauth/token"), expectedErrors: authEndpointError("must use the http or https scheme")},
		"auth endpoint without host":         {config: withAuthEndpoint("https:///oauth/token"), expectedErrors: authEndpointError("must include a host")},
		"auth endpoint with user info":       {config: withAuthEndpoint("https://someone@auth.example.com/oauth/token"), expectedErrors: authEndpointError("must not include user information")},
		"auth endpoint with a query":         {config: withAuthEndpoint("https://auth.example.com/oauth/token?a=b"), expectedErrors: authEndpointError("must not include a query or a fragment")},
		"unparsable auth endpoint":           {config: withAuthEndpoint("https://auth.example.com:port/oauth/token"), expectedErrors: authEndpointError("not a valid URL")},
		"zero timeout":                       {config: modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.HTTPTimeout = 0 }), expectedErrors: fieldErrors("/source/httpTimeout", "must be a positive duration")},
		"negative timeout":                   {config: modify(none, func(cfg *Config) { cfg.HTTPTimeout = settings.Duration(-time.Second) }), expectedErrors: fieldErrors("/source/httpTimeout", "must be a positive duration")},
		"webhook path without a slash":       {config: modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Webhook.Path = "console/webhook" }), expectedErrors: fieldErrors("/source/webhook/path", "must start with /")},
		"client-credentials with metadata":   {config: modify(clientCredentialsConfig(t), func(cfg *Config) { cfg.Connection.Name = "console-my-org" })},
		"none with an endpoint with a slash": {config: modify(none, func(cfg *Config) { cfg.Connection.Parameters.Endpoint = "https://console.example.com/api/" })},
		"endpoint of the backend group":      {config: withEndpoint("https://console.example.com/api/backend"), expectedErrors: endpointError("must be the URL of the Console API, not of one of its paths")},
		"backend group with a slash":         {config: withEndpoint("https://console.example.com/api/backend/"), expectedErrors: endpointError("must be the URL of the Console API, not of one of its paths")},
		"endpoint of the token endpoint":     {config: withEndpoint("https://console.example.com/api/m2m/oauth/token"), expectedErrors: endpointError("must be the URL of the Console API, not of one of its paths")},
		"upper-case tenants group endpoint":  {config: withEndpoint("https://console.example.com/API/Tenants"), expectedErrors: endpointError("must be the URL of the Console API, not of one of its paths")},
		"endpoint of the user group":         {config: withEndpoint("https://console.example.com/api/user"), expectedErrors: endpointError("must be the URL of the Console API, not of one of its paths")},
		"endpoint with the api path":         {config: withEndpoint("https://console.example.com/api")},
		"endpoint with a custom prefix":      {config: withEndpoint("https://console.example.com/console/api")},
		"endpoint with an unknown segment":   {config: withEndpoint("https://console.example.com/api/v1")},
		"endpoint with a longer segment":     {config: withEndpoint("https://console.example.com/backends")},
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
				assert.NotContains(t, err.Error(), testClientSecret, "errors never contain a secret")
				assert.NotContains(t, err.Error(), "example.com", "errors never contain a value")
				assert.NotContains(t, err.Error(), testClientID, "errors never contain a value")
			}
		})
	}
}

func TestConfigValidateWebhookSecret(t *testing.T) {
	t.Parallel()

	for name, cfg := range map[string]Config{
		"client-credentials": clientCredentialsConfig(t),
		"none":               noneConfig(t, testEndpoint),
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

	unknownMethod := noneConfig(t, testEndpoint)
	unknownMethod.Connection.AuthMethod = ""
	invalid := unknownMethod.Validate(settings.ModeSync)
	require.ErrorIs(t, invalid, settings.ErrInvalidSetting, "an unknown authentication method is an invalid setting")
	assert.NotErrorIs(t, invalid, settings.ErrMissingSetting)

	cfg := clientCredentialsConfig(t)
	cfg.Connection.Parameters.ClientID = ""
	require.ErrorIs(t, cfg.Validate(settings.ModeSync), settings.ErrMissingSetting)

	cfg = noneConfig(t, "")
	missing := cfg.Validate(settings.ModeSync)
	require.ErrorIs(t, missing, settings.ErrMissingSetting)
	assert.NotErrorIs(t, missing, settings.ErrInvalidSetting)
}

func TestConfigValidateUnresolvedSecret(t *testing.T) {
	t.Parallel()

	cfg := decodeConfigWithoutResolving(t, `{
		"connection": {
			"authMethod": "client-credentials",
			"parameters": {"endpoint": "https://console.example.com/api", "client-id": "my-client"},
			"secrets": {"client-secret": {"type": "file", "path": "/var/run/secrets/ibdm/console-client-secret"}}
		},
		"webhook": {"secret": {"type": "env", "key": "MY_WEBHOOK_SECRET"}}
	}`)

	err := cfg.Validate(settings.ModeRun)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/connection/secrets/client-secret", Message: "required"},
		{Path: "/source/webhook/secret", Message: "required in run mode"},
	}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
	assert.NotContains(t, err.Error(), "MY_WEBHOOK_SECRET", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		`{"connection": {"authMethod": "none", "parameters": {"base-url": "https://console.example.com"}}}`,
		`{"connection": {"authMethod": "client-credentials", "secrets": {"token": "my-token"}}}`,
		`{"webhook": {"token": "my-webhook-secret"}}`,
		`{"timeout": "30s"}`,
	} {
		cfg := DefaultConfig()
		require.Error(t, settings.DecodeStrict([]byte(document), &cfg), document)
	}
}

func TestMissingSecretError(t *testing.T) {
	t.Parallel()

	err := webhookSettings{}.missingSecretError()
	require.ErrorIs(t, err, ErrWebhookSecretMissing)
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	assert.EqualError(t, err, "webhook secret not configured: missing setting: /source/webhook/secret: required in run mode",
		"a document names the field")
}
