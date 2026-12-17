// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/jwk"
)

const rsaKeyBits = 4096

// generateTestRSAKey creates a fresh RSA key pair to be used as fictional test material. It is
// never used outside of the package tests.
func generateTestRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, rsaKeyBits)
	require.NoError(t, err)
	return key
}

// encodePKCS8PEM PEM-encodes key using the PKCS8 container, matching the format most identity
// providers expect for a "private key" credential.
func encodePKCS8PEM(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()

	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	block := &pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	}
	return string(pem.EncodeToMemory(block))
}

// newTestPrivateKeyFor builds the jwk.Keys of key, as NewDestination does from a PEM key, usable as
// catalogDestination.keys. key is fictional test material, never used outside of the package tests.
func newTestPrivateKeyFor(t *testing.T, key *rsa.PrivateKey) *jwk.Keys {
	t.Helper()

	keys, err := jwk.LoadKeys([]byte(encodePKCS8PEM(t, key)), "")
	require.NoError(t, err)

	return keys
}

// writeTestFile writes content to path, failing the test immediately on error. It is used to
// materialize fictional key material on disk for tests that exercise file-based configuration.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}
