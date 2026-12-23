// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/azure"
)

// Fictional identifiers, names and connection strings of the azure documents.
const (
	azureSubscriptionID = "00000000-0000-0000-0000-000000000001"
	azureTenantID       = "00000000-0000-0000-0000-000000000002"
	azureClientID       = "00000000-0000-0000-0000-000000000003"
	azureResourceID     = "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/my-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/my-identity"
	azureTokenFile      = "/var/run/secrets/azure/tokens/my-token"

	azureNamespaceConnectionString = "Endpoint=sb://my-namespace.servicebus.windows.net/;SharedAccessKeyName=my-policy;SharedAccessKey=not-a-real-key"
	azureEventHubConnectionString  = azureNamespaceConnectionString + ";EntityPath=my-hub"
	azureBlobConnectionString      = "BlobEndpoint=https://mystorage.blob.core.windows.net/;SharedAccessSignature=sv=not-a-real-signature"
)

// azureDocument returns a document of the azure integration whose source block holds the
// subscription and the fields fields.
func azureDocument(fields string) string {
	if fields != "" {
		fields = ", " + fields
	}
	return `{
  "version": 1,
  "source": {"type": "azure", "subscriptionId": "` + azureSubscriptionID + `"` + fields + `},
  "destination": {"type": "stdout"}
}`
}

// azureConnections returns a connections field with the credentials connection credentials, if
// any, and an Event Hub and a checkpoint store reached with connection strings read from files.
func azureConnections(t *testing.T, credentials string) string {
	t.Helper()

	if credentials != "" {
		credentials = `"credentials": ` + credentials + `, `
	}
	eventHubPath := secretFile(t, "event-hub-connection-string", azureEventHubConnectionString)
	blobPath := secretFile(t, "blob-connection-string", azureBlobConnectionString)
	return `"connections": {` + credentials + `
    "eventHub": {"authMethod": "connection-string", "secrets": {"connection-string": ` + fileSecret(eventHubPath) + `}},
    "checkpointStore": {"authMethod": "connection-string", "parameters": {"container": "my-container"}, "secrets": {"connection-string": ` + fileSecret(blobPath) + `}}}`
}

// azureCertificate returns the PEM certificate of a fictional service principal followed by its
// unencrypted private key, both generated for the test.
func azureCertificate(t *testing.T) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "my-service-principal"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	privateKey, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate})) +
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateKey}))
}

func TestLoadAzureCredentials(t *testing.T) {
	t.Parallel()

	certificate := azureCertificate(t)
	certificatePath := secretFile(t, "certificate.pem", certificate)
	clientSecretPath := secretFile(t, "client-secret", testTokenValue)
	servicePrincipal := `"parameters": {"tenant-id": "` + azureTenantID + `", "client-id": "` + azureClientID + `"}`

	testCases := map[string]struct {
		credentials string
		check       func(t *testing.T, connection azure.CredentialsConnection)
	}{
		"no credentials": {
			check: func(t *testing.T, connection azure.CredentialsConnection) {
				t.Helper()
				assert.Equal(t, azure.CredentialsConnection{AuthMethod: azure.AuthMethodDefault}, connection)
			},
		},
		"default": {
			credentials: `{"name": "my-connection", "authMethod": "default"}`,
			check: func(t *testing.T, connection azure.CredentialsConnection) {
				t.Helper()
				assert.Equal(t, azure.AuthMethodDefault, connection.AuthMethod)
				assert.Equal(t, "my-connection", connection.Name)
			},
		},
		"client-secret": {
			credentials: `{"authMethod": "client-secret", ` + servicePrincipal + `, "secrets": {"client-secret": ` + fileSecret(clientSecretPath) + `}}`,
			check: func(t *testing.T, connection azure.CredentialsConnection) {
				t.Helper()
				assert.Equal(t, azure.AuthMethodClientSecret, connection.AuthMethod)
				assert.Equal(t, azure.CredentialsParameters{TenantID: azureTenantID, ClientID: azureClientID}, connection.Parameters)
				assert.Equal(t, testTokenValue, connection.Secrets.ClientSecret.Read())
			},
		},
		"client-certificate": {
			credentials: `{"authMethod": "client-certificate", ` + servicePrincipal + `, "secrets": {"certificate": ` + fileSecret(certificatePath) + `}}`,
			check: func(t *testing.T, connection azure.CredentialsConnection) {
				t.Helper()
				assert.Equal(t, azure.AuthMethodClientCertificate, connection.AuthMethod)
				assert.Equal(t, strings.TrimSuffix(certificate, "\n"), strings.TrimSuffix(connection.Secrets.Certificate.Read(), "\n"))
			},
		},
		"workload-identity": {
			credentials: `{"authMethod": "workload-identity", "parameters": {"tenant-id": "` + azureTenantID + `", "client-id": "` + azureClientID + `", "token-file": "` + azureTokenFile + `"}}`,
			check: func(t *testing.T, connection azure.CredentialsConnection) {
				t.Helper()
				assert.Equal(t, azure.AuthMethodWorkloadIdentity, connection.AuthMethod)
				assert.Equal(t, azure.CredentialsParameters{TenantID: azureTenantID, ClientID: azureClientID, TokenFile: azureTokenFile}, connection.Parameters)
			},
		},
		"managed-identity with a client id": {
			credentials: `{"authMethod": "managed-identity", "parameters": {"client-id": "` + azureClientID + `"}}`,
			check: func(t *testing.T, connection azure.CredentialsConnection) {
				t.Helper()
				assert.Equal(t, azure.AuthMethodManagedIdentity, connection.AuthMethod)
				assert.Equal(t, azure.CredentialsParameters{ClientID: azureClientID}, connection.Parameters)
			},
		},
		"managed-identity with a resource id": {
			credentials: `{"authMethod": "managed-identity", "parameters": {"resource-id": "` + azureResourceID + `"}}`,
			check: func(t *testing.T, connection azure.CredentialsConnection) {
				t.Helper()
				assert.Equal(t, azure.CredentialsParameters{ResourceID: azureResourceID}, connection.Parameters)
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			document := azureDocument(azureConnections(t, tc.credentials))
			for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
				loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: mode})
				require.NoError(t, err, "mode %q", mode)
				assert.Equal(t, "azure", loaded.Integration.Name)
				assert.Empty(t, loaded.Warnings)

				cfg, ok := loaded.Source.(*azure.Config)
				require.True(t, ok, "the source block decodes into the configuration of the integration")
				assert.Equal(t, azureSubscriptionID, cfg.SubscriptionID)
				assert.Equal(t, azure.DefaultConsumerGroup, cfg.EventHub.ConsumerGroup)
				tc.check(t, cfg.Connections.Credentials)

				src, err := loaded.Integration.New(t.Context(), loaded.Source)
				require.NoError(t, err)
				assert.IsType(t, &azure.Source{}, src)
			}
		})
	}
}

func TestLoadAzureRunConnections(t *testing.T) {
	t.Parallel()

	eventHubPath := secretFile(t, "event-hub-connection-string", azureNamespaceConnectionString)
	blobPath := secretFile(t, "blob-connection-string", azureBlobConnectionString)

	testCases := map[string]struct {
		connections string
		check       func(t *testing.T, connections azure.Connections)
	}{
		"connection strings": {
			connections: `"eventHub": {"authMethod": "connection-string", "parameters": {"name": "my-hub"}, "secrets": {"connection-string": ` + fileSecret(eventHubPath) + `}},
				"checkpointStore": {"authMethod": "connection-string", "parameters": {"container": "my-container"}, "secrets": {"connection-string": ` + fileSecret(blobPath) + `}}`,
			check: func(t *testing.T, connections azure.Connections) {
				t.Helper()
				assert.Equal(t, azure.AuthMethodConnectionString, connections.EventHub.AuthMethod)
				assert.Equal(t, azure.EventHubParameters{Name: "my-hub"}, connections.EventHub.Parameters)
				assert.Equal(t, azureNamespaceConnectionString, connections.EventHub.Secrets.ConnectionString.Read())
				assert.Equal(t, azure.AuthMethodConnectionString, connections.CheckpointStore.AuthMethod)
				assert.Equal(t, azure.CheckpointStoreParameters{Container: "my-container"}, connections.CheckpointStore.Parameters)
				assert.Equal(t, azureBlobConnectionString, connections.CheckpointStore.Secrets.ConnectionString.Read())
			},
		},
		"azure identity": {
			connections: `"credentials": {"authMethod": "managed-identity"},
				"eventHub": {"authMethod": "azure-identity", "parameters": {"name": "my-hub", "namespace": "my-namespace"}},
				"checkpointStore": {"authMethod": "azure-identity", "parameters": {"container": "my-container", "account-name": "mystorage"}}`,
			check: func(t *testing.T, connections azure.Connections) {
				t.Helper()
				assert.Equal(t, azure.AuthMethodAzureIdentity, connections.EventHub.AuthMethod)
				assert.Equal(t, azure.EventHubParameters{Name: "my-hub", Namespace: "my-namespace"}, connections.EventHub.Parameters)
				assert.True(t, connections.EventHub.Secrets.ConnectionString.IsZero())
				assert.Equal(t, azure.AuthMethodAzureIdentity, connections.CheckpointStore.AuthMethod)
				assert.Equal(t, azure.CheckpointStoreParameters{Container: "my-container", AccountName: "mystorage"}, connections.CheckpointStore.Parameters)
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			document := azureDocument(`"eventHub": {"consumerGroup": "my-consumer-group"}, "connections": {` + tc.connections + `}`)
			loaded, err := Load(strings.NewReader(document), LoadOptions{Mode: settings.ModeRun})
			require.NoError(t, err)
			assert.Empty(t, loaded.Warnings)

			cfg, ok := loaded.Source.(*azure.Config)
			require.True(t, ok)
			assert.Equal(t, "my-consumer-group", cfg.EventHub.ConsumerGroup)
			tc.check(t, cfg.Connections)

			src, err := loaded.Integration.New(t.Context(), loaded.Source)
			require.NoError(t, err)
			assert.IsType(t, &azure.Source{}, src)
		})
	}
}

func TestLoadAzureDocumentDefaults(t *testing.T) {
	t.Parallel()

	loaded, err := Load(strings.NewReader(azureDocument("")), LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Warning{
		{Mode: settings.ModeRun, Message: "missing setting: /source/connections/eventHub: required in run mode"},
		{Mode: settings.ModeRun, Message: "missing setting: /source/connections/checkpointStore: required in run mode"},
	}, loaded.Warnings, "without a mode, the rules of run mode are warnings")

	cfg, ok := loaded.Source.(*azure.Config)
	require.True(t, ok)
	expected := azure.DefaultConfig()
	expected.SubscriptionID = azureSubscriptionID
	assert.Equal(t, expected, *cfg)

	loaded, err = Load(strings.NewReader(azureDocument("")), LoadOptions{Mode: settings.ModeSync})
	require.NoError(t, err, "sync mode needs no Event Hub")
	assert.Empty(t, loaded.Warnings)
	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &azure.Source{}, src)
}
