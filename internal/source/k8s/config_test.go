// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

// allModes are the modes Validate is checked in: every rule applies to every mode.
var allModes = []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	caCert := testCACert(t)
	kubeconfigFile := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(kubeconfigFile, []byte(kubeconfigWithUser("first", tokenUser)), 0o600))
	kubeconfigFileJSON, err := json.Marshal(kubeconfigFile)
	require.NoError(t, err)

	testCases := map[string]struct {
		document            string
		expectedHost        string
		expectedToken       string
		expectedCAData      []byte
		expectedInsecure    bool
		expectedClusterName string
	}{
		"service-account-token defaults": {
			document: `{"connection": {"authMethod": "service-account-token", "parameters": {"api-server": "https://k8s.example.com:6443"},
				"secrets": {"bearer-token": "` + testBearerToken + `"}}}`,
			expectedHost:  "https://k8s.example.com:6443",
			expectedToken: testBearerToken,
		},
		"service-account-token with every parameter": {
			document: `{"connection": {"authMethod": "service-account-token",
				"parameters": {"api-server": "https://k8s.example.com/", "ca-cert": ` + jsonString(t, caCert) + `, "cluster-name": "` + testClusterName + `"},
				"secrets": {"bearer-token": "` + testBearerToken + `"}}}`,
			expectedHost:        "https://k8s.example.com/",
			expectedToken:       testBearerToken,
			expectedCAData:      []byte(caCert),
			expectedClusterName: testClusterName,
		},
		"service-account-token without verification": {
			document: `{"connection": {"authMethod": "service-account-token",
				"parameters": {"api-server": "http://k8s.example.com", "insecure-skip-verify": true},
				"secrets": {"bearer-token": "` + testBearerToken + `"}}}`,
			expectedHost:     "http://k8s.example.com",
			expectedToken:    testBearerToken,
			expectedInsecure: true,
		},
		"kubeconfig with its current context": {
			document: `{"connection": {"authMethod": "kubeconfig", "secrets": {"kubeconfig": ` +
				jsonString(t, kubeconfigWithUser("first", tokenUser)) + `}}}`,
			expectedHost:  "https://first.example.com",
			expectedToken: testBearerToken,
		},
		"kubeconfig from a file with a context and a cluster name": {
			document: `{"connection": {"authMethod": "kubeconfig",
				"parameters": {"context": "` + testContext + `", "cluster-name": "` + testClusterName + `"},
				"secrets": {"kubeconfig": {"type": "file", "path": ` + string(kubeconfigFileJSON) + `}}}}`,
			expectedHost:        "https://k8s.example.com:6443",
			expectedToken:       testBearerToken,
			expectedClusterName: testClusterName,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, tc.document)
			for _, mode := range allModes {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}

			resolved, err := cfg.resolve(inClusterUnavailable)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedClusterName, resolved.clusterName)
			restConfig := resolved.restConfig
			assert.Equal(t, tc.expectedHost, restConfig.Host)
			assert.Equal(t, tc.expectedToken, restConfig.BearerToken)
			assert.Equal(t, tc.expectedCAData, restConfig.CAData)
			assert.Equal(t, tc.expectedInsecure, restConfig.Insecure)
			assert.Equal(t, requestTimeout, restConfig.Timeout)
		})
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()

	caCert := testCACert(t)
	notCertificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("my-ca-bundle")}))
	kubeconfigWithoutServer := `apiVersion: v1
kind: Config
current-context: first
clusters:
  - name: first-cluster
    cluster: {}
users:
  - name: my-user
    user:
      token: my-token
contexts:
  - name: first
    context:
      cluster: first-cluster
      user: my-user
`

	testCases := map[string]struct {
		cfg            func(t *testing.T) Config
		expectedErrors []settings.FieldError
	}{
		"unknown method": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := tokenConfig(t, "https://k8s.example.com")
				cfg.Connection.AuthMethod = "token"
				return cfg
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be one of service-account-token, kubeconfig or in-cluster"}},
		},
		"service-account-token without api server and token": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := DefaultConfig()
				cfg.Connection.AuthMethod = AuthMethodServiceAccountToken
				return cfg
			},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "required"},
				{Path: "/source/connection/secrets/bearer-token", Message: "required"},
			},
		},
		"service-account-token with an empty token": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := tokenConfig(t, "https://k8s.example.com")
				cfg.Connection.Secrets.BearerToken = secretRef(t, "")
				return cfg
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/bearer-token", Message: "required"}},
		},
		"service-account-token with the fields of kubeconfig": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := tokenConfig(t, "https://k8s.example.com")
				cfg.Connection.Parameters.Context = testContext
				cfg.Connection.Secrets.Kubeconfig = secretRef(t, testKubeconfig)
				return cfg
			},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/context", Message: "not allowed"},
				{Path: "/source/connection/secrets/kubeconfig", Message: "not allowed"},
			},
		},
		"api server without scheme": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return tokenConfig(t, "k8s.example.com")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/api-server", Message: "must use the http or https scheme"}},
		},
		"api server not a URL": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return tokenConfig(t, "https://k8s.example.com:port")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/api-server", Message: "not a valid URL"}},
		},
		"api server without host": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return tokenConfig(t, "https:///api")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/api-server", Message: "must include a host"}},
		},
		"api server with user information": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return tokenConfig(t, "https://someone@k8s.example.com")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/api-server", Message: "must not include user information"}},
		},
		"api server with a query": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return tokenConfig(t, "https://k8s.example.com?cluster=my-cluster")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/api-server", Message: "must not include a query or a fragment"}},
		},
		"ca cert that is not PEM": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := tokenConfig(t, "https://k8s.example.com")
				cfg.Connection.Parameters.CACert = base64.StdEncoding.EncodeToString([]byte(caCert))
				return cfg
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/ca-cert", Message: "must hold a PEM certificate"}},
		},
		"ca cert with a PEM block that is not a certificate": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := tokenConfig(t, "https://k8s.example.com")
				cfg.Connection.Parameters.CACert = notCertificate
				return cfg
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/ca-cert", Message: "must hold a PEM certificate"}},
		},
		"ca cert with insecure skip verify": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := tokenConfig(t, "https://k8s.example.com")
				cfg.Connection.Parameters.CACert = caCert
				cfg.Connection.Parameters.InsecureSkipVerify = true
				return cfg
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/insecure-skip-verify", Message: "not allowed with ca-cert"}},
		},
		"kubeconfig missing": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := DefaultConfig()
				cfg.Connection.AuthMethod = AuthMethodKubeconfig
				return cfg
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/kubeconfig", Message: "required"}},
		},
		"kubeconfig with the fields of service-account-token": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := kubeconfigConfig(t, testKubeconfig, "")
				cfg.Connection.Parameters.APIServer = "https://k8s.example.com"
				cfg.Connection.Parameters.CACert = caCert
				cfg.Connection.Parameters.InsecureSkipVerify = true
				cfg.Connection.Secrets.BearerToken = secretRef(t, testBearerToken)
				return cfg
			},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "not allowed"},
				{Path: "/source/connection/parameters/ca-cert", Message: "not allowed"},
				{Path: "/source/connection/parameters/insecure-skip-verify", Message: "not allowed"},
				{Path: "/source/connection/secrets/bearer-token", Message: "not allowed"},
			},
		},
		"kubeconfig that is not YAML": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return kubeconfigConfig(t, "clusters: [first", "")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/kubeconfig", Message: "not a valid kubeconfig"}},
		},
		"kubeconfig with an exec user": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return kubeconfigConfig(t, kubeconfigWithUser("first", execUser), "")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/kubeconfig", Message: "must not use exec or auth-provider credentials"}},
		},
		"kubeconfig with an auth-provider user": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return kubeconfigConfig(t, kubeconfigWithUser("first", authProviderUser), testContext)
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/kubeconfig", Message: "must not use exec or auth-provider credentials"}},
		},
		"unknown context": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return kubeconfigConfig(t, testKubeconfig, testContext)
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/context", Message: "not found in the kubeconfig"}},
		},
		"no context and no current context": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return kubeconfigConfig(t, kubeconfigWithUser("", tokenUser), "")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/parameters/context", Message: "required when the kubeconfig has no current context"}},
		},
		"current context not defined": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return kubeconfigConfig(t, kubeconfigWithUser("other", tokenUser), "")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/kubeconfig", Message: "current context not found"}},
		},
		"context without a server": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				return kubeconfigConfig(t, kubeconfigWithoutServer, "")
			},
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/kubeconfig", Message: "not usable with the selected context"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := tc.cfg(t)
			for _, mode := range allModes {
				err := cfg.Validate(mode)
				require.Error(t, err, "mode %q", mode)
				assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "errors name the fields in mode %q", mode)
				for _, fieldErr := range settings.FieldErrors(err) {
					if fieldErr.Message == "required" || fieldErr.Message == "required when the kubeconfig has no current context" {
						require.ErrorIs(t, err, settings.ErrMissingSetting)
					} else {
						require.ErrorIs(t, err, settings.ErrInvalidSetting)
					}
				}
				assert.NotContains(t, err.Error(), testBearerToken, "errors never contain a secret")
				assert.NotContains(t, err.Error(), "CERTIFICATE", "errors never quote a certificate")
				assert.NotContains(t, err.Error(), "my-credential-helper", "errors never quote the kubeconfig")
				assert.NotContains(t, err.Error(), "example.com", "errors never quote a URL or the kubeconfig")
			}
		})
	}
}

// TestKubeconfigRefusesPlugins checks that a kubeconfig with a user that runs a command or an
// authentication plugin is refused, whatever context is used and before any client is built.
func TestKubeconfigRefusesPlugins(t *testing.T) {
	t.Parallel()

	for name, user := range map[string]string{"exec": execUser, "auth-provider": authProviderUser} {
		for _, contextName := range []string{"", "first", testContext} {
			cfg := kubeconfigConfig(t, kubeconfigWithUser("first", user), contextName)

			s, err := NewSource(cfg)
			require.ErrorIs(t, err, ErrK8sSource, name)
			require.ErrorIs(t, err, settings.ErrInvalidSetting, name)
			require.EqualError(t, err, "k8s source: invalid setting: /source/connection/secrets/kubeconfig: must not use exec or auth-provider credentials", name)
			assert.Nil(t, s, name)
		}
	}
}

// TestDocumentMatchesEnv checks that a document and the variables it replaces give the source the
// same API server and cluster name, which are part of the identifier of every item.
func TestDocumentMatchesEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	caCert := testCACert(t)
	kubeconfig := kubeconfigWithUser("first", tokenUser)

	testCases := map[string]struct {
		envVars  map[string]string
		document Config
	}{
		"service-account-token": {
			envVars: map[string]string{
				"K8S_API_SERVER":   "https://k8s.example.com:6443/",
				"K8S_BEARER_TOKEN": testBearerToken,
				"K8S_CA_CERT":      base64.StdEncoding.EncodeToString([]byte(caCert)),
			},
			document: func() Config {
				cfg := tokenConfig(t, "https://k8s.example.com:6443/")
				cfg.Connection.Parameters.CACert = caCert
				return cfg
			}(),
		},
		"service-account-token with a cluster name": {
			envVars: map[string]string{
				"K8S_API_SERVER":   "https://203.0.113.10",
				"K8S_BEARER_TOKEN": testBearerToken,
				"K8S_CLUSTER_NAME": testClusterName,
			},
			document: func() Config {
				cfg := tokenConfig(t, "https://203.0.113.10")
				cfg.Connection.Parameters.ClusterName = testClusterName
				return cfg
			}(),
		},
		"kubeconfig with its current context": {
			envVars:  map[string]string{"K8S_KUBECONFIG_PATH": writeKubeconfig(t, kubeconfig)},
			document: kubeconfigConfig(t, kubeconfig, ""),
		},
		"kubeconfig with a context": {
			envVars:  map[string]string{"K8S_KUBECONFIG_PATH": writeKubeconfig(t, kubeconfig), "K8S_KUBECONFIG_CONTEXT": testContext},
			document: kubeconfigConfig(t, kubeconfig, testContext),
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setK8sEnv(t, tc.envVars)

			fromEnv, err := settingsFromEnv()
			require.NoError(t, err)
			fromDocument, err := tc.document.resolve(inClusterUnavailable)
			require.NoError(t, err)

			assert.Equal(t, fromEnv.clusterName, fromDocument.clusterName)
			assert.Equal(t, fromEnv.restConfig.Host, fromDocument.restConfig.Host)
			assert.Equal(t, fromEnv.restConfig.BearerToken, fromDocument.restConfig.BearerToken)
			assert.Equal(t, string(fromEnv.restConfig.CAData), string(fromDocument.restConfig.CAData))
			assert.Equal(t, fromEnv.restConfig.Timeout, fromDocument.restConfig.Timeout)

			envSource, err := newSource(fromEnv)
			require.NoError(t, err)
			documentSource, err := NewSource(tc.document)
			require.NoError(t, err)
			assert.Equal(t, envSource.apiServer, documentSource.apiServer)
			assert.Equal(t, envSource.clusterName, documentSource.clusterName)
		})
	}
}

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("service-account-token", func(t *testing.T) {
		t.Parallel()

		s, err := NewSource(tokenConfig(t, "https://k8s.example.com:6443"))
		require.NoError(t, err)
		assert.Equal(t, "https://k8s.example.com:6443", s.apiServer)
		assert.Equal(t, "k8s.example.com", s.clusterName)
		assert.NotNil(t, s.clientset)
		assert.NotNil(t, s.dynamic)
	})

	t.Run("kubeconfig", func(t *testing.T) {
		t.Parallel()

		cfg := kubeconfigConfig(t, testKubeconfig, "second")
		cfg.Connection.Parameters.ClusterName = testClusterName
		s, err := NewSource(cfg)
		require.NoError(t, err)
		assert.Equal(t, "https://second.example.com:6443", s.apiServer)
		assert.Equal(t, testClusterName, s.clusterName)
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := DefaultConfig()
		cfg.Connection.AuthMethod = AuthMethodServiceAccountToken
		s, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrK8sSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		require.EqualError(t, err, "k8s source: missing setting: /source/connection/parameters/api-server: required\n"+
			"missing setting: /source/connection/secrets/bearer-token: required")
		assert.Nil(t, s)
	})
}
