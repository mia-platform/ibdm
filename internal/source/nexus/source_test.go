// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("valid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t)
		cfg.Connection.Parameters.URL = "http://nexus.example.com:8081/"
		cfg.HTTPTimeout = settings.Duration(10 * time.Second)
		cfg.SpecificRepository = "docker-hosted"
		cfg.Webhook.Path = "/webhook/custom"
		cfg.Webhook.Secret = testSecret(t, testWebhookSecret)

		src, err := NewSource(cfg)
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, "http://nexus.example.com:8081", src.client.baseURL.String())
		assert.Equal(t, testTokenName, src.client.tokenName)
		assert.Equal(t, testTokenPasscode, src.client.tokenPasscode)
		assert.Equal(t, 10*time.Second, src.client.httpClient.Timeout)
		assert.Equal(t, "nexus.example.com:8081", src.api.URLHost, "items carry the host and port of url")
		assert.Equal(t, "docker-hosted", src.api.SpecificRepository)
		assert.Equal(t, testWebhookSecret, src.webhook.WebhookSecret)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/webhook/custom", webhook.Path)
	})

	t.Run("webhook without a secret", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(testConfig(t))
		require.NoError(t, err)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err, "the webhook secret is optional")
		assert.Equal(t, "/nexus/webhook", webhook.Path)
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t)
		cfg.Connection.Parameters.URL = "https://nexus.example.com/nexus"
		cfg.Connection.Secrets.TokenPasscode = testSecret(t, "")

		src, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrNexusSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.EqualError(t, err, "nexus source: invalid setting: /source/connection/parameters/url: must not include a path\n"+
			"missing setting: /source/connection/secrets/token-passcode: required")
		assert.Nil(t, src)
	})
}
