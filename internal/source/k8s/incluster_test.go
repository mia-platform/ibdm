// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestResolveInCluster(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		clusterName         string
		expectedClusterName string
	}{
		"without a cluster name": {},
		"with a cluster name":    {clusterName: testClusterName, expectedClusterName: testClusterName},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := inClusterMethodConfig()
			cfg.Connection.Parameters.ClusterName = tc.clusterName
			for _, mode := range allModes {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}

			inCluster := inClusterAt(t, "https://10.0.0.1:443")
			expected, err := inCluster()
			require.NoError(t, err)

			resolved, err := cfg.resolve(inCluster)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedClusterName, resolved.clusterName)
			assert.Equal(t, "https://10.0.0.1:443", resolved.restConfig.Host)
			assert.Equal(t, expected.BearerTokenFile, resolved.restConfig.BearerTokenFile)
			assert.Equal(t, expected.CAFile, resolved.restConfig.CAFile)
			assert.Equal(t, requestTimeout, resolved.restConfig.Timeout, "the same request timeout as the other methods")
		})
	}
}

func TestNewSourceInCluster(t *testing.T) {
	t.Parallel()

	t.Run("in-cluster", func(t *testing.T) {
		t.Parallel()

		s, err := newSourceFromConfig(inClusterMethodConfig(), inClusterAt(t, "https://10.0.0.1:443"))
		require.NoError(t, err)
		assert.Equal(t, "https://10.0.0.1:443", s.apiServer)
		assert.Equal(t, "10.0.0.1", s.clusterName)
		assert.NotNil(t, s.clientset)
		assert.NotNil(t, s.dynamic)
	})

	t.Run("in-cluster with a cluster name", func(t *testing.T) {
		t.Parallel()

		cfg := inClusterMethodConfig()
		cfg.Connection.Parameters.ClusterName = testClusterName
		s, err := newSourceFromConfig(cfg, inClusterAt(t, "https://10.0.0.1:443"))
		require.NoError(t, err)
		assert.Equal(t, "https://10.0.0.1:443", s.apiServer)
		assert.Equal(t, testClusterName, s.clusterName)
	})

	t.Run("in-cluster not available", func(t *testing.T) {
		t.Parallel()

		causes := map[string]error{
			"not in a pod":  rest.ErrNotInCluster,
			"missing token": &fs.PathError{Op: "open", Path: "/my-pod/token", Err: fs.ErrNotExist},
		}
		for name, cause := range causes {
			s, err := newSourceFromConfig(inClusterMethodConfig(), func() (*rest.Config, error) { return nil, cause })
			require.ErrorIs(t, err, ErrK8sSource, name)
			require.ErrorIs(t, err, cause, "%s: the cause stays reachable", name)
			require.EqualError(t, err, "k8s source: in-cluster configuration not available", name)
			assert.NotContains(t, err.Error(), "/my-pod/", "%s: the message names no file", name)
			assert.Nil(t, s, name)
		}
	})

	t.Run("in-cluster with an invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := inClusterMethodConfig()
		cfg.Connection.Parameters.Context = testContext
		called := false
		s, err := newSourceFromConfig(cfg, func() (*rest.Config, error) {
			called = true
			return nil, rest.ErrNotInCluster
		})
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.False(t, called, "the in-cluster configuration is not read for an invalid configuration")
		assert.Nil(t, s)
	})
}

// TestValidateInCluster checks that the in-cluster method rejects the parameters and secrets of
// the other methods, even when empty, as it reads them all from the pod.
func TestValidateInCluster(t *testing.T) {
	t.Parallel()

	caCert := testCACert(t)
	testCases := map[string]struct {
		cfg            func(t *testing.T) Config
		expectedErrors []settings.FieldError
	}{
		"in-cluster with the fields of the other methods": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := inClusterMethodConfig()
				cfg.Connection.Parameters.APIServer = "https://k8s.example.com"
				cfg.Connection.Parameters.InsecureSkipVerify = true
				cfg.Connection.Parameters.Context = testContext
				cfg.Connection.Secrets.BearerToken = secretRef(t, testBearerToken)
				cfg.Connection.Secrets.CACert = secretRef(t, caCert)
				cfg.Connection.Secrets.Kubeconfig = secretRef(t, testKubeconfig)
				return cfg
			},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/parameters/api-server", Message: "not allowed"},
				{Path: "/source/connection/parameters/insecure-skip-verify", Message: "not allowed"},
				{Path: "/source/connection/parameters/context", Message: "not allowed"},
				{Path: "/source/connection/secrets/bearer-token", Message: "not allowed"},
				{Path: "/source/connection/secrets/ca-cert", Message: "not allowed"},
				{Path: "/source/connection/secrets/kubeconfig", Message: "not allowed"},
			},
		},
		"in-cluster with empty secrets": {
			cfg: func(t *testing.T) Config {
				t.Helper()
				cfg := inClusterMethodConfig()
				cfg.Connection.Secrets.BearerToken = secretRef(t, "")
				cfg.Connection.Secrets.CACert = secretRef(t, "")
				cfg.Connection.Secrets.Kubeconfig = secretRef(t, "")
				return cfg
			},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/secrets/bearer-token", Message: "not allowed"},
				{Path: "/source/connection/secrets/ca-cert", Message: "not allowed"},
				{Path: "/source/connection/secrets/kubeconfig", Message: "not allowed"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := tc.cfg(t)
			for _, mode := range allModes {
				err := cfg.Validate(mode)
				require.ErrorIs(t, err, settings.ErrInvalidSetting, "mode %q", mode)
				assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "errors name the fields in mode %q", mode)
				assert.NotContains(t, err.Error(), testBearerToken, "errors never contain a secret")
				assert.NotContains(t, err.Error(), "example.com", "errors never quote a URL or the kubeconfig")
			}
		})
	}
}
