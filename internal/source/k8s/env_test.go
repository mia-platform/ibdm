// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// k8sEnvNames are the variables settingsFromEnv reads.
var k8sEnvNames = []string{
	"K8S_API_SERVER",
	"K8S_BEARER_TOKEN",
	"K8S_CA_CERT",
	"K8S_INSECURE_SKIP_VERIFY",
	"K8S_CLUSTER_NAME",
	"K8S_KUBECONFIG_PATH",
	"K8S_KUBECONFIG_CONTEXT",
}

// Messages of the errors loadEnvConfig returns.
const (
	noModeEnvMessage          = "missing environment variable: one of K8S_API_SERVER/K8S_BEARER_TOKEN or K8S_KUBECONFIG_PATH must be set"
	bothModesEnvMessage       = "invalid environment value: K8S_API_SERVER/K8S_BEARER_TOKEN and K8S_KUBECONFIG_PATH are mutually exclusive"
	partialTokenEnvMessage    = "missing environment variable: K8S_API_SERVER and K8S_BEARER_TOKEN must both be set for token mode"
	contextWithoutPathMessage = "missing environment variable: K8S_KUBECONFIG_PATH must be set when K8S_KUBECONFIG_CONTEXT is used"
	invalidAPIServerMessage   = "invalid environment value: K8S_API_SERVER must be an http(s) URL"
	caWithInsecureEnvMessage  = "invalid environment value: K8S_CA_CERT and K8S_INSECURE_SKIP_VERIFY are mutually exclusive"
	caNotBase64EnvMessage     = "invalid environment value: K8S_CA_CERT must be a base64 encoded PEM bundle"
	unparsableBoolEnvMessage  = `env: parse error on field "InsecureSkipVerify" of type "bool": strconv.ParseBool: parsing "not-a-bool": invalid syntax`
)

// setK8sEnv removes the variables settingsFromEnv reads, then sets vars, so that variables set
// outside the test do not change its result. The variables are removed rather than emptied, so
// that each case sets exactly the variables it lists; t.Setenv restores them when the test ends.
func setK8sEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range k8sEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

// writeKubeconfig writes content to a kubeconfig file in a temporary directory and returns its
// path.
func writeKubeconfig(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("token mode", func(t *testing.T) {
		setK8sEnv(t, map[string]string{"K8S_API_SERVER": "https://api.example.com:6443", "K8S_BEARER_TOKEN": testBearerToken})

		s, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, s)
		assert.Equal(t, "https://api.example.com:6443", s.apiServer)
		assert.Equal(t, "api.example.com", s.clusterName)
		assert.NotNil(t, s.clientset)
		assert.NotNil(t, s.dynamic)
	})

	t.Run("token mode with cluster name", func(t *testing.T) {
		setK8sEnv(t, map[string]string{
			"K8S_API_SERVER":   "https://api.example.com",
			"K8S_BEARER_TOKEN": testBearerToken,
			"K8S_CLUSTER_NAME": testClusterName,
		})

		s, err := NewSourceFromEnv()
		require.NoError(t, err)
		assert.Equal(t, testClusterName, s.clusterName)
	})

	t.Run("kubeconfig mode uses the kubeconfig host", func(t *testing.T) {
		setK8sEnv(t, map[string]string{
			"K8S_KUBECONFIG_PATH":    writeKubeconfig(t, testKubeconfig),
			"K8S_KUBECONFIG_CONTEXT": "second",
		})

		s, err := NewSourceFromEnv()
		require.NoError(t, err)
		assert.Equal(t, "https://second.example.com:6443", s.apiServer)
		assert.Equal(t, "second.example.com", s.clusterName)
	})

	t.Run("kubeconfig mode keeps exec users", func(t *testing.T) {
		setK8sEnv(t, map[string]string{"K8S_KUBECONFIG_PATH": writeKubeconfig(t, kubeconfigWithUser("first", execUser))})

		s, err := NewSourceFromEnv()
		require.NoError(t, err)
		assert.Equal(t, "https://first.example.com", s.apiServer)
	})

	t.Run("invalid configuration", func(t *testing.T) {
		setK8sEnv(t, nil)

		s, err := NewSourceFromEnv()
		require.ErrorIs(t, err, ErrK8sSource)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		require.EqualError(t, err, "k8s source: "+noModeEnvMessage)
		assert.Nil(t, s)
	})

	t.Run("unreadable kubeconfig", func(t *testing.T) {
		setK8sEnv(t, map[string]string{"K8S_KUBECONFIG_PATH": filepath.Join(t.TempDir(), "missing")})

		s, err := NewSourceFromEnv()
		require.ErrorIs(t, err, ErrK8sSource)
		require.ErrorIs(t, err, ErrInvalidEnvVariable)
		assert.Nil(t, s)
	})

	t.Run("ca cert not base64", func(t *testing.T) {
		setK8sEnv(t, map[string]string{
			"K8S_API_SERVER":   "https://api.example.com",
			"K8S_BEARER_TOKEN": testBearerToken,
			"K8S_CA_CERT":      "%%%not-base64",
		})

		s, err := NewSourceFromEnv()
		require.EqualError(t, err, "k8s source: "+caNotBase64EnvMessage)
		assert.Nil(t, s)
	})
}

func TestBuildEnvRestConfigTokenMode(t *testing.T) {
	t.Parallel()

	ca := []byte("my-ca-bundle")

	testCases := map[string]struct {
		cfg            envConfig
		expectCAData   []byte
		expectInsecure bool
	}{
		"with ca data": {
			cfg: envConfig{
				APIServer:   "https://api.example.com",
				BearerToken: testBearerToken,
				CACert:      base64.StdEncoding.EncodeToString(ca),
			},
			expectCAData: ca,
		},
		"with insecure skip verify": {
			cfg:            envConfig{APIServer: "https://api.example.com", BearerToken: testBearerToken, InsecureSkipVerify: true},
			expectInsecure: true,
		},
		"system trust store": {
			cfg: envConfig{APIServer: "https://api.example.com", BearerToken: testBearerToken},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			restConfig, err := buildEnvRestConfig(tc.cfg)
			require.NoError(t, err)
			assert.Equal(t, tc.cfg.APIServer, restConfig.Host)
			assert.Equal(t, testBearerToken, restConfig.BearerToken)
			assert.Equal(t, requestTimeout, restConfig.Timeout)
			assert.Equal(t, tc.expectInsecure, restConfig.Insecure)
			if tc.expectCAData == nil {
				assert.Empty(t, restConfig.CAData)
			} else {
				assert.Equal(t, tc.expectCAData, restConfig.CAData)
			}
		})
	}
}

func TestBuildEnvRestConfigInvalidCA(t *testing.T) {
	t.Parallel()

	_, err := buildEnvRestConfig(envConfig{APIServer: "https://api.example.com", BearerToken: testBearerToken, CACert: "%%%"})
	require.ErrorIs(t, err, ErrInvalidEnvVariable)
	require.EqualError(t, err, caNotBase64EnvMessage)
}

func TestBuildEnvRestConfigKubeconfigMode(t *testing.T) {
	t.Parallel()

	path := writeKubeconfig(t, testKubeconfig)

	testCases := map[string]struct {
		cfg        envConfig
		expectHost string
		expectErr  error
	}{
		"current context": {
			cfg:        envConfig{KubeconfigPath: path},
			expectHost: "https://first.example.com",
		},
		"context override": {
			cfg:        envConfig{KubeconfigPath: path, KubeconfigContext: "second"},
			expectHost: "https://second.example.com:6443",
		},
		"unknown context": {
			cfg:       envConfig{KubeconfigPath: path, KubeconfigContext: "missing"},
			expectErr: ErrInvalidEnvVariable,
		},
		"missing file": {
			cfg:       envConfig{KubeconfigPath: filepath.Join(t.TempDir(), "missing")},
			expectErr: ErrInvalidEnvVariable,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			restConfig, err := buildEnvRestConfig(tc.cfg)
			if tc.expectErr != nil {
				require.ErrorIs(t, err, tc.expectErr)
				assert.ErrorContains(t, err, "invalid environment value: loading kubeconfig: ")
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.expectHost, restConfig.Host)
			assert.Equal(t, requestTimeout, restConfig.Timeout)
		})
	}
}

func TestLoadEnvConfig(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	validCA := base64.StdEncoding.EncodeToString([]byte("my-ca-bundle"))

	testCases := map[string]struct {
		envVars       map[string]string
		expectErr     error
		expectMessage string
		expectCfg     envConfig
	}{
		"valid token mode": {
			envVars: map[string]string{
				"K8S_API_SERVER":   "https://api.example.com",
				"K8S_BEARER_TOKEN": testBearerToken,
			},
			expectCfg: envConfig{APIServer: "https://api.example.com", BearerToken: testBearerToken},
		},
		"valid token mode with all options": {
			envVars: map[string]string{
				"K8S_API_SERVER":   "https://api.example.com:6443",
				"K8S_BEARER_TOKEN": testBearerToken,
				"K8S_CA_CERT":      validCA,
				"K8S_CLUSTER_NAME": testClusterName,
			},
			expectCfg: envConfig{
				APIServer:   "https://api.example.com:6443",
				BearerToken: testBearerToken,
				CACert:      validCA,
				ClusterName: testClusterName,
			},
		},
		"valid token mode with insecure skip verify": {
			envVars: map[string]string{
				"K8S_API_SERVER":           "https://api.example.com",
				"K8S_BEARER_TOKEN":         testBearerToken,
				"K8S_INSECURE_SKIP_VERIFY": "true",
			},
			expectCfg: envConfig{APIServer: "https://api.example.com", BearerToken: testBearerToken, InsecureSkipVerify: true},
		},
		"empty variables are not set": {
			envVars: map[string]string{
				"K8S_API_SERVER":           "https://api.example.com",
				"K8S_BEARER_TOKEN":         testBearerToken,
				"K8S_CA_CERT":              "",
				"K8S_INSECURE_SKIP_VERIFY": "",
				"K8S_CLUSTER_NAME":         "",
				"K8S_KUBECONFIG_PATH":      "",
				"K8S_KUBECONFIG_CONTEXT":   "",
			},
			expectCfg: envConfig{APIServer: "https://api.example.com", BearerToken: testBearerToken},
		},
		"valid kubeconfig mode": {
			envVars:   map[string]string{"K8S_KUBECONFIG_PATH": "/tmp/kubeconfig"},
			expectCfg: envConfig{KubeconfigPath: "/tmp/kubeconfig"},
		},
		"valid kubeconfig mode with context and name": {
			envVars: map[string]string{
				"K8S_KUBECONFIG_PATH":    "/tmp/kubeconfig",
				"K8S_KUBECONFIG_CONTEXT": testContext,
				"K8S_CLUSTER_NAME":       testClusterName,
			},
			expectCfg: envConfig{KubeconfigPath: "/tmp/kubeconfig", KubeconfigContext: testContext, ClusterName: testClusterName},
		},
		"nothing set": {
			envVars:       map[string]string{"K8S_CLUSTER_NAME": testClusterName},
			expectErr:     ErrMissingEnvVariable,
			expectMessage: noModeEnvMessage,
		},
		"both modes set": {
			envVars: map[string]string{
				"K8S_API_SERVER":      "https://api.example.com",
				"K8S_BEARER_TOKEN":    testBearerToken,
				"K8S_KUBECONFIG_PATH": "/tmp/kubeconfig",
			},
			expectErr:     ErrInvalidEnvVariable,
			expectMessage: bothModesEnvMessage,
		},
		"token mode missing token": {
			envVars:       map[string]string{"K8S_API_SERVER": "https://api.example.com"},
			expectErr:     ErrMissingEnvVariable,
			expectMessage: partialTokenEnvMessage,
		},
		"token mode missing api server": {
			envVars:       map[string]string{"K8S_BEARER_TOKEN": testBearerToken},
			expectErr:     ErrMissingEnvVariable,
			expectMessage: partialTokenEnvMessage,
		},
		"kubeconfig context without path": {
			envVars:       map[string]string{"K8S_KUBECONFIG_CONTEXT": testContext},
			expectErr:     ErrMissingEnvVariable,
			expectMessage: contextWithoutPathMessage,
		},
		"invalid api server url": {
			envVars: map[string]string{
				"K8S_API_SERVER":   "api.example.com",
				"K8S_BEARER_TOKEN": testBearerToken,
			},
			expectErr:     ErrInvalidEnvVariable,
			expectMessage: invalidAPIServerMessage,
		},
		"ca cert and insecure are exclusive": {
			envVars: map[string]string{
				"K8S_API_SERVER":           "https://api.example.com",
				"K8S_BEARER_TOKEN":         testBearerToken,
				"K8S_CA_CERT":              validCA,
				"K8S_INSECURE_SKIP_VERIFY": "true",
			},
			expectErr:     ErrInvalidEnvVariable,
			expectMessage: caWithInsecureEnvMessage,
		},
		"ca cert not base64": {
			envVars: map[string]string{
				"K8S_API_SERVER":   "https://api.example.com",
				"K8S_BEARER_TOKEN": testBearerToken,
				"K8S_CA_CERT":      "%%%not-base64",
			},
			expectErr:     ErrInvalidEnvVariable,
			expectMessage: caNotBase64EnvMessage,
		},
		"unparsable boolean": {
			envVars: map[string]string{
				"K8S_API_SERVER":           "https://api.example.com",
				"K8S_BEARER_TOKEN":         testBearerToken,
				"K8S_INSECURE_SKIP_VERIFY": "not-a-bool",
			},
			expectMessage: unparsableBoolEnvMessage,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setK8sEnv(t, tc.envVars)

			cfg, err := loadEnvConfig()
			if tc.expectMessage != "" {
				if tc.expectErr != nil {
					require.ErrorIs(t, err, tc.expectErr)
				}
				require.EqualError(t, err, tc.expectMessage)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.expectCfg, cfg)
		})
	}
}
