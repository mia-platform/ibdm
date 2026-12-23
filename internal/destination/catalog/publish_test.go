// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/destination"
	"github.com/mia-platform/ibdm/internal/settings"
)

// TestNewDestinationPublishURL checks the URL the items are posted to: the endpoint with the
// client id appended for the methods that have one, the endpoint as written otherwise.
func TestNewDestinationPublishURL(t *testing.T) {
	t.Parallel()

	clientSecret := testSecret(t, "my-client-secret")
	privateKey := testSecret(t, encodePKCS8PEM(t, generateTestRSAKey(t)))

	testCases := map[string]struct {
		config               Config
		expectedEndpoint     string
		expectedAuthEndpoint string
	}{
		"client credentials appends the client id": {
			config:               Config{Endpoint: "https://catalog.example.com/api/publish", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-connector", ClientSecret: clientSecret}},
			expectedEndpoint:     "https://catalog.example.com/api/publish/my-connector",
			expectedAuthEndpoint: "https://catalog.example.com/oauth/token",
		},
		"private-key JWT appends the client id": {
			config: Config{Endpoint: "https://catalog.example.com/api/publish", Auth: Auth{
				Method: AuthMethodPrivateKeyJWT, ClientID: "my-connector", PrivateKey: privateKey, Issuer: "https://issuer.example.com",
			}},
			expectedEndpoint:     "https://catalog.example.com/api/publish/my-connector",
			expectedAuthEndpoint: "https://catalog.example.com/oauth/token",
		},
		"a trailing slash of the endpoint is not doubled": {
			config:               Config{Endpoint: "https://catalog.example.com/api/publish/", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-connector", ClientSecret: clientSecret}},
			expectedEndpoint:     "https://catalog.example.com/api/publish/my-connector",
			expectedAuthEndpoint: "https://catalog.example.com/oauth/token",
		},
		"the client id is escaped as one segment": {
			config:               Config{Endpoint: "https://catalog.example.com/api/publish", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my connector/../a?b#c", ClientSecret: clientSecret}},
			expectedEndpoint:     "https://catalog.example.com/api/publish/my%20connector%2F..%2Fa%3Fb%23c",
			expectedAuthEndpoint: "https://catalog.example.com/oauth/token",
		},
		"the port of the endpoint is kept": {
			config:               Config{Endpoint: "http://catalog.example.com:8080/api/publish", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-connector", ClientSecret: clientSecret}},
			expectedEndpoint:     "http://catalog.example.com:8080/api/publish/my-connector",
			expectedAuthEndpoint: "http://catalog.example.com:8080/oauth/token",
		},
		"no credentials uses the endpoint as written": {
			config:               Config{Endpoint: "https://catalog.example.com/api/publish/my-connector/", Auth: Auth{Method: AuthMethodNone}},
			expectedEndpoint:     "https://catalog.example.com/api/publish/my-connector/",
			expectedAuthEndpoint: "https://catalog.example.com/oauth/token",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dest, err := NewDestination(tc.config)
			require.NoError(t, err)

			catalogDestination, ok := dest.(*catalogDestination)
			require.True(t, ok)
			assert.Equal(t, tc.expectedEndpoint, catalogDestination.CatalogEndpoint)
			assert.Equal(t, tc.expectedAuthEndpoint, catalogDestination.AuthEndpoint)
		})
	}
}

func TestNewDestinationRefusesTheClientIDInTheEndpoint(t *testing.T) {
	t.Parallel()

	dest, err := NewDestination(Config{Endpoint: "https://catalog.example.com/api/publish/my-connector", Auth: Auth{
		Method: AuthMethodClientCredentials, ClientID: "my-connector", ClientSecret: testSecret(t, "my-client-secret"),
	}})
	var catalogErr *CatalogError
	require.ErrorAs(t, err, &catalogErr)
	require.ErrorIs(t, err, settings.ErrInvalidSetting)
	assert.Equal(t, []settings.FieldError{{Path: "/destination/endpoint", Message: "must not end with the client id: remove it, ibdm appends auth.clientId"}}, settings.FieldErrors(err))
	assert.Nil(t, dest)
}

func TestNewDestinationRefusesADotSegmentClientID(t *testing.T) {
	t.Parallel()

	dest, err := NewDestination(Config{Endpoint: "https://catalog.example.com/api/publish", Auth: Auth{
		Method: AuthMethodClientCredentials, ClientID: "..", ClientSecret: testSecret(t, "my-client-secret"),
	}})
	var catalogErr *CatalogError
	require.ErrorAs(t, err, &catalogErr)
	require.ErrorIs(t, err, settings.ErrInvalidSetting)
	assert.Equal(t, []settings.FieldError{{Path: "/destination/auth/clientId", Message: "must not be . or .."}}, settings.FieldErrors(err))
	assert.Nil(t, dest)
}

// TestClientCredentialsFlowPostsToTheClientPath checks, through NewDestination, that the token is
// requested from the default token endpoint on the host of the endpoint and that the item is posted
// under the publish path with the client id appended.
func TestClientCredentialsFlowPostsToTheClientPath(t *testing.T) {
	t.Parallel()

	var published atomic.Bool
	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			clientID, clientSecret, ok := r.BasicAuth()
			assert.True(t, ok)
			assert.Equal(t, "my-connector", clientID)
			assert.Equal(t, "my-client-secret", clientSecret)
			w.Header().Set("Content-Type", "application/json")
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"access_token": "my-access-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			}))
		case r.Method == http.MethodPost && r.URL.Path == "/api/publish/my-connector":
			assert.Equal(t, "Bearer my-access-token", r.Header.Get("Authorization"))
			published.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(testServer.Close)

	dest, err := NewDestination(Config{Endpoint: testServer.URL + "/api/publish", Auth: Auth{
		Method: AuthMethodClientCredentials, ClientID: "my-connector", ClientSecret: testSecret(t, "my-client-secret"),
	}})
	require.NoError(t, err)

	require.NoError(t, dest.SendData(t.Context(), &destination.Data{}))
	assert.True(t, published.Load(), "the item must reach the publish path of the client")
}
