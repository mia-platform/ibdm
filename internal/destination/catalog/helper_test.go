// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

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

// encodePublicKeyPEM PEM-encodes the public key of key.
func encodePublicKeyPEM(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// encodeCertificatePEM PEM-encodes a fictional self-signed certificate of key.
func encodeCertificatePEM(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "my-client.example.com"},
		NotBefore:    now,
		NotAfter:     now.Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// newTestPrivateKeyFor builds the jwk.Keys of key, as NewDestination does from a PEM key, usable as
// catalogDestination.keys. key is fictional test material, never used outside of the package tests.
func newTestPrivateKeyFor(t *testing.T, key *rsa.PrivateKey) *jwk.Keys {
	t.Helper()

	keys, err := jwk.LoadKeys([]byte(encodePKCS8PEM(t, key)), "")
	require.NoError(t, err)

	return keys
}
