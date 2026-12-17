// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"net/url"
	"path/filepath"
	"testing"

	"github.com/caarlos0/env/v11"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInitialization builds the destination from the environment, as the CLI does.
func TestInitialization(t *testing.T) {
	t.Run("without envs", func(t *testing.T) {
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, env.VarIsNotSetError{Key: "MIA_CATALOG_ENDPOINT"})
		assert.Nil(t, dest)
	})

	t.Run("with required env", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		dest, err := newDestinationFromEnv()
		require.NoError(t, err)
		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)

		assert.Equal(t, "http://localhost:8080/custom-catalog", catalogDestination.CatalogEndpoint)
		assert.Empty(t, catalogDestination.ClientID)
		assert.Empty(t, catalogDestination.ClientSecret)
		assert.Equal(t, "http://localhost:8080/oauth/token", catalogDestination.AuthEndpoint)
	})

	t.Run("without explicit auth endpoint", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_CLIENT_SECRET", "client-secret")
		dest, err := newDestinationFromEnv()
		assert.NoError(t, err)
		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)

		assert.Equal(t, "http://localhost:8080/custom-catalog", catalogDestination.CatalogEndpoint)
		assert.Equal(t, "client-id", catalogDestination.ClientID)
		assert.Equal(t, "client-secret", catalogDestination.ClientSecret)
		assert.Equal(t, "http://localhost:8080/oauth/token", catalogDestination.AuthEndpoint)
	})

	t.Run("with explicit auth endpoint", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_CLIENT_SECRET", "client-secret")
		t.Setenv("MIA_CATALOG_AUTH_ENDPOINT", "http://localhost:8081/custom/auth")
		dest, err := newDestinationFromEnv()
		assert.NoError(t, err)
		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)

		assert.Equal(t, "http://localhost:8080/custom-catalog", catalogDestination.CatalogEndpoint)
		assert.Equal(t, "client-id", catalogDestination.ClientID)
		assert.Equal(t, "client-secret", catalogDestination.ClientSecret)
		assert.Equal(t, "http://localhost:8081/custom/auth", catalogDestination.AuthEndpoint)
	})

	t.Run("with invalid endpoint URL", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://%41:8080/") // invalid URL
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, url.EscapeError("%41"))
		assert.Nil(t, dest)
	})

	t.Run("missing secret with client id", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, errMissingClientSecret)
		assert.Nil(t, dest)
	})

	t.Run("missing secret with client id", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_SECRET", "client-secret")
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, errMissingClientID)
		assert.Nil(t, dest)
	})

	t.Run("invalid auth endpoint", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_AUTH_ENDPOINT", "http://%41:8080/") // invalid URL
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, url.EscapeError("%41"))
		assert.Nil(t, dest)
	})

	t.Run("invalid issuer", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_ISSUER", "http://%41:8080/") // invalid URL
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, url.EscapeError("%41"))
		assert.Nil(t, dest)
	})

	t.Run("invalid issuer metadata", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_ISSUER_METADATA", "http://%41:8080/") // invalid URL
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, url.EscapeError("%41"))
		assert.Nil(t, dest)
	})

	t.Run("invalid token endpoint", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_TOKEN_ENDPOINT", "http://%41:8080/") // invalid URL
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, url.EscapeError("%41"))
		assert.Nil(t, dest)
	})

	t.Run("with private key and client id", func(t *testing.T) {
		keyPath := filepath.Join(t.TempDir(), "private-key.pem")
		writeTestFile(t, keyPath, encodePKCS8PEM(t, generateTestRSAKey(t)))

		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", keyPath)
		t.Setenv("MIA_CATALOG_ISSUER", "http://localhost:8081/issuer")
		dest, err := newDestinationFromEnv()
		require.NoError(t, err)
		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)

		assert.Equal(t, "client-id", catalogDestination.ClientID)
		assert.Equal(t, DefaultDiscoveryPath, catalogDestination.DiscoveryPath)
		assert.Empty(t, catalogDestination.ClientSecret)
		assert.Equal(t, "http://localhost:8081/issuer", catalogDestination.Issuer)
		// AuthEndpoint keeps its client-credentials default even in private-key mode, where it is
		// unused: it is not consulted by the private-key JWT branch.
		assert.Equal(t, "http://localhost:8080/oauth/token", catalogDestination.AuthEndpoint)
		require.NotNil(t, catalogDestination.keys)
		assert.NotNil(t, catalogDestination.keys.PrivateKey)
	})

	t.Run("private key without issuer config", func(t *testing.T) {
		keyPath := filepath.Join(t.TempDir(), "private-key.pem")
		writeTestFile(t, keyPath, encodePKCS8PEM(t, generateTestRSAKey(t)))

		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", keyPath)
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, errMissingIssuerConfig)
		assert.Nil(t, dest)
	})

	t.Run("with custom scope", func(t *testing.T) {
		keyPath := filepath.Join(t.TempDir(), "private-key.pem")
		writeTestFile(t, keyPath, encodePKCS8PEM(t, generateTestRSAKey(t)))

		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", keyPath)
		t.Setenv("MIA_CATALOG_ISSUER", "http://localhost:8081/issuer")
		t.Setenv("MIA_CATALOG_CUSTOM_SCOPE", "organization:custom")
		dest, err := newDestinationFromEnv()
		require.NoError(t, err)
		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)

		assert.Equal(t, "organization:custom", catalogDestination.CustomScope)
	})

	t.Run("without custom scope", func(t *testing.T) {
		keyPath := filepath.Join(t.TempDir(), "private-key.pem")
		writeTestFile(t, keyPath, encodePKCS8PEM(t, generateTestRSAKey(t)))

		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", keyPath)
		t.Setenv("MIA_CATALOG_ISSUER", "http://localhost:8081/issuer")
		dest, err := newDestinationFromEnv()
		require.NoError(t, err)
		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)

		// MIA_CATALOG_CUSTOM_SCOPE has no default: when unset the scope must remain empty.
		assert.Empty(t, catalogDestination.CustomScope)
	})

	t.Run("with private key, client id and custom issuer metadata/token endpoint", func(t *testing.T) {
		keyPath := filepath.Join(t.TempDir(), "private-key.pem")
		writeTestFile(t, keyPath, encodePKCS8PEM(t, generateTestRSAKey(t)))

		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", keyPath)
		t.Setenv("MIA_CATALOG_ISSUER_METADATA", "http://localhost:8081/custom/metadata")
		t.Setenv("MIA_CATALOG_TOKEN_ENDPOINT", "http://localhost:8081/custom/token")
		dest, err := newDestinationFromEnv()
		require.NoError(t, err)
		catalogDestination, ok := dest.(*catalogDestination)
		require.True(t, ok)

		assert.Equal(t, "http://localhost:8081/custom/metadata", catalogDestination.IssuerMetadata)
		assert.Equal(t, "http://localhost:8081/custom/token", catalogDestination.TokenEndpoint)
	})

	t.Run("private key with unreadable file", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", filepath.Join(t.TempDir(), "does-not-exist.pem"))
		t.Setenv("MIA_CATALOG_ISSUER", "http://localhost:8081/issuer")
		dest, err := newDestinationFromEnv()
		assert.ErrorContains(t, err, "cannot read private key from")
		assert.Nil(t, dest)
	})

	t.Run("private key without client id", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", "fictional-private-key-path")
		t.Setenv("MIA_CATALOG_ISSUER", "http://localhost:8081/issuer")
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, errMissingClientIDForPrivKey)
		assert.Nil(t, dest)
	})

	t.Run("private key with client secret", func(t *testing.T) {
		t.Setenv("MIA_CATALOG_ENDPOINT", "http://localhost:8080/custom-catalog")
		t.Setenv("MIA_CATALOG_CLIENT_ID", "client-id")
		t.Setenv("MIA_CATALOG_CLIENT_SECRET", "client-secret")
		t.Setenv("MIA_CATALOG_PRIVATE_KEY_PATH", "fictional-private-key-path")
		dest, err := newDestinationFromEnv()
		assert.ErrorIs(t, err, errPrivateKeyWithClientSecret)
		assert.Nil(t, dest)
	})
}
