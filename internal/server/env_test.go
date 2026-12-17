// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigFromEnv(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := ConfigFromEnv()
		require.NoError(t, err)
		assert.Equal(t, DefaultConfig(), cfg)
	})

	t.Run("every variable", func(t *testing.T) {
		t.Setenv("HTTP_HOST", "127.0.0.1")
		t.Setenv("HTTP_PORT", "8080")
		t.Setenv("HTTP_MAX_BODY_SIZE", "26214400")
		t.Setenv("DISABLE_STARTUP_MESSAGE", "false")

		cfg, err := ConfigFromEnv()
		require.NoError(t, err)
		assert.Equal(t, Config{Host: "127.0.0.1", Port: 8080, MaxBodySize: 26214400}, cfg)
	})

	t.Run("port out of range", func(t *testing.T) {
		t.Setenv("HTTP_PORT", "655350")
		_, err := ConfigFromEnv()
		require.ErrorIs(t, err, ErrEnvVariablesNotValid)
		require.ErrorContains(t, err, "HTTP_PORT is out of valid range (1-65535)")
	})

	for _, value := range []string{"0", "-1", "large"} {
		t.Run("invalid body limit "+value, func(t *testing.T) {
			t.Setenv("HTTP_MAX_BODY_SIZE", value)
			_, err := ConfigFromEnv()
			require.ErrorIs(t, err, ErrEnvVariablesNotValid)
		})
	}
}

func TestValidateEnvironmentVariables(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		envVars   envConfig
		expectErr bool
	}{
		"negative port":     {envVars: envConfig{HTTPPort: -1, MaxBodySize: 1}, expectErr: true},
		"port out of range": {envVars: envConfig{HTTPPort: 655350, MaxBodySize: 1}, expectErr: true},
		"valid":             {envVars: envConfig{HTTPPort: 3000, MaxBodySize: 1}},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := validateEnvironmentVariables(&tc.envVars)
			if tc.expectErr {
				require.ErrorIs(t, err, ErrEnvVariablesNotValid)
				return
			}
			require.NoError(t, err)
		})
	}
}
