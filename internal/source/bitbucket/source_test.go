// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("access-token from a document", func(t *testing.T) {
		t.Parallel()

		cfg := decodeConfig(t, accessTokenDocument(
			`{"api-url": "https://bitbucket.example.com/"}`,
			`"workspace": "my-workspace", "httpTimeout": "15s"`,
		))

		src, err := NewSource(cfg)
		require.NoError(t, err)
		assert.Equal(t, "https://bitbucket.example.com", src.client.baseURL)
		assert.Equal(t, testAccessTokenValue, src.client.accessToken)
		assert.Empty(t, src.client.apiUsername)
		assert.Empty(t, src.client.apiToken)
		assert.Equal(t, 15*time.Second, src.client.httpClient.Timeout)
		assert.Equal(t, testWorkspace, src.workspace)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrBitbucketSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "bitbucket source: missing setting: /source/webhook/secret: required in run mode")
	})

	t.Run("api-token", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(apiTokenConfig(t))
		require.NoError(t, err)
		assert.Equal(t, "https://api.bitbucket.org", src.client.baseURL)
		assert.Empty(t, src.client.accessToken)
		assert.Equal(t, testUsername, src.client.apiUsername)
		assert.Equal(t, testAPITokenValue, src.client.apiToken)
		assert.Equal(t, 30*time.Second, src.client.httpClient.Timeout)
		assert.Empty(t, src.workspace)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/bitbucket/webhook", webhook.Path)
	})

	t.Run("an invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := accessTokenConfig(t)
		cfg.Connection.Parameters.APIURL = "ftp://api.bitbucket.org"
		src, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrBitbucketSource)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.EqualError(t, err, "bitbucket source: invalid setting: /source/connection/parameters/api-url: must use the http or https scheme")
		assert.Nil(t, src)
	})
}
