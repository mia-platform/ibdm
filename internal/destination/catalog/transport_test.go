// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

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

	"github.com/mia-platform/ibdm/internal/destination"
)

func TestNewTransportWithoutCredentials(t *testing.T) {
	t.Parallel()

	transport, err := NewTransport(t.Context(), "", "", "", "", "", "", "", "", nil)
	assert.NoError(t, err)
	assert.Same(t, http.DefaultTransport, transport)
}

// TestNewTransportPrivateKeyJWTWiring verifies that NewTransport wires the client-ID/private-key
// case to an oauth2source provider by exercising a full token exchange plus authenticated
// request through the resulting transport. The JWT assertion contents and provider-level failure
// modes are covered by the oauth2source package's own tests.
func TestNewTransportPrivateKeyJWTWiring(t *testing.T) {
	t.Parallel()

	key := generateTestRSAKey(t)
	const clientID = "jwt-bearer-client"

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, clientID, r.FormValue("client_id"))
			assert.Equal(t, "organization:*", r.FormValue("scope"))

			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]any{
				"access_token": "generated-jwt-bearer-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
			require.NoError(t, err)
		case "/":
			assert.Equal(t, "Bearer generated-jwt-bearer-token", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer testServer.Close()

	transport, err := NewTransport(t.Context(), "", clientID, "", "", "", "", testServer.URL+"/oauth/token", "organization:*", newTestPrivateKeyFor(t, key))
	require.NoError(t, err)

	client := &http.Client{
		Transport: transport,
	}

	resp, err := client.Get(testServer.URL + "/")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
}

func TestClientCredentialFlow(t *testing.T) {
	t.Parallel()

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		if r.Method == http.MethodPost && r.RequestURI == "/oauth/token" {
			err := r.ParseForm()
			assert.NoError(t, err)
			assert.Equal(t, "client_credentials", r.FormValue("grant_type"))
			assert.Equal(t, "Basic dGVzdC1jbGllbnQtaWQ6dGVzdC1jbGllbnQtc2VjcmV0", r.Header.Get("Authorization"))

			w.Header().Set("Content-Type", "application/json")
			encoder := json.NewEncoder(w)
			err = encoder.Encode(map[string]any{
				"access_token": "generated-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
			assert.NoError(t, err)
			return
		}

		if r.Method == http.MethodPost && r.RequestURI == "/" {
			assert.Equal(t, "Bearer generated-token", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
			return
		}

		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer testServer.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
	defer cancel()

	dest := &catalogDestination{
		CatalogEndpoint: testServer.URL + "/",
		ClientID:        "test-client-id",
		ClientSecret:    "test-client-secret",
		AuthEndpoint:    testServer.URL + "/oauth/token",
	}

	err := dest.SendData(ctx, &destination.Data{})
	assert.NoError(t, err)
}

// TestPrivateKeyJWTFlowWithExplicitTokenEndpoint verifies that a catalogDestination configured
// with a token endpoint reaches oauth2source.NewSource with that value, skipping OIDC
// discovery entirely: the discovery endpoint is registered but never hit, and the token exchange
// goes straight to the configured token endpoint.
func TestPrivateKeyJWTFlowWithExplicitTokenEndpoint(t *testing.T) {
	t.Parallel()

	key := generateTestRSAKey(t)
	var discoveryHits atomic.Int32

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			defer r.Body.Close()
		}

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/.well-known/openid-configuration":
			discoveryHits.Add(1)
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/custom/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "test-client-id", r.FormValue("client_id"))
			assert.Equal(t, "private_key_jwt", r.FormValue("token_endpoint_auth_method"))

			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]any{
				"access_token": "generated-jwt-bearer-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
			require.NoError(t, err)
		case r.Method == http.MethodPost && r.URL.Path == "/":
			assert.Equal(t, "Bearer generated-jwt-bearer-token", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer testServer.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
	defer cancel()

	dest := &catalogDestination{
		CatalogEndpoint: testServer.URL + "/",
		ClientID:        "test-client-id",
		Issuer:          testServer.URL,
		TokenEndpoint:   testServer.URL + "/custom/token",
		keys:            newTestPrivateKeyFor(t, key),
	}

	err := dest.SendData(ctx, &destination.Data{})
	require.NoError(t, err)
	assert.Equal(t, int32(0), discoveryHits.Load())
}

// TestPrivateKeyJWTFlowWithCustomScope verifies that a catalogDestination configured with a custom
// scope forwards it through NewTransport to the token request as the "scope" form field, and that
// when no custom scope is configured the token request carries no scope (the default was removed).
func TestPrivateKeyJWTFlowWithCustomScope(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		customScope   string
		expectedScope string
	}{
		"with custom scope": {
			customScope:   "organization:custom",
			expectedScope: "organization:custom",
		},
		"without custom scope": {
			customScope:   "",
			expectedScope: "",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			key := generateTestRSAKey(t)

			testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Body != nil {
					defer r.Body.Close()
				}

				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/custom/token":
					require.NoError(t, r.ParseForm())
					assert.Equal(t, "test-client-id", r.FormValue("client_id"))
					assert.Equal(t, tc.expectedScope, r.FormValue("scope"))

					w.Header().Set("Content-Type", "application/json")
					err := json.NewEncoder(w).Encode(map[string]any{
						"access_token": "generated-jwt-bearer-token",
						"token_type":   "Bearer",
						"expires_in":   3600,
					})
					require.NoError(t, err)
				case r.Method == http.MethodPost && r.URL.Path == "/":
					assert.Equal(t, "Bearer generated-jwt-bearer-token", r.Header.Get("Authorization"))
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			}))
			defer testServer.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
			defer cancel()

			dest := &catalogDestination{
				CatalogEndpoint: testServer.URL + "/",
				ClientID:        "test-client-id",
				Issuer:          testServer.URL,
				TokenEndpoint:   testServer.URL + "/custom/token",
				CustomScope:     tc.customScope,
				keys:            newTestPrivateKeyFor(t, key),
			}

			err := dest.SendData(ctx, &destination.Data{})
			require.NoError(t, err)
		})
	}
}

// TestPrivateKeyJWTFlowWithCustomDiscoveryMetadata verifies that a catalogDestination configured
// with the issuer metadata URL reaches oauth2source.NewSource with that value, so discovery is
// fetched from the custom URL rather than the default well-known path.
func TestPrivateKeyJWTFlowWithCustomDiscoveryMetadata(t *testing.T) {
	t.Parallel()

	key := generateTestRSAKey(t)
	var defaultDiscoveryHits atomic.Int32

	var testServer *httptest.Server
	testServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			defer r.Body.Close()
		}

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/.well-known/openid-configuration":
			defaultDiscoveryHits.Add(1)
			http.NotFound(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/custom/metadata":
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]string{
				"issuer":         testServer.URL,
				"token_endpoint": testServer.URL + "/oauth/token",
			})
			require.NoError(t, err)
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "test-client-id", r.FormValue("client_id"))

			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]any{
				"access_token": "generated-jwt-bearer-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
			require.NoError(t, err)
		case r.Method == http.MethodPost && r.URL.Path == "/":
			assert.Equal(t, "Bearer generated-jwt-bearer-token", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer testServer.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
	defer cancel()

	dest := &catalogDestination{
		CatalogEndpoint: testServer.URL + "/",
		ClientID:        "test-client-id",
		Issuer:          testServer.URL,
		IssuerMetadata:  testServer.URL + "/custom/metadata",
		keys:            newTestPrivateKeyFor(t, key),
	}

	err := dest.SendData(ctx, &destination.Data{})
	require.NoError(t, err)
	assert.Equal(t, int32(0), defaultDiscoveryHits.Load())
}

// TestPrivateKeyJWTFlowWithMetadataOnlyNoIssuer verifies that a catalogDestination configured with
// the issuer metadata URL but without an issuer still completes the private-key JWT
// flow: with no configured issuer there is no expected issuer to validate the discovery document
// against, so the discovery document's issuer (which here has no relationship to the test server
// at all) must not cause a failure.
func TestPrivateKeyJWTFlowWithMetadataOnlyNoIssuer(t *testing.T) {
	t.Parallel()

	key := generateTestRSAKey(t)

	var testServer *httptest.Server
	testServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			defer r.Body.Close()
		}

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/custom/metadata":
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]string{
				"issuer":         "https://unrelated-issuer.example.com",
				"token_endpoint": testServer.URL + "/oauth/token",
			})
			require.NoError(t, err)
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "test-client-id", r.FormValue("client_id"))

			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]any{
				"access_token": "generated-jwt-bearer-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
			require.NoError(t, err)
		case r.Method == http.MethodPost && r.URL.Path == "/":
			assert.Equal(t, "Bearer generated-jwt-bearer-token", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer testServer.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
	defer cancel()

	dest := &catalogDestination{
		CatalogEndpoint: testServer.URL + "/",
		ClientID:        "test-client-id",
		IssuerMetadata:  testServer.URL + "/custom/metadata",
		keys:            newTestPrivateKeyFor(t, key),
	}

	err := dest.SendData(ctx, &destination.Data{})
	require.NoError(t, err)
}

// TestPrivateKeyJWTFlowThroughNewDestination exercises the whole private-key JWT stack built by
// NewDestination from a configuration (rather than a hand-assembled struct), for the case where
// only the issuer is configured: OIDC discovery is performed against the issuer's well-known path,
// the resolved token endpoint mints a bearer token, and the publish request carries it. This
// guards the construction path that wires the issuer into oauth2source.
func TestPrivateKeyJWTFlowThroughNewDestination(t *testing.T) {
	t.Parallel()

	var testServer *httptest.Server
	testServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			defer r.Body.Close()
		}

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/.well-known/openid-configuration":
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]string{
				"issuer":         testServer.URL,
				"token_endpoint": testServer.URL + "/oauth/token",
			})
			require.NoError(t, err)
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "test-client-id", r.FormValue("client_id"))
			assert.Equal(t, "private_key_jwt", r.FormValue("token_endpoint_auth_method"))

			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]any{
				"access_token": "generated-jwt-bearer-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
			require.NoError(t, err)
		case r.Method == http.MethodPost && r.URL.Path == "/api/publish/test-client-id":
			assert.Equal(t, "Bearer generated-jwt-bearer-token", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer testServer.Close()

	cfg := DefaultConfig()
	cfg.Endpoint = testServer.URL + "/api/publish"
	cfg.Auth.Method = AuthMethodPrivateKeyJWT
	cfg.Auth.ClientID = "test-client-id"
	cfg.Auth.PrivateKey = testSecret(t, encodePKCS8PEM(t, generateTestRSAKey(t)))
	cfg.Auth.Issuer = testServer.URL

	dest, err := NewDestination(cfg)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
	defer cancel()

	err = dest.SendData(ctx, &destination.Data{})
	require.NoError(t, err)
}
