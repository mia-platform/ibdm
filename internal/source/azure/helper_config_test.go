// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

// Fictional identifiers and names of the configuration tests.
const (
	testConfigSubscriptionID = "00000000-0000-0000-0000-000000000001"
	testTenantID             = "00000000-0000-0000-0000-000000000002"
	testClientID             = "00000000-0000-0000-0000-000000000003"
	testClientSecret         = "my-client-secret-value"
	testResourceID           = "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/my-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/my-identity"
	testTokenFile            = "/var/run/secrets/azure/tokens/my-token"
	testNamespace            = "my-namespace"
	testEventHub             = "my-hub"
	testConsumerGroup        = "my-consumer-group"
	testContainer            = "my-container"
	testAccountName          = "mystorage"

	// testNamespaceConnectionString is a connection string of an Event Hubs namespace, without an
	// EntityPath, and testEventHubConnectionString one of an Event Hub.
	testNamespaceConnectionString = "Endpoint=sb://my-namespace.servicebus.windows.net/;SharedAccessKeyName=my-policy;SharedAccessKey=not-a-real-key"
	testEventHubConnectionString  = testNamespaceConnectionString + ";EntityPath=" + testEventHub
	// testBlobConnectionString is a connection string of a storage account with a shared access
	// signature.
	testBlobConnectionString = "BlobEndpoint=https://mystorage.blob.core.windows.net/;SharedAccessSignature=sv=not-a-real-signature"
)

// testCertificate returns the PEM certificate of a fictional service principal, signed by key,
// for the public key of key.
func testCertificate(t *testing.T, key crypto.Signer) string {
	t.Helper()

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "my-service-principal"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: der}))
}

// testPrivateKey returns key as an unencrypted PKCS #8 PEM block.
func testPrivateKey(t *testing.T, key crypto.Signer) string {
	t.Helper()

	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: der}))
}

// testRSAKey returns an RSA key generated for the test.
func testRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

// testECKey returns an elliptic curve key generated for the test.
func testECKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return key
}

// testCertificateAndKey returns the PEM certificate of a fictional service principal followed by
// its unencrypted RSA private key, both generated for the test.
func testCertificateAndKey(t *testing.T) string {
	t.Helper()

	key := testRSAKey(t)
	return testCertificate(t, key) + testPrivateKey(t, key)
}

// secretRef returns a secret.Ref holding value, as a plain string in a document decodes to.
func secretRef(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

// jsonString returns value as a JSON string literal.
func jsonString(t *testing.T, value string) string {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

// decodeConfig decodes document, a source block without its type, over the defaults and resolves
// its secrets, as the configuration loader does.
func decodeConfig(t *testing.T, document string) Config {
	t.Helper()

	cfg := DefaultConfig()
	require.NoError(t, settings.DecodeStrict([]byte(document), &cfg))
	require.NoError(t, settings.ResolveSecrets(&cfg))
	return cfg
}

// runConfig returns a configuration valid in every mode, with the subscription of the tests and
// an Event Hub and a checkpoint store connected with connection strings.
func runConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.SubscriptionID = testConfigSubscriptionID
	cfg.Connections.EventHub = EventHubConnection{
		AuthMethod: AuthMethodConnectionString,
		Secrets:    EventHubSecrets{ConnectionString: secretRef(t, testEventHubConnectionString)},
	}
	cfg.Connections.CheckpointStore = CheckpointStoreConnection{
		AuthMethod: AuthMethodConnectionString,
		Parameters: CheckpointStoreParameters{Container: testContainer},
		Secrets:    CheckpointStoreSecrets{ConnectionString: secretRef(t, testBlobConnectionString)},
	}
	return cfg
}

// credentialsConfig returns runConfig with the credentials connection.
func credentialsConfig(t *testing.T, connection CredentialsConnection) Config {
	t.Helper()

	cfg := runConfig(t)
	cfg.Connections.Credentials = connection
	return cfg
}
