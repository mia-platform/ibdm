// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/k8s"
)

// k8sDocument returns a document of the k8s integration with connection as its connection block.
func k8sDocument(connection string) string {
	return `{
  "version": 1,
  "source": {"type": "k8s", "connection": ` + connection + `},
  "destination": {"type": "stdout"}
}`
}

// k8sConnection returns a k8s connection block with the authentication method method, the
// parameters parameters and the secrets secrets.
func k8sConnection(method, parameters, secrets string) string {
	return `{"authMethod": "` + method + `", "parameters": ` + parameters + `, "secrets": ` + secrets + `}`
}

// k8sKubeconfig returns a kubeconfig whose current context, my-context, reaches the cluster at
// https://k8s.example.com:6443 as a user with the fields of user.
func k8sKubeconfig(user string) string {
	return `apiVersion: v1
kind: Config
current-context: my-context
clusters:
  - name: my-cluster
    cluster:
      server: https://k8s.example.com:6443
users:
  - name: my-user
    user:` + user + `
contexts:
  - name: my-context
    context:
      cluster: my-cluster
      user: my-user
`
}

// k8sTokenUser is the fields of a kubeconfig user that authenticates with the test token.
const k8sTokenUser = `
      token: ` + testTokenValue

// k8sJSON returns value as a JSON string literal.
func k8sJSON(t *testing.T, value string) string {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

// k8sCACert returns the PEM certificate of a self-signed certificate authority generated for the
// test.
func k8sCACert(t *testing.T) string {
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

func TestLoadK8sDocument(t *testing.T) {
	t.Parallel()

	caCert := k8sCACert(t)
	tokenPath := secretFile(t, "token", testTokenValue)
	caCertPath := secretFile(t, "ca.crt", caCert)
	encodedCACertPath := secretFile(t, "ca.crt.b64", base64.StdEncoding.EncodeToString([]byte(caCert)))
	kubeconfigPath := secretFile(t, "kubeconfig", k8sKubeconfig(k8sTokenUser))

	testCases := map[string]struct {
		connection string
		check      func(t *testing.T, connection k8s.Connection)
	}{
		"service-account-token with the certificate authority from a file": {
			connection: k8sConnection("service-account-token",
				`{"api-server": "https://k8s.example.com:6443", "cluster-name": "my-cluster"}`,
				`{"bearer-token": `+fileSecret(tokenPath)+`, "ca-cert": `+fileSecret(caCertPath)+`}`),
			check: func(t *testing.T, connection k8s.Connection) {
				t.Helper()
				assert.Equal(t, k8s.AuthMethodServiceAccountToken, connection.AuthMethod)
				assert.Equal(t, "https://k8s.example.com:6443", connection.Parameters.APIServer)
				assert.False(t, connection.Parameters.InsecureSkipVerify)
				assert.Empty(t, connection.Parameters.Context)
				assert.Equal(t, testTokenValue, connection.Secrets.BearerToken.Read())
				assert.Equal(t, caCert, connection.Secrets.CACert.Read(), "one trailing newline is removed from the file")
				assert.True(t, connection.Secrets.Kubeconfig.IsZero())
			},
		},
		"service-account-token with the certificate authority encoded in base64": {
			connection: k8sConnection("service-account-token",
				`{"api-server": "https://k8s.example.com:6443", "cluster-name": "my-cluster"}`,
				`{"bearer-token": `+fileSecret(tokenPath)+`, "ca-cert": {"type": "file", "path": `+k8sJSON(t, encodedCACertPath)+`, "encoding": "base64"}}`),
			check: func(t *testing.T, connection k8s.Connection) {
				t.Helper()
				assert.Equal(t, caCert, connection.Secrets.CACert.Read())
			},
		},
		"service-account-token with the certificate authority as a string": {
			connection: k8sConnection("service-account-token",
				`{"api-server": "https://k8s.example.com:6443", "cluster-name": "my-cluster"}`,
				`{"bearer-token": `+fileSecret(tokenPath)+`, "ca-cert": `+k8sJSON(t, caCert)+`}`),
			check: func(t *testing.T, connection k8s.Connection) {
				t.Helper()
				assert.Equal(t, caCert, connection.Secrets.CACert.Read())
			},
		},
		"kubeconfig": {
			connection: k8sConnection("kubeconfig", `{"context": "my-context", "cluster-name": "my-cluster"}`, `{"kubeconfig": `+fileSecret(kubeconfigPath)+`}`),
			check: func(t *testing.T, connection k8s.Connection) {
				t.Helper()
				assert.Equal(t, k8s.AuthMethodKubeconfig, connection.AuthMethod)
				assert.Empty(t, connection.Parameters.APIServer)
				assert.Equal(t, "my-context", connection.Parameters.Context)
				assert.True(t, connection.Secrets.BearerToken.IsZero())
				assert.True(t, connection.Secrets.CACert.IsZero())
				assert.Equal(t, k8sKubeconfig(k8sTokenUser), connection.Secrets.Kubeconfig.Read())
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
				loaded, err := Load(strings.NewReader(k8sDocument(tc.connection)), LoadOptions{Mode: mode})
				require.NoError(t, err, "mode %q", mode)
				assert.Equal(t, "k8s", loaded.Integration.Name)
				assert.Empty(t, loaded.Warnings)

				cfg, ok := loaded.Source.(*k8s.Config)
				require.True(t, ok, "the source block decodes into the configuration of the integration")
				assert.Equal(t, "my-cluster", cfg.Connection.Parameters.ClusterName)
				tc.check(t, cfg.Connection)

				src, err := loaded.Integration.New(t.Context(), loaded.Source)
				require.NoError(t, err)
				assert.IsType(t, &k8s.Source{}, src)
			}
		})
	}
}

func TestLoadK8sDocumentDefaults(t *testing.T) {
	t.Parallel()

	literalToken := `"` + testTokenValue + `"`
	for name, connection := range map[string]string{
		"service-account-token": k8sConnection("service-account-token", `{"api-server": "https://k8s.example.com"}`, `{"bearer-token": `+literalToken+`}`),
		"kubeconfig":            `{"authMethod": "kubeconfig", "secrets": {"kubeconfig": ` + k8sJSON(t, k8sKubeconfig(k8sTokenUser)) + `}}`,
	} {
		loaded, err := Load(strings.NewReader(k8sDocument(connection)), LoadOptions{})
		require.NoError(t, err, name)
		assert.Empty(t, loaded.Warnings, "%s: no rule depends on the mode", name)

		cfg, ok := loaded.Source.(*k8s.Config)
		require.True(t, ok, name)
		assert.Empty(t, cfg.Connection.Parameters.ClusterName, name)
		assert.True(t, cfg.Connection.Secrets.CACert.IsZero(), name)
		assert.False(t, cfg.Connection.Parameters.InsecureSkipVerify, name)
		assert.Empty(t, cfg.Connection.Parameters.Context, name)

		src, err := loaded.Integration.New(t.Context(), loaded.Source)
		require.NoError(t, err, name)
		assert.IsType(t, &k8s.Source{}, src, name)
	}
}

// TestLoadK8sDocumentInCluster checks the documents of the in-cluster method, which need neither
// parameters nor secrets. The source is not built: it reads the pod the test would run in.
func TestLoadK8sDocumentInCluster(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		connection          string
		expectedClusterName string
	}{
		"method only": {
			connection: `{"authMethod": "in-cluster"}`,
		},
		"empty parameters and secrets": {
			connection: k8sConnection("in-cluster", `{}`, `{}`),
		},
		"cluster name": {
			connection:          `{"authMethod": "in-cluster", "parameters": {"cluster-name": "my-cluster"}}`,
			expectedClusterName: "my-cluster",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun} {
				loaded, err := Load(strings.NewReader(k8sDocument(tc.connection)), LoadOptions{Mode: mode})
				require.NoError(t, err, "mode %q", mode)
				assert.Equal(t, "k8s", loaded.Integration.Name)
				assert.Empty(t, loaded.Warnings)

				cfg, ok := loaded.Source.(*k8s.Config)
				require.True(t, ok, "the source block decodes into the configuration of the integration")
				assert.Equal(t, k8s.AuthMethodInCluster, cfg.Connection.AuthMethod)
				assert.Equal(t, k8s.ConnectionParameters{ClusterName: tc.expectedClusterName}, cfg.Connection.Parameters)
				assert.True(t, cfg.Connection.Secrets.BearerToken.IsZero())
				assert.True(t, cfg.Connection.Secrets.CACert.IsZero())
				assert.True(t, cfg.Connection.Secrets.Kubeconfig.IsZero())
			}
		})
	}
}

func TestLoadK8sDocumentErrors(t *testing.T) {
	t.Parallel()

	caCert := k8sCACert(t)
	literalToken := `"` + testTokenValue + `"`
	kubeconfig := func(user string) string {
		return `{"kubeconfig": ` + k8sJSON(t, k8sKubeconfig(user)) + `}`
	}
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"unknown method": {
			document: k8sDocument(k8sConnection("token", `{"api-server": "https://k8s.example.com"}`, `{"token": `+literalToken+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be one of 'service-account-token', 'kubeconfig', 'in-cluster'"},
				{Path: "/source/connection/secrets/token", Message: "unknown field"},
			},
		},
		"no method": {
			document: k8sDocument(`{"secrets": {"bearer-token": ` + literalToken + `}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "required"},
			},
		},
		"service-account-token without parameters": {
			document: k8sDocument(`{"authMethod": "service-account-token", "secrets": {"bearer-token": ` + literalToken + `}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters", Message: "required"},
			},
		},
		"service-account-token without api server and token": {
			document: k8sDocument(k8sConnection("service-account-token", `{}`, `{}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "required"},
				{Path: "/source/connection/secrets/bearer-token", Message: "required"},
			},
		},
		"service-account-token with the fields of kubeconfig": {
			document: k8sDocument(k8sConnection("service-account-token",
				`{"api-server": "https://k8s.example.com", "context": "my-context"}`,
				`{"bearer-token": `+literalToken+`, "kubeconfig": `+literalToken+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/context", Message: "not allowed"},
				{Path: "/source/connection/secrets/kubeconfig", Message: "not allowed"},
			},
		},
		"kubeconfig with the fields of service-account-token": {
			document: k8sDocument(k8sConnection("kubeconfig",
				`{"api-server": "https://k8s.example.com", "insecure-skip-verify": false}`,
				`{"bearer-token": `+literalToken+`, "ca-cert": `+k8sJSON(t, caCert)+`, "kubeconfig": `+k8sJSON(t, k8sKubeconfig(k8sTokenUser))+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "not allowed"},
				{Path: "/source/connection/parameters/insecure-skip-verify", Message: "not allowed"},
				{Path: "/source/connection/secrets/bearer-token", Message: "not allowed"},
				{Path: "/source/connection/secrets/ca-cert", Message: "not allowed"},
			},
		},
		"kubeconfig without secrets": {
			document: k8sDocument(`{"authMethod": "kubeconfig"}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets", Message: "required"},
			},
		},
		"in-cluster with the fields of the other methods": {
			document: k8sDocument(k8sConnection("in-cluster",
				`{"api-server": "https://k8s.example.com", "insecure-skip-verify": false, "context": "my-context"}`,
				`{"bearer-token": `+literalToken+`, "ca-cert": `+k8sJSON(t, caCert)+`, "kubeconfig": `+k8sJSON(t, k8sKubeconfig(k8sTokenUser))+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "not allowed"},
				{Path: "/source/connection/parameters/context", Message: "not allowed"},
				{Path: "/source/connection/parameters/insecure-skip-verify", Message: "not allowed"},
				{Path: "/source/connection/secrets/bearer-token", Message: "not allowed"},
				{Path: "/source/connection/secrets/ca-cert", Message: "not allowed"},
				{Path: "/source/connection/secrets/kubeconfig", Message: "not allowed"},
			},
		},
		"in-cluster with an empty cluster name": {
			document: k8sDocument(`{"authMethod": "in-cluster", "parameters": {"cluster-name": ""}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/cluster-name", Message: "must not be empty"},
			},
		},
		"kubeconfig without its kubeconfig": {
			document: k8sDocument(k8sConnection("kubeconfig", `{}`, `{}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/kubeconfig", Message: "required"},
			},
		},
		"schema violations of the parameters": {
			document: k8sDocument(k8sConnection("service-account-token",
				`{"api-server": "ftp://k8s.example.com", "cluster-name": "", "insecure-skip-verify": "yes"}`,
				`{"bearer-token": `+literalToken+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "must be an http or https URL"},
				{Path: "/source/connection/parameters/cluster-name", Message: "must not be empty"},
				{Path: "/source/connection/parameters/insecure-skip-verify", Message: "got string, want boolean"},
			},
		},
		"rules of the source for service-account-token": {
			document: k8sDocument(k8sConnection("service-account-token",
				`{"api-server": "https://someone@k8s.example.com", "insecure-skip-verify": true}`,
				`{"bearer-token": `+literalToken+`, "ca-cert": `+k8sJSON(t, base64.StdEncoding.EncodeToString([]byte(caCert)))+`}`)),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "must not include user information"},
				{Path: "/source/connection/parameters/insecure-skip-verify", Message: "not allowed with ca-cert"},
				{Path: "/source/connection/secrets/ca-cert", Message: "must hold a PEM certificate"},
			},
		},
		"empty certificate authority": {
			document: k8sDocument(k8sConnection("service-account-token", `{"api-server": "https://k8s.example.com"}`,
				`{"bearer-token": `+literalToken+`, "ca-cert": ""}`)),
			mode: settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/ca-cert", Message: "must hold a PEM certificate"},
			},
		},
		"certificate authority file not found": {
			document: k8sDocument(k8sConnection("service-account-token", `{"api-server": "https://k8s.example.com"}`,
				`{"bearer-token": `+literalToken+`, "ca-cert": `+fileSecret(filepath.Join(t.TempDir(), "ca.crt"))+`}`)),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/ca-cert", Message: "file not found"},
			},
		},
		"kubeconfig with an exec user": {
			document: k8sDocument(k8sConnection("kubeconfig", `{}`, kubeconfig(`
      exec:
        apiVersion: client.authentication.k8s.io/v1
        command: my-credential-helper
        interactiveMode: Never`))),
			mode: settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/kubeconfig", Message: "must not use exec or auth-provider credentials"},
			},
		},
		"kubeconfig with an auth-provider user": {
			document: k8sDocument(k8sConnection("kubeconfig", `{}`, kubeconfig(`
      auth-provider:
        name: my-provider`))),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/kubeconfig", Message: "must not use exec or auth-provider credentials"},
			},
		},
		"kubeconfig that is not YAML": {
			document: k8sDocument(k8sConnection("kubeconfig", `{}`, `{"kubeconfig": "clusters: [my-cluster"}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/kubeconfig", Message: "not a valid kubeconfig"},
			},
		},
		"unknown context": {
			document: k8sDocument(k8sConnection("kubeconfig", `{"context": "other-context"}`, kubeconfig(k8sTokenUser))),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/context", Message: "not found in the kubeconfig"},
			},
		},
		"kubeconfig without a current context": {
			document: k8sDocument(k8sConnection("kubeconfig", `{}`, `{"kubeconfig": `+
				k8sJSON(t, strings.Replace(k8sKubeconfig(k8sTokenUser), "current-context: my-context\n", "", 1))+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/context", Message: "required when the kubeconfig has no current context"},
			},
		},
		"empty token": {
			document: k8sDocument(k8sConnection("service-account-token", `{"api-server": "https://k8s.example.com"}`, `{"bearer-token": ""}`)),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/bearer-token", Message: "required"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
			assert.Equal(t, tc.expectedViolations, settings.FieldErrors(err))
			assert.NotContains(t, err.Error(), testTokenValue, "errors never contain a secret")
			assert.NotContains(t, err.Error(), "CERTIFICATE", "errors never quote a certificate")
			assert.NotContains(t, err.Error(), "my-credential-helper", "errors never quote the kubeconfig")
		})
	}
}
