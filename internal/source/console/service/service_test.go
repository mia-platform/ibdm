// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewConsoleService(t *testing.T) {
	t.Parallel()

	settings := Settings{
		Endpoint:     "https://console.example.com/api",
		AuthEndpoint: "https://console.example.com/api/m2m/oauth/token",
		ClientID:     "my-client",
		ClientSecret: "my-client-secret",
	}
	svc := NewConsoleService(settings)
	require.NotNil(t, svc)
	require.Equal(t, settings, svc.settings)
}

func TestDefaultAuthEndpoint(t *testing.T) {
	t.Parallel()

	require.Equal(t, "https://console.example.com/api/m2m/oauth/token", DefaultAuthEndpoint("https://console.example.com/api"))
}

func TestDoRequest(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		statusCode    int
		responseBody  any
		expectedError string
	}{
		"success (204)": {
			statusCode: http.StatusNoContent,
		},
		"forbidden (403)": {
			statusCode:    http.StatusForbidden,
			expectedError: "invalid token or insufficient permissions",
		},
		"not found (404)": {
			statusCode:    http.StatusNotFound,
			expectedError: "resource not found",
		},
		"json error message": {
			statusCode:    http.StatusBadRequest,
			responseBody:  map[string]string{"message": "bad request details"},
			expectedError: "bad request details",
		},
		"unknown error": {
			statusCode:    http.StatusInternalServerError,
			responseBody:  "server exploded",
			expectedError: "unexpected error",
		},
	}

	for testName, test := range tests {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "application/json", r.Header.Get("Accept"))

				// Validate User-Agent is set
				require.NotEmpty(t, r.Header.Get("User-Agent"))

				if test.statusCode != http.StatusNoContent {
					w.WriteHeader(test.statusCode)
					if test.responseBody != nil {
						if m, ok := test.responseBody.(map[string]string); ok {
							_ = json.NewEncoder(w).Encode(m)
						} else {
							_, _ = w.Write([]byte(test.responseBody.(string)))
						}
					}
				} else {
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()

			svc := NewConsoleService(Settings{Endpoint: server.URL})

			_, err := svc.GetConfiguration(t.Context(), "project-id", "resource-id")

			if test.expectedError != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), test.expectedError)

				// Verify it's a ConsoleError
				var consoleErr *ConsoleError
				require.ErrorAs(t, err, &consoleErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDoRequest_ContextCanceled(t *testing.T) {
	t.Parallel()

	svc := NewConsoleService(Settings{Endpoint: "http://example.com"})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := svc.GetConfiguration(ctx, "project-id", "resource-id")
	require.NoError(t, err)
}

func TestAPIGroupRouting(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		call         func(svc *ConsoleService, ctx context.Context) error
		expectedPath string
	}{
		"GetProjects uses /backend": {
			call: func(svc *ConsoleService, ctx context.Context) error {
				_, err := svc.GetProjects(ctx)
				return err
			},
			expectedPath: "/backend/projects/",
		},
		"GetRevisions uses /backend": {
			call: func(svc *ConsoleService, ctx context.Context) error {
				_, err := svc.GetRevisions(ctx, "my-project")
				return err
			},
			expectedPath: "/backend/projects/my-project/revisions",
		},
		"GetProject uses /backend": {
			call: func(svc *ConsoleService, ctx context.Context) error {
				_, err := svc.GetProject(ctx, "my-project")
				return err
			},
			expectedPath: "/backend/projects/my-project",
		},
		"GetConfiguration uses /backend": {
			call: func(svc *ConsoleService, ctx context.Context) error {
				_, err := svc.GetConfiguration(ctx, "my-project", "my-revision")
				return err
			},
			expectedPath: "/backend/projects/my-project/revisions/my-revision/configuration",
		},
		"GetTenants uses /user": {
			call: func(svc *ConsoleService, ctx context.Context) error {
				_, err := svc.GetTenants(ctx)
				return err
			},
			expectedPath: "/user/companies",
		},
		"GetClusters uses /tenants": {
			call: func(svc *ConsoleService, ctx context.Context) error {
				_, err := svc.GetClusters(ctx, "my-tenant")
				return err
			},
			expectedPath: "/tenants/my-tenant/clusters/",
		},
	}

	for testName, test := range tests {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()

			var capturedPath string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capturedPath = r.URL.Path
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()

			svc := NewConsoleService(Settings{Endpoint: server.URL})

			_ = test.call(svc, t.Context())
			require.Equal(t, test.expectedPath, capturedPath)
		})
	}
}

func TestClientCredentials(t *testing.T) {
	t.Parallel()

	var tokenRequests, apiRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/m2m/oauth/token":
			tokenRequests.Add(1)
			clientID, clientSecret, ok := r.BasicAuth()
			assert.True(t, ok, "the client credentials are sent with basic authentication")
			assert.Equal(t, "my-client", clientID)
			assert.Equal(t, "my-client-secret", clientSecret)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token": "my-access-token", "token_type": "Bearer", "expires_in": 3600}`))
		case "/api/backend/projects/":
			apiRequests.Add(1)
			assert.Equal(t, "Bearer my-access-token", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	endpoint := server.URL + "/api"
	svc := NewConsoleService(Settings{
		Endpoint:     endpoint,
		AuthEndpoint: DefaultAuthEndpoint(endpoint),
		ClientID:     "my-client",
		ClientSecret: "my-client-secret",
	})

	projects, err := svc.GetProjects(t.Context())
	require.NoError(t, err)
	assert.Empty(t, projects)
	assert.Equal(t, int32(1), tokenRequests.Load())
	assert.Equal(t, int32(1), apiRequests.Load())
}

func TestClientTimeout(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		settings Settings
		// oauth2 is set when the transport adds the access tokens of the client credentials flow.
		oauth2 bool
	}{
		"none": {
			settings: Settings{Endpoint: "https://console.example.com/api", HTTPTimeout: 15 * time.Second},
		},
		"client credentials": {
			settings: Settings{
				Endpoint:     "https://console.example.com/api",
				AuthEndpoint: "https://console.example.com/api/m2m/oauth/token",
				ClientID:     "my-client",
				ClientSecret: "my-client-secret",
				HTTPTimeout:  15 * time.Second,
			},
			oauth2: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client := NewConsoleService(tc.settings).getClient(t.Context())
			assert.Equal(t, 15*time.Second, client.Timeout)

			if tc.oauth2 {
				// An http.Client that times out calls the CancelRequest method of a transport it
				// does not know, which oauth2.Transport implements only to log a deprecation
				// warning.
				_, canceler := client.Transport.(interface{ CancelRequest(*http.Request) })
				assert.False(t, canceler, "the transport has no CancelRequest method")
			}
		})
	}
}
