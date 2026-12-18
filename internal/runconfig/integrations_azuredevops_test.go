// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	azuredevops "github.com/mia-platform/ibdm/internal/source/azure-devops"
)

// azureDevOpsDocument returns a document of the azure-devops integration with connection as its
// connection block and extra fields added to the source block.
func azureDevOpsDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "azure-devops", "connection": ` + connection + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// azureDevOpsConnection returns an azure-devops connection block with the organization URL
// organizationURL and the personal access token token, a literal string.
func azureDevOpsConnection(organizationURL, token string) string {
	return `{"authMethod": "pat", "parameters": {"organization-url": "` + organizationURL + `"}, "secrets": {"personal-token": "` + token + `"}}`
}

func TestLoadAzureDevOpsDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	passwordPath := secretFile(t, "webhook-password", testWebhookValue)
	connection := `{"authMethod": "pat", "parameters": {"organization-url": "https://dev.azure.com/my-org"}, "secrets": {"personal-token": ` + fileSecret(tokenPath) + `}}`
	settingsBlock := `"httpTimeout": "10s", "webhook": {"path": "/webhook/custom", "user": "my-user", "password": ` + fileSecret(passwordPath) + `}`

	for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
		loaded, err := Load(strings.NewReader(azureDevOpsDocument(connection, settingsBlock)), LoadOptions{Mode: mode})
		require.NoError(t, err, "mode %q", mode)
		assert.Equal(t, "azure-devops", loaded.Integration.Name)
		assert.Empty(t, loaded.Warnings)

		cfg, ok := loaded.Source.(*azuredevops.Config)
		require.True(t, ok, "the source block decodes into the configuration of the integration")
		assert.Equal(t, azuredevops.AuthMethodPAT, cfg.Connection.AuthMethod)
		assert.Equal(t, "https://dev.azure.com/my-org", cfg.Connection.Parameters.OrganizationURL)
		assert.Equal(t, testTokenValue, cfg.Connection.Secrets.PersonalToken.Read())
		assert.Equal(t, "10s", cfg.HTTPTimeout.String())
		assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
		assert.Equal(t, "my-user", cfg.Webhook.User)
		assert.Equal(t, testWebhookValue, cfg.Webhook.Password.Read())

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err)
		assert.IsType(t, &azuredevops.Source{}, src)
	}
}

func TestLoadAzureDevOpsDocumentPerMode(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		document string
		mode     settings.Mode
	}{
		"sync needs no webhook settings": {
			document: azureDevOpsDocument(azureDevOpsConnection("https://my-org.visualstudio.com", testTokenValue), ""),
			mode:     settings.ModeSync,
		},
		"run needs no connection settings": {
			document: azureDevOpsDocument(`{"authMethod": "pat"}`, ""),
			mode:     settings.ModeRun,
		},
		"run with a webhook password and no user": {
			document: azureDevOpsDocument(`{"authMethod": "pat"}`, `"webhook": {"password": "`+testWebhookValue+`"}`),
			mode:     settings.ModeRun,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			loaded, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.NoError(t, err)
			assert.Empty(t, loaded.Warnings)

			src, err := loaded.Integration.New(t.Context(), loaded.Source)
			require.NoError(t, err)
			assert.IsType(t, &azuredevops.Source{}, src)
		})
	}
}

func TestLoadAzureDevOpsDocumentDefaults(t *testing.T) {
	t.Parallel()

	loaded, err := Load(strings.NewReader(azureDevOpsDocument(`{"authMethod": "pat"}`, `"webhook": {"user": "my-user"}`)), LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Warning{
		{Mode: settings.ModeSync, Message: "missing setting: /source/connection/parameters/organization-url: required in sync mode"},
		{Mode: settings.ModeSync, Message: "missing setting: /source/connection/secrets/personal-token: required in sync mode"},
		{Mode: settings.ModeRun, Message: "missing setting: /source/webhook/password: required in run mode when user is set"},
	}, loaded.Warnings, "without a mode, the rules of each mode are warnings")

	cfg, ok := loaded.Source.(*azuredevops.Config)
	require.True(t, ok)
	assert.Empty(t, cfg.Connection.Parameters.OrganizationURL)
	assert.True(t, cfg.Connection.Secrets.PersonalToken.IsZero())
	assert.Equal(t, "30s", cfg.HTTPTimeout.String())
	assert.Equal(t, "/azure-devops/webhook", cfg.Webhook.Path)
	assert.True(t, cfg.Webhook.Password.IsZero())

	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &azuredevops.Source{}, src)
}

func TestLoadAzureDevOpsDocumentErrors(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"unknown method and fields": {
			document: azureDevOpsDocument(`{"authMethod": "basic", "parameters": {"base-url": "https://dev.azure.com/my-org"}, "secrets": {"token": "`+testTokenValue+`"}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'pat'"},
				{Path: "/source/connection/parameters/base-url", Message: "unknown field"},
				{Path: "/source/connection/secrets/token", Message: "unknown field"},
			},
		},
		"no method": {
			document: azureDevOpsDocument(`{"secrets": {"personal-token": "`+testTokenValue+`"}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "required"},
			},
		},
		"no connection": {
			document: `{"version": 1, "source": {"type": "azure-devops"}, "destination": {"type": "stdout"}}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection", Message: "required"},
			},
		},
		"schema violations of the settings": {
			document: azureDevOpsDocument(
				azureDevOpsConnection("ftp://dev.azure.com/my-org", testTokenValue),
				`"httpTimeout": "soon", "pageSize": 100, "webhook": {"path": "azure-devops/webhook", "user": "", "password": {"collection": "azure-devops", "key": "webhook"}}`,
			),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/organization-url", Message: "must be an http or https URL"},
				{Path: "/source/httpTimeout", Message: "must be a duration such as 30s or 1m30s"},
				{Path: "/source/pageSize", Message: "unknown field"},
				{Path: "/source/webhook/password/type", Message: "required"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/user", Message: "must not be empty"},
			},
		},
		"rules of the source": {
			document: azureDevOpsDocument(
				azureDevOpsConnection("https://someone@dev.azure.com/my-org", testTokenValue),
				`"httpTimeout": "0s"`,
			),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/organization-url", Message: "must not include user information"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
			},
		},
		"REST API path in the organization url": {
			document: azureDevOpsDocument(azureDevOpsConnection("https://dev.azure.com/my-org/_apis/", testTokenValue), ""),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/organization-url", Message: "must be the URL of the organization, not of its REST API"},
			},
		},
		"organization url without the organization": {
			document: azureDevOpsDocument(azureDevOpsConnection("https://dev.azure.com", testTokenValue), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/organization-url", Message: "must include the organization"},
			},
		},
		"sync without the connection settings": {
			document: azureDevOpsDocument(`{"authMethod": "pat"}`, ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/organization-url", Message: "required in sync mode"},
				{Path: "/source/connection/secrets/personal-token", Message: "required in sync mode"},
			},
		},
		"sync with an empty token": {
			document: azureDevOpsDocument(azureDevOpsConnection("https://dev.azure.com/my-org", ""), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/personal-token", Message: "required in sync mode"},
			},
		},
		"run with a webhook user and no password": {
			document: azureDevOpsDocument(`{"authMethod": "pat"}`, `"webhook": {"user": "my-user"}`),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/webhook/password", Message: "required in run mode when user is set"},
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
