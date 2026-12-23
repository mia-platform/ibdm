// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("from a document", func(t *testing.T) {
		t.Parallel()

		cfg := decodeConfig(t, patDocument(
			`{"organization-url": "`+testOrganizationURL+`"}`,
			`"httpTimeout": "15s", "webhook": {"path": "/webhook/custom", "user": "my-user", "password": "my-webhook-password"}`,
		))

		src, err := NewSource(cfg)
		require.NoError(t, err)
		require.NoError(t, src.api.syncError())

		devOpsClient, err := src.api.client()
		require.NoError(t, err)
		assert.Equal(t, testOrganizationURL, devOpsClient.organizationURL.String())
		assert.Equal(t, testPersonalToken, devOpsClient.personalToken)
		assert.Equal(t, 15*time.Second, devOpsClient.client.Timeout)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, http.MethodPost, webhook.Method)
		assert.Equal(t, "/webhook/custom", webhook.Path)
		assert.Equal(t, testWebhookUser, src.webhook.WebhookUser)
		assert.Equal(t, testWebhookPassword, src.webhook.WebhookPassword)
	})

	t.Run("the default timeout", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(validConfig(t))
		require.NoError(t, err)

		devOpsClient, err := src.api.client()
		require.NoError(t, err)
		assert.Equal(t, 30*time.Second, devOpsClient.client.Timeout)
	})

	t.Run("without the settings of the modes", func(t *testing.T) {
		t.Parallel()

		cfg := decodeConfig(t, `{"connection": {"authMethod": "pat"}, "webhook": {"user": "my-user"}}`)
		src, err := NewSource(cfg)
		require.NoError(t, err, "the settings a sync or the webhook needs are not checked by the constructor")

		err = src.StartSyncProcess(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrDevOpsSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "azure devops source: missing setting: /source/connection/parameters/organization-url: required in sync mode")

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrDevOpsSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "azure devops source: missing setting: /source/webhook/password: required in run mode when user is set")
	})

	t.Run("an invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := validConfig(t)
		cfg.Connection.Parameters.OrganizationURL = "https://dev.azure.com/my-org/_apis"
		src, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrDevOpsSource)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.EqualError(t, err, "azure devops source: invalid setting: /source/connection/parameters/organization-url: must be the URL of the organization, not of its REST API")
		assert.Nil(t, src)
	})
}

// TestSyncHTTPTimeout checks that the timeout of a document applies to every request: a request
// the API never answers fails the type it lists, and the sync returns the failure.
func TestSyncHTTPTimeout(t *testing.T) {
	t.Parallel()

	slowServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// hold the request until the client drops it
		<-r.Context().Done()
	}))
	t.Cleanup(slowServer.Close)

	cfg := validConfig(t)
	cfg.Connection.Parameters.OrganizationURL = slowServer.URL + "/my-org"
	cfg.HTTPTimeout = settings.Duration(50 * time.Millisecond)
	src, err := NewSource(cfg)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	results := make(chan source.Data, 1)
	err = src.StartSyncProcess(ctx, map[string]source.MappingExtras{gitRepositoryType: {}}, results)

	require.NoError(t, ctx.Err(), "the request timed out before the test did")
	require.ErrorIs(t, err, ErrDevOpsSource)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "type gitrepository: ")
	assert.Empty(t, results)
}
