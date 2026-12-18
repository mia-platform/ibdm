// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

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
	testOrganizationURL = "https://dev.azure.com/my-org"
	testWebhookUser     = "my-user"
	testWebhookPassword = "my-webhook-password"
)

// secretRef returns a secret.Ref holding value, as a plain string in a document decodes to.
func secretRef(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

// validConfig returns a configuration with every field set, valid in every mode.
func validConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodPAT
	cfg.Connection.Parameters.OrganizationURL = testOrganizationURL
	cfg.Connection.Secrets.PersonalToken = secretRef(t, testPersonalToken)
	cfg.Webhook.User = testWebhookUser
	cfg.Webhook.Password = secretRef(t, testWebhookPassword)
	return cfg
}

// decodeConfig decodes document, a source block without its type, over the defaults and resolves
// its secrets, as the configuration loader does.
func decodeConfig(t *testing.T, document string) Config {
	t.Helper()

	cfg := DefaultConfig()
	require.NoError(t, settings.DecodeStrict([]byte(document), &cfg))
	require.NoError(t, settings.ResolveSecrets(&cfg))
	return cfg
}

// patDocument returns a source block with parameters as the parameters of its connection, the
// personal access token, and extra fields added to the source block.
func patDocument(parameters, extra string) string {
	if extra != "" {
		extra = ", " + extra
	}
	return `{"connection": {
		"authMethod": "pat",
		"parameters": ` + parameters + `,
		"secrets": {"personal-token": "` + testPersonalToken + `"}
	}` + extra + `}`
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		HTTPTimeout: settings.Duration(30 * time.Second),
		Webhook:     WebhookConfig{Path: "/azure-devops/webhook"},
	}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	tokenFile := filepath.Join(t.TempDir(), "personal-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("my-file-token\n"), 0o600))
	tokenFileJSON, err := json.Marshal(tokenFile)
	require.NoError(t, err)

	defaultAPI := apiSettings{
		OrganizationURL: testOrganizationURL,
		PersonalToken:   testPersonalToken,
		HTTPTimeout:     30 * time.Second,
	}
	defaultWebhook := webhookSettings{WebhookPath: "/azure-devops/webhook"}

	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
	}{
		"defaults": {
			document:         patDocument(`{"organization-url": "`+testOrganizationURL+`"}`, ""),
			expectedSettings: sourceSettings{API: defaultAPI, Webhook: defaultWebhook},
		},
		"the organization url is used as written": {
			document: patDocument(`{"organization-url": "https://devops.example.com/tfs/DefaultCollection/"}`, ""),
			expectedSettings: sourceSettings{
				API: apiSettings{
					OrganizationURL: "https://devops.example.com/tfs/DefaultCollection/",
					PersonalToken:   testPersonalToken,
					HTTPTimeout:     30 * time.Second,
				},
				Webhook: defaultWebhook,
			},
		},
		"connection without parameters and secrets": {
			document: `{"connection": {"authMethod": "pat"}}`,
			expectedSettings: sourceSettings{
				API:     apiSettings{HTTPTimeout: 30 * time.Second},
				Webhook: defaultWebhook,
			},
		},
		"every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "azure-devops-my-org",
					"title": "Azure DevOps of my-org",
					"description": "The Azure DevOps organization of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "pat",
					"parameters": {"organization-url": "https://my-org.visualstudio.com"},
					"secrets": {"personal-token": {"type": "file", "path": ` + string(tokenFileJSON) + `}}
				},
				"httpTimeout": "15s",
				"webhook": {"path": "/webhook/custom", "user": "my-user", "password": "my-webhook-password"}
			}`,
			expectedSettings: sourceSettings{
				API: apiSettings{
					OrganizationURL: "https://my-org.visualstudio.com",
					PersonalToken:   "my-file-token",
					HTTPTimeout:     15 * time.Second,
				},
				Webhook: webhookSettings{
					WebhookPath:     "/webhook/custom",
					WebhookUser:     testWebhookUser,
					WebhookPassword: testWebhookPassword,
				},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, tc.document)
			require.NoError(t, cfg.Validate(settings.ModeNone))
			assert.Equal(t, tc.expectedSettings, cfg.resolve())
		})
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	modify := func(change func(*Config)) Config {
		cfg := validConfig(t)
		change(&cfg)
		return cfg
	}
	fieldErrors := func(path, message string) []settings.FieldError {
		return []settings.FieldError{{Path: path, Message: message}}
	}

	testCases := map[string]struct {
		config Config
		// expectedErrors are the errors in every mode, added to the ones of the mode.
		expectedErrors     []settings.FieldError
		expectedSyncErrors []settings.FieldError
		expectedRunErrors  []settings.FieldError
	}{
		"valid": {
			config: validConfig(t),
		},
		"nothing set": {
			config: Config{},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be pat"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
			expectedSyncErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/organization-url", Message: "required in sync mode"},
				{Path: "/source/connection/secrets/personal-token", Message: "required in sync mode"},
			},
		},
		"unknown method": {
			config:         modify(func(cfg *Config) { cfg.Connection.AuthMethod = "basic" }),
			expectedErrors: fieldErrors("/source/connection/authMethod", "must be pat"),
		},
		"no organization url": {
			config:             modify(func(cfg *Config) { cfg.Connection.Parameters.OrganizationURL = "" }),
			expectedSyncErrors: fieldErrors("/source/connection/parameters/organization-url", "required in sync mode"),
		},
		"no personal token": {
			config:             modify(func(cfg *Config) { cfg.Connection.Secrets.PersonalToken = secret.Ref{} }),
			expectedSyncErrors: fieldErrors("/source/connection/secrets/personal-token", "required in sync mode"),
		},
		"empty personal token": {
			config:             modify(func(cfg *Config) { cfg.Connection.Secrets.PersonalToken = secretRef(t, "") }),
			expectedSyncErrors: fieldErrors("/source/connection/secrets/personal-token", "required in sync mode"),
		},
		"invalid organization url": {
			config:         modify(func(cfg *Config) { cfg.Connection.Parameters.OrganizationURL = "ftp://dev.azure.com/my-org" }),
			expectedErrors: fieldErrors("/source/connection/parameters/organization-url", "must use the http or https scheme"),
		},
		"zero timeout": {
			config:         modify(func(cfg *Config) { cfg.HTTPTimeout = 0 }),
			expectedErrors: fieldErrors("/source/httpTimeout", "must be a positive duration"),
		},
		"webhook user without a password": {
			config:            modify(func(cfg *Config) { cfg.Webhook.Password = secret.Ref{} }),
			expectedRunErrors: fieldErrors("/source/webhook/password", "required in run mode when user is set"),
		},
		"webhook user with an empty password": {
			config:            modify(func(cfg *Config) { cfg.Webhook.Password = secretRef(t, "") }),
			expectedRunErrors: fieldErrors("/source/webhook/password", "required in run mode when user is set"),
		},
		"webhook password without a user": {
			config: modify(func(cfg *Config) { cfg.Webhook.User = "" }),
		},
		"no webhook authentication": {
			config: modify(func(cfg *Config) {
				cfg.Webhook.User = ""
				cfg.Webhook.Password = secret.Ref{}
			}),
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			expected := map[settings.Mode][]settings.FieldError{
				settings.ModeNone: tc.expectedErrors,
				settings.ModeSync: append(append([]settings.FieldError{}, tc.expectedErrors...), tc.expectedSyncErrors...),
				settings.ModeRun:  append(append([]settings.FieldError{}, tc.expectedErrors...), tc.expectedRunErrors...),
			}
			for mode, expectedErrors := range expected {
				err := tc.config.Validate(mode)
				if len(expectedErrors) == 0 {
					require.NoError(t, err, "mode %q", mode)
					continue
				}
				assert.Equal(t, expectedErrors, settings.FieldErrors(err), "mode %q", mode)
				assert.NotContains(t, err.Error(), testPersonalToken, "errors never contain a secret")
			}
		})
	}
}

func TestOrganizationURLProblem(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		rawURL          string
		expectedMessage string
	}{
		"organization on Azure DevOps Services": {
			rawURL: "https://dev.azure.com/my-org",
		},
		"organization with a trailing slash": {
			rawURL: "https://dev.azure.com/my-org/",
		},
		"organization host": {
			rawURL: "https://my-org.visualstudio.com",
		},
		"collection of Azure DevOps Server": {
			rawURL: "https://devops.example.com/tfs/DefaultCollection",
		},
		"server with a port over http": {
			rawURL: "http://devops.example.com:8080/DefaultCollection",
		},
		"project below the organization is accepted": {
			rawURL: "https://dev.azure.com/my-org/my-project",
		},
		"Azure DevOps Services without the organization": {
			rawURL:          "https://dev.azure.com/",
			expectedMessage: "must include the organization",
		},
		"Azure DevOps Services host in another case": {
			rawURL:          "https://Dev.Azure.com",
			expectedMessage: "must include the organization",
		},
		"REST API of the organization": {
			rawURL:          "https://dev.azure.com/my-org/_apis",
			expectedMessage: "must be the URL of the organization, not of its REST API",
		},
		"REST API path of a collection, in another case": {
			rawURL:          "https://devops.example.com/tfs/DefaultCollection/_APIS/git/",
			expectedMessage: "must be the URL of the organization, not of its REST API",
		},
		"not a URL": {
			rawURL:          "https://dev.azure.com/%zz",
			expectedMessage: "not a valid URL",
		},
		"no scheme": {
			rawURL:          "dev.azure.com/my-org",
			expectedMessage: "must use the http or https scheme",
		},
		"no host": {
			rawURL:          "https:///my-org",
			expectedMessage: "must include a host",
		},
		"user information": {
			rawURL:          "https://someone@dev.azure.com/my-org",
			expectedMessage: "must not include user information",
		},
		"query": {
			rawURL:          "https://dev.azure.com/my-org?api-version=7.1",
			expectedMessage: "must not include a query or a fragment",
		},
		"fragment": {
			rawURL:          "https://dev.azure.com/my-org#top",
			expectedMessage: "must not include a query or a fragment",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.expectedMessage, organizationURLProblem(tc.rawURL))
		})
	}
}

func TestSettingsErrorsFromDocument(t *testing.T) {
	t.Parallel()

	t.Run("sync without the organization url", func(t *testing.T) {
		t.Parallel()

		err := apiSettings{PersonalToken: testPersonalToken}.syncError()
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "missing setting: /source/connection/parameters/organization-url: required in sync mode")
	})

	t.Run("sync without the personal token", func(t *testing.T) {
		t.Parallel()

		err := apiSettings{OrganizationURL: testOrganizationURL}.syncError()
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "missing setting: /source/connection/secrets/personal-token: required in sync mode")
	})

	t.Run("webhook user without a password", func(t *testing.T) {
		t.Parallel()

		err := webhookSettings{WebhookUser: testWebhookUser}.webhookError()
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "missing setting: /source/webhook/password: required in run mode when user is set")
	})

	t.Run("complete settings", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, apiSettings{OrganizationURL: testOrganizationURL, PersonalToken: testPersonalToken}.syncError())
		require.NoError(t, webhookSettings{}.webhookError())
		require.NoError(t, webhookSettings{WebhookPassword: testWebhookPassword}.webhookError())
	})
}
