// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	testProject        = "my-project"
	testSubscription   = "my-subscription"
	testSyncParent     = "organizations/123456789"
	testServiceAccount = "sa@my-project.iam.gserviceaccount.com"
	testDelegate       = "delegate@my-project.iam.gserviceaccount.com"
	testScope          = "https://www.googleapis.com/auth/cloud-platform.read-only"
)

// testServiceAccountKey returns the JSON key of a fictional service account, with a private key
// generated for the test.
func testServiceAccountKey(t *testing.T) string {
	t.Helper()

	return testCredentialsJSON(t, serviceAccountKeyType)
}

// testCredentialsJSON returns a JSON key of a fictional service account whose type field is
// fileType, with a private key generated for the test.
func testCredentialsJSON(t *testing.T, fileType string) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	data, err := json.Marshal(map[string]string{
		"type":         fileType,
		"project_id":   testProject,
		"client_email": testServiceAccount,
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	require.NoError(t, err)
	return string(data)
}

// testExternalAccountFile writes an external account configuration file of a fictional workload
// identity pool whose type field is fileType, and returns its absolute path.
func testExternalAccountFile(t *testing.T, fileType string) string {
	t.Helper()

	data, err := json.Marshal(map[string]any{
		"type":               fileType,
		"audience":           "//iam.googleapis.com/projects/123456789/locations/global/workloadIdentityPools/my-pool/providers/my-provider",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url":          "https://sts.googleapis.com/v1/token",
		"credential_source":  map[string]string{"file": "/var/run/my-token"},
	})
	require.NoError(t, err)
	return writeTestFile(t, string(data))
}

// writeTestFile writes content to a file in a temporary directory and returns its absolute path.
func writeTestFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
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

// methodConfig returns a configuration of the authentication method with the sync parent and the
// Pub/Sub subscription of the tests, so that it is valid in every mode once the method has what it
// needs.
func methodConfig(method string) Config {
	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = method
	cfg.SyncParent = testSyncParent
	cfg.Pubsub = PubSubConfig{Project: testProject, Subscription: testSubscription}
	return cfg
}
