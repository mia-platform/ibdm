// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jwk

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/require"
)

// MockRSAPEM generates a test-only private key PEM.
func MockRSAPEM(tb testing.TB) string {
	tb.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		tb.Fatalf("cannot generate mock RSA key: %v", err)
	}

	pkcs8Bytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		tb.Fatalf("cannot marshal mock RSA key: %v", err)
	}

	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8Bytes})
	if pemBytes == nil {
		tb.Fatal("cannot encode mock RSA key to PEM")
	}

	return string(pemBytes)
}

func TestLoadKeys(t *testing.T) {
	t.Parallel()

	t.Run("derives the key ID from the key", func(t *testing.T) {
		t.Parallel()

		keys, err := LoadKeys([]byte(MockRSAPEM(t)), "")
		require.NoError(t, err)

		require.NotNil(t, keys.PrivateKey)
		require.NotEmpty(t, keys.JWKSBytes)

		// JWKS must be valid JSON with a "keys" array.
		var jwks map[string]any
		require.NoError(t, json.Unmarshal(keys.JWKSBytes, &jwks))
		keysArr, ok := jwks["keys"].([]any)
		require.True(t, ok, "JWKS must have a 'keys' array")
		require.Len(t, keysArr, 1)

		// The single key must carry a kid and have use=sig.
		entry := keysArr[0].(map[string]any)
		require.NotEmpty(t, entry["kid"], "public key must have a kid")
		require.Equal(t, "sig", entry["use"])

		// The private key must have the same kid as the public key in the JWKS.
		kid, ok := keys.PrivateKey.KeyID()
		require.True(t, ok)
		require.Equal(t, entry["kid"], kid)
	})

	t.Run("uses custom key ID when provided", func(t *testing.T) {
		t.Parallel()

		const customKID = "my-custom-kid"
		keys, err := LoadKeys([]byte(MockRSAPEM(t)), customKID)
		require.NoError(t, err)

		// The public key in the JWKS must carry the custom kid.
		var jwks map[string]any
		require.NoError(t, json.Unmarshal(keys.JWKSBytes, &jwks))
		keysArr, ok := jwks["keys"].([]any)
		require.True(t, ok, "JWKS must have a 'keys' array")
		require.Len(t, keysArr, 1)

		entry := keysArr[0].(map[string]any)
		require.Equal(t, customKID, entry["kid"])

		// The private key must carry the same custom kid.
		kid, ok := keys.PrivateKey.KeyID()
		require.True(t, ok)
		require.Equal(t, customKID, kid)
	})

	t.Run("empty PEM returns error", func(t *testing.T) {
		t.Parallel()

		_, err := LoadKeys(nil, "")
		require.ErrorContains(t, err, "cannot parse private key PEM")
	})

	t.Run("invalid PEM returns error", func(t *testing.T) {
		t.Parallel()

		_, err := LoadKeys([]byte("not a valid pem"), "")
		require.ErrorContains(t, err, "cannot parse private key PEM")
	})
}
