// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// azureDevOpsEnvNames are the variables settingsFromEnv reads.
var azureDevOpsEnvNames = []string{
	"AZURE_DEVOPS_ORGANIZATION_URL",
	"AZURE_DEVOPS_PERSONAL_TOKEN",
	"AZURE_DEVOPS_WEBHOOK_PATH",
	"AZURE_DEVOPS_WEBHOOK_USER",
	"AZURE_DEVOPS_WEBHOOK_PASSWORD",
}

// Messages of the errors a source built from the environment returns when a sync starts or the
// webhook is requested without the settings they need.
const (
	missingOrganizationURLEnvMessage = "azure devops source: missing environment variable: AZURE_DEVOPS_ORGANIZATION_URL"
	missingPersonalTokenEnvMessage   = "azure devops source: missing environment variable: AZURE_DEVOPS_PERSONAL_TOKEN"
	missingPasswordEnvMessage        = "azure devops source: invalid environment value: if AZURE_DEVOPS_WEBHOOK_USER is set, AZURE_DEVOPS_WEBHOOK_PASSWORD must be set too"
)

// setAzureDevOpsEnv removes the variables settingsFromEnv reads, then sets vars, so that variables
// set outside the test do not change its result. The variables are removed rather than emptied,
// so that each case sets exactly the variables it lists; t.Setenv restores them when the test
// ends.
func setAzureDevOpsEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range azureDevOpsEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

// withoutEnvErrors returns cfg without the errors naming the variables, so that settings can be
// compared field by field.
func withoutEnvErrors(cfg sourceSettings) sourceSettings {
	cfg.API.missingOrganizationURL = nil
	cfg.API.missingPersonalToken = nil
	cfg.Webhook.missingPassword = nil
	return cfg
}

func TestSettingsFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	defaultWebhook := webhookSettings{WebhookPath: "/azure-devops/webhook"}

	testCases := map[string]struct {
		envVars          map[string]string
		expectedSettings sourceSettings
	}{
		"no variable set": {
			expectedSettings: sourceSettings{Webhook: defaultWebhook},
		},
		"sync variables": {
			envVars: map[string]string{
				"AZURE_DEVOPS_ORGANIZATION_URL": testOrganizationURL,
				"AZURE_DEVOPS_PERSONAL_TOKEN":   testPersonalToken,
			},
			expectedSettings: sourceSettings{
				API:     apiSettings{OrganizationURL: testOrganizationURL, PersonalToken: testPersonalToken},
				Webhook: defaultWebhook,
			},
		},
		"every variable set": {
			envVars: map[string]string{
				"AZURE_DEVOPS_ORGANIZATION_URL": "https://devops.example.com/tfs/DefaultCollection/",
				"AZURE_DEVOPS_PERSONAL_TOKEN":   testPersonalToken,
				"AZURE_DEVOPS_WEBHOOK_PATH":     "/webhook/custom",
				"AZURE_DEVOPS_WEBHOOK_USER":     testWebhookUser,
				"AZURE_DEVOPS_WEBHOOK_PASSWORD": testWebhookPassword,
			},
			expectedSettings: sourceSettings{
				API: apiSettings{
					OrganizationURL: "https://devops.example.com/tfs/DefaultCollection/",
					PersonalToken:   testPersonalToken,
				},
				Webhook: webhookSettings{
					WebhookPath:     "/webhook/custom",
					WebhookUser:     testWebhookUser,
					WebhookPassword: testWebhookPassword,
				},
			},
		},
		"an empty webhook path uses the default": {
			envVars:          map[string]string{"AZURE_DEVOPS_WEBHOOK_PATH": ""},
			expectedSettings: sourceSettings{Webhook: defaultWebhook},
		},
		"a webhook path is used as written": {
			envVars:          map[string]string{"AZURE_DEVOPS_WEBHOOK_PATH": "webhook"},
			expectedSettings: sourceSettings{Webhook: webhookSettings{WebhookPath: "webhook"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setAzureDevOpsEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			require.NoError(t, err)
			assert.Equal(t, tc.expectedSettings, withoutEnvErrors(cfg))
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.

	t.Run("every variable set", func(t *testing.T) {
		setAzureDevOpsEnv(t, map[string]string{
			"AZURE_DEVOPS_ORGANIZATION_URL": testOrganizationURL,
			"AZURE_DEVOPS_PERSONAL_TOKEN":   testPersonalToken,
			"AZURE_DEVOPS_WEBHOOK_PATH":     "/webhook/custom",
			"AZURE_DEVOPS_WEBHOOK_USER":     testWebhookUser,
			"AZURE_DEVOPS_WEBHOOK_PASSWORD": testWebhookPassword,
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NoError(t, src.api.syncError())

		devOpsClient, err := src.api.client()
		require.NoError(t, err)
		assert.Equal(t, testOrganizationURL, devOpsClient.organizationURL.String())
		assert.Equal(t, testPersonalToken, devOpsClient.personalToken)
		assert.Zero(t, devOpsClient.client.Timeout, "requests built from the environment have no timeout")

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/webhook/custom", webhook.Path)
	})

	t.Run("no variable set", func(t *testing.T) {
		setAzureDevOpsEnv(t, nil)

		src, err := NewSourceFromEnv()
		require.NoError(t, err, "the settings are checked when a sync starts or the webhook is requested")

		err = src.StartSyncProcess(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrDevOpsSource)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		assert.EqualError(t, err, missingOrganizationURLEnvMessage)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err, "the webhook accepts deliveries without authentication")
		assert.Equal(t, "/azure-devops/webhook", webhook.Path)
	})

	t.Run("organization url without the personal token", func(t *testing.T) {
		setAzureDevOpsEnv(t, map[string]string{"AZURE_DEVOPS_ORGANIZATION_URL": testOrganizationURL})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)

		err = src.StartSyncProcess(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		assert.EqualError(t, err, missingPersonalTokenEnvMessage)
	})

	t.Run("an empty personal token is missing", func(t *testing.T) {
		setAzureDevOpsEnv(t, map[string]string{
			"AZURE_DEVOPS_ORGANIZATION_URL": testOrganizationURL,
			"AZURE_DEVOPS_PERSONAL_TOKEN":   "",
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)

		err = src.StartSyncProcess(t.Context(), nil, nil)
		assert.EqualError(t, err, missingPersonalTokenEnvMessage)
	})

	t.Run("webhook user without a password", func(t *testing.T) {
		setAzureDevOpsEnv(t, map[string]string{"AZURE_DEVOPS_WEBHOOK_USER": testWebhookUser})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrDevOpsSource)
		require.ErrorIs(t, err, ErrInvalidEnvVariable)
		assert.EqualError(t, err, missingPasswordEnvMessage)
	})

	t.Run("webhook password without a user", func(t *testing.T) {
		setAzureDevOpsEnv(t, map[string]string{"AZURE_DEVOPS_WEBHOOK_PASSWORD": testWebhookPassword})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
	})
}
