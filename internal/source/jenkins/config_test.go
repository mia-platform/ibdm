// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jenkins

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

// testSecret returns a secret.Ref holding value, as a plain string in a document decodes to.
func testSecret(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

// testConfig returns a valid configuration reaching the controller at url.
func testConfig(t *testing.T, url string) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection = Connection{
		AuthMethod: AuthMethodAPIToken,
		Parameters: ConnectionParameters{URL: url, Username: testUsername},
		Secrets:    ConnectionSecrets{APIToken: testSecret(t, testAPIToken)},
	}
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

	assert.Equal(t, Config{HTTPTimeout: settings.Duration(30 * time.Second)}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	tokenFile := filepath.Join(t.TempDir(), "api-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("my-file-api-token\n"), 0o600))
	tokenFileJSON, err := json.Marshal(tokenFile)
	require.NoError(t, err)

	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
	}{
		"defaults": {
			document: `{
				"connection": {
					"authMethod": "api-token",
					"parameters": {"url": "https://ci.example.com", "username": "my-user"},
					"secrets": {"api-token": "my-api-token"}
				}
			}`,
			expectedSettings: sourceSettings{
				URL:         "https://ci.example.com",
				Username:    "my-user",
				APIToken:    "my-api-token",
				HTTPTimeout: 30 * time.Second,
			},
		},
		"url with path and trailing slash, timeout and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "jenkins-my-org",
					"title": "Jenkins of my-org",
					"description": "The controller of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "api-token",
					"parameters": {"url": "http://ci.example.com:8080/jenkins/", "username": "my-user"},
					"secrets": {"api-token": "my-api-token"}
				},
				"httpTimeout": "10s"
			}`,
			expectedSettings: sourceSettings{
				URL:         "http://ci.example.com:8080/jenkins",
				Username:    "my-user",
				APIToken:    "my-api-token",
				HTTPTimeout: 10 * time.Second,
			},
		},
		"api token read from a file": {
			document: `{
				"connection": {
					"authMethod": "api-token",
					"parameters": {"url": "https://ci.example.com", "username": "my-user"},
					"secrets": {"api-token": {"type": "file", "path": ` + string(tokenFileJSON) + `}}
				}
			}`,
			expectedSettings: sourceSettings{
				URL:         "https://ci.example.com",
				Username:    "my-user",
				APIToken:    "my-file-api-token",
				HTTPTimeout: 30 * time.Second,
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

	withURL := func(url string) Config {
		return testConfig(t, url)
	}
	withTimeout := testConfig(t, "https://ci.example.com")
	withTimeout.HTTPTimeout = 0
	withMethod := testConfig(t, "https://ci.example.com")
	withMethod.Connection.AuthMethod = "basic"

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid": {
			config: withURL("https://ci.example.com/jenkins/"),
		},
		"nothing set": {
			config: DefaultConfig(),
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be api-token"},
				{Path: "/source/connection/parameters/url", Message: "required"},
				{Path: "/source/connection/parameters/username", Message: "required"},
				{Path: "/source/connection/secrets/api-token", Message: "required"},
			},
		},
		"unknown method": {
			config:         withMethod,
			expectedErrors: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be api-token"}},
		},
		"unsupported scheme": {
			config:         withURL("ftp://ci.example.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "must use the http or https scheme"}},
		},
		"relative url": {
			config:         withURL("ci.example.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "must use the http or https scheme"}},
		},
		"url without host": {
			config:         withURL("https:///jenkins"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "must include a host"}},
		},
		"url with user information": {
			config:         withURL("https://someone@ci.example.com"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "must not include user information"}},
		},
		"url with query": {
			config:         withURL("https://ci.example.com?a=b"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "must not include a query or a fragment"}},
		},
		"url with fragment": {
			config:         withURL("https://ci.example.com#top"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "must not include a query or a fragment"}},
		},
		"unparsable url": {
			config:         withURL("https://ci.example.com/%zz"),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/url", Message: "not a valid URL"}},
		},
		"non positive timeout": {
			config:         withTimeout,
			expectedErrors: []settings.FieldError{{Path: "/source/httpTimeout", Message: "must be a positive duration"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync} {
				err := tc.config.Validate(mode)
				if tc.expectedErrors == nil {
					require.NoError(t, err)
					continue
				}
				require.Error(t, err)
				assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "errors name the fields in mode %q", mode)
				assert.NotContains(t, err.Error(), testAPIToken, "errors never contain a secret")
			}
		})
	}
}

func TestConfigValidateErrorKinds(t *testing.T) {
	t.Parallel()

	missing := DefaultConfig().Validate(settings.ModeSync)
	require.ErrorIs(t, missing, settings.ErrMissingSetting)
	require.ErrorIs(t, missing, settings.ErrInvalidSetting, "an unknown authentication method is an invalid setting")

	invalid := testConfig(t, "ftp://ci.example.com").Validate(settings.ModeSync)
	require.ErrorIs(t, invalid, settings.ErrInvalidSetting)
	assert.NotErrorIs(t, invalid, settings.ErrMissingSetting)
}

func TestConfigValidateUnresolvedSecret(t *testing.T) {
	t.Parallel()

	cfg := decodeConfigWithoutResolving(t, `{
		"connection": {
			"authMethod": "api-token",
			"parameters": {"url": "https://ci.example.com", "username": "my-user"},
			"secrets": {"api-token": {"type": "file", "path": "/var/run/secrets/ibdm/api-token"}}
		}
	}`)

	err := cfg.Validate(settings.ModeSync)
	assert.Equal(t, []settings.FieldError{{Path: "/source/connection/secrets/api-token", Message: "required"}}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()
	err := settings.DecodeStrict([]byte(`{"connection": {"authMethod": "api-token", "parameters": {"base-url": "https://ci.example.com"}}}`), &cfg)
	require.Error(t, err)
}
