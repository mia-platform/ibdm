// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/destination"
	"github.com/mia-platform/ibdm/internal/settings"
)

const testEndpoint = "https://catalog.example.com/api/publish"

// testSecret returns a secret.Ref holding value, as a plain string in a document decodes to.
func testSecret(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{Auth: Auth{Method: AuthMethodNone, DiscoveryPath: ".well-known/openid-configuration"}}, DefaultConfig())
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	rsaKey := generateTestRSAKey(t)
	privateJWK, err := json.Marshal(newTestPrivateKeyFor(t, rsaKey).PrivateKey)
	require.NoError(t, err)

	clientSecret := testSecret(t, "my-client-secret")
	privateKey := testSecret(t, encodePKCS8PEM(t, rsaKey))
	emptySecret := testSecret(t, "")
	notPrivateKeys := map[string]string{
		"is not PEM":        "fictional-private-key",
		"is a public key":   encodePublicKeyPEM(t, rsaKey),
		"is a certificate":  encodeCertificatePEM(t, rsaKey),
		"is a JWK, not PEM": string(privateJWK),
	}

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"no credentials": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodNone}},
		},
		"client credentials": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: clientSecret}},
		},
		"private-key JWT with an issuer": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: privateKey, Issuer: "https://issuer.example.com"}},
		},
		"private-key JWT with the issuer metadata": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: privateKey, IssuerMetadata: "https://issuer.example.com/metadata"}},
		},
		"private-key JWT with a token endpoint": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: privateKey, TokenEndpoint: "https://issuer.example.com/token"}},
		},
		"missing endpoint": {
			config:         Config{Auth: Auth{Method: AuthMethodNone}},
			expectedErrors: []settings.FieldError{{Path: "/destination/endpoint", Message: "required"}},
		},
		"invalid URLs": {
			config: Config{Endpoint: "http://%41:8080/", Auth: Auth{
				Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: privateKey,
				TokenEndpoint: "http://%41:8080/", Issuer: "http://%41:8080/", IssuerMetadata: "http://%41:8080/",
			}},
			expectedErrors: []settings.FieldError{
				{Path: "/destination/endpoint", Message: "not a valid URL"},
				{Path: "/destination/auth/tokenEndpoint", Message: "not a valid URL"},
				{Path: "/destination/auth/issuer", Message: "not a valid URL"},
				{Path: "/destination/auth/issuerMetadata", Message: "not a valid URL"},
			},
		},
		"unknown method": {
			config:         Config{Endpoint: testEndpoint, Auth: Auth{Method: "basic"}},
			expectedErrors: []settings.FieldError{{Path: "/destination/auth/method", Message: "must be none, clientCredentials or privateKeyJwt"}},
		},
		"credentials without a method": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodNone, ClientID: "my-client", ClientSecret: clientSecret, PrivateKey: privateKey}},
			expectedErrors: []settings.FieldError{
				{Path: "/destination/auth/clientId", Message: "not used by none"},
				{Path: "/destination/auth/clientSecret", Message: "not used by none"},
				{Path: "/destination/auth/privateKey", Message: "not used by none"},
			},
		},
		"client credentials without credentials": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodClientCredentials, ClientSecret: emptySecret}},
			expectedErrors: []settings.FieldError{
				{Path: "/destination/auth/clientId", Message: "required by clientCredentials"},
				{Path: "/destination/auth/clientSecret", Message: "required by clientCredentials"},
			},
		},
		"client credentials with a private key": {
			config:         Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: clientSecret, PrivateKey: privateKey}},
			expectedErrors: []settings.FieldError{{Path: "/destination/auth/privateKey", Message: "not used by clientCredentials"}},
		},
		"private-key JWT without credentials and issuer": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodPrivateKeyJWT}},
			expectedErrors: []settings.FieldError{
				{Path: "/destination/auth/clientId", Message: "required by privateKeyJwt"},
				{Path: "/destination/auth/privateKey", Message: "required by privateKeyJwt"},
				{Path: "/destination/auth", Message: "privateKeyJwt needs one of issuer, issuerMetadata or tokenEndpoint"},
			},
		},
		"private-key JWT with a dot segment in the discovery path": {
			config: Config{Endpoint: testEndpoint, Auth: Auth{
				Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: privateKey,
				Issuer: "https://issuer.example.com", DiscoveryPath: "../openid-configuration",
			}},
			expectedErrors: []settings.FieldError{{Path: "/destination/auth/discoveryPath", Message: "must not contain . or .. segments"}},
		},
		"client credentials with an endpoint ending with the client id": {
			config:         Config{Endpoint: testEndpoint + "/my-client", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: clientSecret}},
			expectedErrors: []settings.FieldError{{Path: "/destination/endpoint", Message: "must not end with the client id: remove it, ibdm appends auth.clientId"}},
		},
		"client credentials with an endpoint ending with the client id and a slash": {
			config:         Config{Endpoint: testEndpoint + "/my-client/", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: clientSecret}},
			expectedErrors: []settings.FieldError{{Path: "/destination/endpoint", Message: "must not end with the client id: remove it, ibdm appends auth.clientId"}},
		},
		"client credentials with an endpoint ending with the escaped client id": {
			config:         Config{Endpoint: testEndpoint + "/my%20client", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my client", ClientSecret: clientSecret}},
			expectedErrors: []settings.FieldError{{Path: "/destination/endpoint", Message: "must not end with the client id: remove it, ibdm appends auth.clientId"}},
		},
		"private-key JWT with an endpoint ending with the client id": {
			config:         Config{Endpoint: testEndpoint + "/my-client", Auth: Auth{Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: privateKey, Issuer: "https://issuer.example.com"}},
			expectedErrors: []settings.FieldError{{Path: "/destination/endpoint", Message: "must not end with the client id: remove it, ibdm appends auth.clientId"}},
		},
		"client credentials with an endpoint ending with a longer segment": {
			config: Config{Endpoint: testEndpoint + "/my-client-v2", Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: clientSecret}},
		},
		"no credentials with an endpoint ending with any segment": {
			config: Config{Endpoint: testEndpoint + "/my-client", Auth: Auth{Method: AuthMethodNone}},
		},
		"client credentials with a dot client id": {
			config:         Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodClientCredentials, ClientID: ".", ClientSecret: clientSecret}},
			expectedErrors: []settings.FieldError{{Path: "/destination/auth/clientId", Message: "must not be . or .."}},
		},
		"private-key JWT with a dot-dot client id": {
			config:         Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodPrivateKeyJWT, ClientID: "..", PrivateKey: privateKey, Issuer: "https://issuer.example.com"}},
			expectedErrors: []settings.FieldError{{Path: "/destination/auth/clientId", Message: "must not be . or .."}},
		},
		"tenant selector with both fields": {
			config: Config{Endpoint: testEndpoint, ACLContext: &ACLContext{Organization: "my-org", Tenant: "my-tenant"}, Auth: Auth{Method: AuthMethodNone}},
		},
		"tenant selector with the organization only": {
			config: Config{Endpoint: testEndpoint, ACLContext: &ACLContext{Organization: "my-org"}, Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: clientSecret}},
		},
		"tenant selector with the tenant only": {
			config: Config{Endpoint: testEndpoint, ACLContext: &ACLContext{Tenant: "019f1cb8-0000-7000-8000-000000000001"}, Auth: Auth{Method: AuthMethodNone}},
		},
		"empty tenant selector": {
			config:         Config{Endpoint: testEndpoint, ACLContext: &ACLContext{}, Auth: Auth{Method: AuthMethodNone}},
			expectedErrors: []settings.FieldError{{Path: "/destination/aclContext", Message: "must have organization, tenant or both"}},
		},
		"private-key JWT with a client secret": {
			config:         Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", ClientSecret: clientSecret, PrivateKey: privateKey, Issuer: "https://issuer.example.com"}},
			expectedErrors: []settings.FieldError{{Path: "/destination/auth/clientSecret", Message: "not used by privateKeyJwt"}},
		},
	}

	for name, content := range notPrivateKeys {
		testCases["private-key JWT whose private key "+name] = struct {
			config         Config
			expectedErrors []settings.FieldError
		}{
			config: Config{Endpoint: testEndpoint, Auth: Auth{
				Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: testSecret(t, content), KeyID: "my-key",
				Issuer: "https://issuer.example.com",
			}},
			expectedErrors: []settings.FieldError{{Path: "/destination/auth/privateKey", Message: "must hold a PEM private key"}},
		}
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.config.Validate()
			if tc.expectedErrors == nil {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err))
			assert.NotContains(t, err.Error(), "my-client-secret", "errors never contain a secret")
			assert.NotContains(t, err.Error(), "fictional-private-key", "errors never contain a secret")
			assert.NotContains(t, err.Error(), "PRIVATE KEY", "errors never contain a secret")
			assert.NotContains(t, err.Error(), "PEM data", "errors never contain the text of the key parser")
		})
	}
}

func TestNewDestinationFromConfig(t *testing.T) {
	t.Parallel()

	t.Run("no credentials", func(t *testing.T) {
		t.Parallel()

		cfg := DefaultConfig()
		cfg.Endpoint = testEndpoint
		dest, err := NewDestination(cfg)
		require.NoError(t, err)

		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)
		assert.Equal(t, testEndpoint, catalogDestination.CatalogEndpoint)
		assert.Equal(t, "https://catalog.example.com/oauth/token", catalogDestination.AuthEndpoint)
		assert.Empty(t, catalogDestination.ClientID)
		assert.Nil(t, catalogDestination.keys)
	})

	t.Run("client credentials with the default token endpoint", func(t *testing.T) {
		t.Parallel()

		cfg := Config{Endpoint: testEndpoint, Auth: Auth{Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: testSecret(t, "my-client-secret")}}
		dest, err := NewDestination(cfg)
		require.NoError(t, err)

		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)
		assert.Equal(t, "my-client", catalogDestination.ClientID)
		assert.Equal(t, "my-client-secret", catalogDestination.ClientSecret)
		assert.Equal(t, testEndpoint+"/my-client", catalogDestination.CatalogEndpoint)
		assert.Equal(t, "https://catalog.example.com/oauth/token", catalogDestination.AuthEndpoint)
	})

	t.Run("client credentials with a token endpoint", func(t *testing.T) {
		t.Parallel()

		cfg := Config{Endpoint: testEndpoint, Auth: Auth{
			Method: AuthMethodClientCredentials, ClientID: "my-client", ClientSecret: testSecret(t, "my-client-secret"),
			TokenEndpoint: "https://auth.example.com/token",
		}}
		dest, err := NewDestination(cfg)
		require.NoError(t, err)

		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)
		assert.Equal(t, "https://auth.example.com/token", catalogDestination.AuthEndpoint)
		assert.Empty(t, catalogDestination.TokenEndpoint)
	})

	t.Run("private-key JWT with a key ID", func(t *testing.T) {
		t.Parallel()

		cfg := Config{Endpoint: testEndpoint, Auth: Auth{
			Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: testSecret(t, encodePKCS8PEM(t, generateTestRSAKey(t))),
			KeyID: "my-key", Issuer: "https://issuer.example.com", Scope: "catalog:write", DiscoveryPath: "custom/discovery",
		}}
		dest, err := NewDestination(cfg)
		require.NoError(t, err)

		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)
		require.NotNil(t, catalogDestination.keys)
		kid, ok := catalogDestination.keys.PrivateKey.KeyID()
		require.True(t, ok)
		assert.Equal(t, "my-key", kid)
		assert.Equal(t, "https://issuer.example.com", catalogDestination.Issuer)
		assert.Equal(t, "catalog:write", catalogDestination.CustomScope)
		assert.Equal(t, "custom/discovery", catalogDestination.DiscoveryPath)
		assert.Equal(t, testEndpoint+"/my-client", catalogDestination.CatalogEndpoint)
		assert.Empty(t, catalogDestination.ClientSecret)
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		dest, err := NewDestination(Config{Auth: Auth{Method: AuthMethodNone}})
		var catalogErr *CatalogError
		require.ErrorAs(t, err, &catalogErr)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.Nil(t, dest)
	})

	t.Run("invalid private key", func(t *testing.T) {
		t.Parallel()

		cfg := Config{Endpoint: testEndpoint, Auth: Auth{
			Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: testSecret(t, "not a valid pem"), Issuer: "https://issuer.example.com",
		}}
		dest, err := NewDestination(cfg)
		var catalogErr *CatalogError
		require.ErrorAs(t, err, &catalogErr)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.Equal(t, []settings.FieldError{{Path: "/destination/auth/privateKey", Message: "must hold a PEM private key"}}, settings.FieldErrors(err))
		assert.NotContains(t, err.Error(), "not a valid pem")
		assert.Nil(t, dest)
	})
}

// TestPrivateKeyJWTFlowWithCustomDiscoveryPath checks that the discovery path of the
// configuration is where the destination fetches the OIDC discovery document.
func TestPrivateKeyJWTFlowWithCustomDiscoveryPath(t *testing.T) {
	t.Parallel()

	const discoveryPath = "custom/discovery"

	var testServer *httptest.Server
	testServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/realms/my-realm/"+discoveryPath:
			w.Header().Set("Content-Type", "application/json")
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]string{
				"issuer":         testServer.URL + "/realms/my-realm",
				"token_endpoint": testServer.URL + "/oauth/token",
			}))
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			w.Header().Set("Content-Type", "application/json")
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"access_token": "generated-jwt-bearer-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
			}))
		case r.Method == http.MethodPost && r.URL.Path == "/api/publish/my-client":
			assert.Equal(t, "Bearer generated-jwt-bearer-token", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(testServer.Close)

	dest, err := NewDestination(Config{Endpoint: testServer.URL + "/api/publish", Auth: Auth{
		Method: AuthMethodPrivateKeyJWT, ClientID: "my-client", PrivateKey: testSecret(t, encodePKCS8PEM(t, generateTestRSAKey(t))),
		Issuer: testServer.URL + "/realms/my-realm", DiscoveryPath: discoveryPath,
	}})
	require.NoError(t, err)

	require.NoError(t, dest.SendData(t.Context(), &destination.Data{}))
}
