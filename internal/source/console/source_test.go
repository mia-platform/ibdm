// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

// newConsoleServer returns a server answering the projects of the Console API below /api, and
// the token endpoint below it, with an empty list. It counts the token requests and records the
// Authorization header of the last request of the projects.
func newConsoleServer(t *testing.T, tokenRequests *atomic.Int32, authorization *atomic.Value) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/m2m/oauth/token":
			tokenRequests.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token": "my-access-token", "token_type": "Bearer", "expires_in": 3600}`))
		case "/api/backend/projects/":
			authorization.Store(r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("client-credentials from a document", func(t *testing.T) {
		t.Parallel()

		var tokenRequests atomic.Int32
		var authorization atomic.Value
		server := newConsoleServer(t, &tokenRequests, &authorization)

		cfg := decodeConfig(t, `{
			"connection": {
				"authMethod": "client-credentials",
				"parameters": {"endpoint": "`+server.URL+`/api/", "client-id": "my-client"},
				"secrets": {"client-secret": "`+testClientSecret+`"}
			},
			"webhook": {"path": "/webhook/custom", "secret": "`+testWebhookSecret+`"}
		}`)

		src, err := NewSource(cfg)
		require.NoError(t, err)

		projects, err := src.cs.GetProjects(t.Context())
		require.NoError(t, err)
		assert.Empty(t, projects)
		assert.Equal(t, int32(1), tokenRequests.Load(), "the token comes from the default token endpoint")
		assert.Equal(t, "Bearer my-access-token", authorization.Load())

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, http.MethodPost, webhook.Method)
		assert.Equal(t, "/webhook/custom", webhook.Path)
	})

	t.Run("none", func(t *testing.T) {
		t.Parallel()

		var tokenRequests atomic.Int32
		var authorization atomic.Value
		server := newConsoleServer(t, &tokenRequests, &authorization)

		src, err := NewSource(noneConfig(t, server.URL+"/api"))
		require.NoError(t, err)

		_, err = src.cs.GetProjects(t.Context())
		require.NoError(t, err)
		assert.Equal(t, int32(0), tokenRequests.Load())
		assert.Empty(t, authorization.Load(), "requests carry no credentials")

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrWebhookSecretMissing)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "webhook secret not configured: missing setting: /source/webhook/secret: required in run mode")
	})

	t.Run("an invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := clientCredentialsConfig(t)
		cfg.Connection.Parameters.Endpoint = "ftp://console.example.com/api"
		src, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrSourceCreation)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.EqualError(t, err, "source creation error: invalid setting: /source/connection/parameters/endpoint: must use the http or https scheme")
		assert.Nil(t, src)
	})

	t.Run("the webhook secret is not needed to build the source", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(noneConfig(t, testEndpoint))
		require.NoError(t, err)
		require.NotNil(t, src)
	})
}
