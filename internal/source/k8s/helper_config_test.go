// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	testBearerToken = "my-token"
	testContext     = "my-context"
)

// testKubeconfig is a kubeconfig with two contexts, first (the current one) and second, on two
// clusters, with a user that authenticates with a token.
const testKubeconfig = `apiVersion: v1
kind: Config
current-context: first
clusters:
  - name: first-cluster
    cluster:
      server: https://first.example.com
  - name: second-cluster
    cluster:
      server: https://second.example.com:6443
users:
  - name: my-user
    user:
      token: my-token
contexts:
  - name: first
    context:
      cluster: first-cluster
      user: my-user
  - name: second
    context:
      cluster: second-cluster
      user: my-user
`

// User blocks of a kubeconfig, for kubeconfigWithUser.
const (
	tokenUser = `
      token: my-token`
	execUser = `
      exec:
        apiVersion: client.authentication.k8s.io/v1
        command: my-credential-helper
        interactiveMode: Never`
	authProviderUser = `
      auth-provider:
        name: my-provider`
)

// kubeconfigWithUser returns a kubeconfig whose current context is currentContext, with the
// contexts first (on https://first.example.com) and my-context (on the cluster my-cluster), and
// whose only user is user, a block of the user fields.
func kubeconfigWithUser(currentContext, user string) string {
	return `apiVersion: v1
kind: Config
current-context: "` + currentContext + `"
clusters:
  - name: first-cluster
    cluster:
      server: https://first.example.com
  - name: my-cluster
    cluster:
      server: https://k8s.example.com:6443
users:
  - name: my-user
    user:` + user + `
contexts:
  - name: first
    context:
      cluster: first-cluster
      user: my-user
  - name: my-context
    context:
      cluster: my-cluster
      user: my-user
`
}

// testCACert returns the PEM certificate of a self-signed certificate authority generated for the
// test.
func testCACert(t *testing.T) string {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "my-ca.example.com"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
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

// tokenConfig returns a configuration of the service-account-token method with the API server at
// apiServer and the test bearer token.
func tokenConfig(t *testing.T, apiServer string) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodServiceAccountToken
	cfg.Connection.Parameters.APIServer = apiServer
	cfg.Connection.Secrets.BearerToken = secretRef(t, testBearerToken)
	return cfg
}

// kubeconfigConfig returns a configuration of the kubeconfig method with content as the kubeconfig
// and contextName as the context.
func kubeconfigConfig(t *testing.T, content, contextName string) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodKubeconfig
	cfg.Connection.Parameters.Context = contextName
	cfg.Connection.Secrets.Kubeconfig = secretRef(t, content)
	return cfg
}

// inClusterMethodConfig returns a configuration of the in-cluster method.
func inClusterMethodConfig() Config {
	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodInCluster
	return cfg
}

// inClusterUnavailable reads the in-cluster configuration as a process that does not run in a pod.
func inClusterUnavailable() (*rest.Config, error) {
	return nil, rest.ErrNotInCluster
}

// inClusterAt returns a function that reads the in-cluster configuration of a pod whose API server
// is at host, with the test token and a certificate authority generated for the test written to a
// temporary directory, as Kubernetes mounts them into a pod.
func inClusterAt(t *testing.T, host string) inClusterConfigFunc {
	t.Helper()

	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	caFile := filepath.Join(dir, "ca.crt")
	require.NoError(t, os.WriteFile(tokenFile, []byte(testBearerToken), 0o600))
	require.NoError(t, os.WriteFile(caFile, []byte(testCACert(t)), 0o600))
	return func() (*rest.Config, error) {
		return &rest.Config{
			Host:            host,
			BearerTokenFile: tokenFile,
			TLSClientConfig: rest.TLSClientConfig{CAFile: caFile},
		}, nil
	}
}
