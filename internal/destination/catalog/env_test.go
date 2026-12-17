// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/destination"
)

// newDestinationFromEnv builds the destination from the environment, as the CLI does.
func newDestinationFromEnv() (destination.Sender, error) {
	cfg, err := ConfigFromEnv()
	if err != nil {
		return nil, err
	}
	return NewDestination(cfg)
}

func TestConfigFromEnvSelectsTheAuthMethod(t *testing.T) {
	const (
		endpoint     = "https://catalog.example.com/api/items"
		privateKey   = "fictional-private-key-content\n"
		clientID     = "my-client"
		clientSecret = "my-client-secret"
	)
	keyPath := filepath.Join(t.TempDir(), "private-key.pem")
	writeTestFile(t, keyPath, privateKey)

	t.Run("none", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", endpoint)
		t.Setenv("MIA_CATALOG_ISSUER", "https://issuer.example.com")
		t.Setenv("CUSTOM_KEY_ID", "my-key")

		cfg, err := ConfigFromEnv()
		require.NoError(t, err)

		expected := DefaultConfig()
		expected.Endpoint = endpoint
		assert.Equal(t, expected, cfg, "the variables of the other methods are not used")
	})

	t.Run("client credentials", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", endpoint)
		t.Setenv("MIA_CATALOG_CLIENT_ID", clientID)
		t.Setenv("MIA_CATALOG_CLIENT_SECRET", clientSecret)
		t.Setenv("MIA_CATALOG_AUTH_ENDPOINT", "https://auth.example.com/oauth/token")
		t.Setenv("MIA_CATALOG_TOKEN_ENDPOINT", "https://other.example.com/token")
		t.Setenv("OIDC_DISCOVERY_PATH", "custom/discovery")

		cfg, err := ConfigFromEnv()
		require.NoError(t, err)

		assert.Equal(t, endpoint, cfg.Endpoint)
		assert.Equal(t, AuthMethodClientCredentials, cfg.Auth.Method)
		assert.Equal(t, clientID, cfg.Auth.ClientID)
		assert.True(t, cfg.Auth.ClientSecret.IsLiteral())
		assert.Equal(t, clientSecret, cfg.Auth.ClientSecret.Read())
		assert.Equal(t, "https://auth.example.com/oauth/token", cfg.Auth.TokenEndpoint, "the token endpoint of the client credentials flow")
		assert.True(t, cfg.Auth.PrivateKey.IsZero())
		assert.Equal(t, DefaultDiscoveryPath, cfg.Auth.DiscoveryPath)
		require.NoError(t, cfg.Validate())
	})

	t.Run("private-key JWT", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", endpoint)
		t.Setenv("MIA_CATALOG_CLIENT_ID", clientID)
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", keyPath)
		t.Setenv("MIA_CATALOG_AUTH_ENDPOINT", "https://auth.example.com/oauth/token")
		t.Setenv("MIA_CATALOG_TOKEN_ENDPOINT", "https://issuer.example.com/token")
		t.Setenv("MIA_CATALOG_ISSUER", "https://issuer.example.com")
		t.Setenv("MIA_CATALOG_ISSUER_METADATA", "https://issuer.example.com/metadata")
		t.Setenv("MIA_CATALOG_CUSTOM_SCOPE", "catalog:write")
		t.Setenv("CUSTOM_KEY_ID", "my-key")
		t.Setenv("OIDC_DISCOVERY_PATH", "custom/discovery")

		cfg, err := ConfigFromEnv()
		require.NoError(t, err)

		assert.Equal(t, endpoint, cfg.Endpoint)
		assert.Equal(t, AuthMethodPrivateKeyJWT, cfg.Auth.Method)
		assert.Equal(t, clientID, cfg.Auth.ClientID)
		assert.True(t, cfg.Auth.ClientSecret.IsZero())
		assert.True(t, cfg.Auth.PrivateKey.IsLiteral())
		assert.Equal(t, privateKey, cfg.Auth.PrivateKey.Read(), "the content of the key file, unchanged")
		assert.Equal(t, "my-key", cfg.Auth.KeyID)
		assert.Equal(t, "https://issuer.example.com/token", cfg.Auth.TokenEndpoint, "the token endpoint of private-key JWT")
		assert.Equal(t, "https://issuer.example.com", cfg.Auth.Issuer)
		assert.Equal(t, "https://issuer.example.com/metadata", cfg.Auth.IssuerMetadata)
		assert.Equal(t, "catalog:write", cfg.Auth.Scope)
		assert.Equal(t, "custom/discovery", cfg.Auth.DiscoveryPath)
		require.NoError(t, cfg.Validate())
	})

	t.Run("private-key JWT with the default discovery path", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", endpoint)
		t.Setenv("MIA_CATALOG_CLIENT_ID", clientID)
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", keyPath)
		t.Setenv("MIA_CATALOG_ISSUER", "https://issuer.example.com")

		cfg, err := ConfigFromEnv()
		require.NoError(t, err)

		assert.Equal(t, DefaultDiscoveryPath, cfg.Auth.DiscoveryPath)
		assert.Empty(t, cfg.Auth.KeyID)
	})
}

func TestConfigFromEnvErrorsAreCatalogErrors(t *testing.T) {
	t.Setenv("MIA_CATALOG_ENDPOINT", "https://catalog.example.com")
	t.Setenv("MIA_CATALOG_CLIENT_ID", "my-client")

	_, err := ConfigFromEnv()

	var catalogErr *CatalogError
	require.ErrorAs(t, err, &catalogErr)
	require.ErrorIs(t, err, errMissingClientSecret)
	assert.Equal(t, "catalog: "+errMissingClientSecret.Error(), err.Error())
}
