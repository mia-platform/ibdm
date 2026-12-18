// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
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

// TestSyncHTTPTimeout checks that the timeout of a document applies to the requests to the Console
// API and to its token endpoint: a request the server never answers fails, and the sync returns
// the failure. A token request is not interrupted by the timeout of the API call it runs in, so
// the sync returns only if the token request has a timeout of its own.
func TestSyncHTTPTimeout(t *testing.T) {
	t.Parallel()

	// newSlowServer returns a server that holds every request until the client drops it, and
	// counts the token requests and the other ones.
	newSlowServer := func(t *testing.T, tokenRequests, apiRequests *atomic.Int32) *httptest.Server {
		t.Helper()

		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/m2m/oauth/token" {
				tokenRequests.Add(1)
			} else {
				apiRequests.Add(1)
			}
			// The server notices that the client dropped the request only once the body is
			// read, so the body of a token request is drained first.
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)
		return server
	}

	testCases := map[string]struct {
		config                func(t *testing.T, endpoint string) Config
		expectedTokenRequests int32
		expectedAPIRequests   int32
	}{
		"an API call": {
			config:              noneConfig,
			expectedAPIRequests: 1,
		},
		"a token request": {
			config: func(t *testing.T, endpoint string) Config {
				t.Helper()

				cfg := clientCredentialsConfig(t)
				cfg.Connection.Parameters.Endpoint = endpoint
				return cfg
			},
			expectedTokenRequests: 1,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var tokenRequests, apiRequests atomic.Int32
			server := newSlowServer(t, &tokenRequests, &apiRequests)

			cfg := tc.config(t, server.URL+"/api")
			cfg.HTTPTimeout = settings.Duration(50 * time.Millisecond)
			src, err := NewSource(cfg)
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			results := make(chan source.Data, 1)
			err = src.StartSyncProcess(ctx, map[string]source.MappingExtras{projectResource: {}}, results)

			require.NoError(t, ctx.Err(), "the request timed out before the test did")
			require.ErrorIs(t, err, ErrRetrievingAssets)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, tc.expectedTokenRequests, tokenRequests.Load())
			assert.Equal(t, tc.expectedAPIRequests, apiRequests.Load())
			assert.Empty(t, results)
		})
	}
}
