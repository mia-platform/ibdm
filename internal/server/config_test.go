// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		Host:                  "0.0.0.0",
		Port:                  3000,
		MaxBodySize:           4 * 1024 * 1024,
		DisableStartupMessage: true,
	}, DefaultConfig())
	require.NoError(t, DefaultConfig().Validate())
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"defaults": {
			config: DefaultConfig(),
		},
		"port chosen by the system": {
			config: Config{Port: 0, MaxBodySize: 1},
		},
		"highest port": {
			config: Config{Port: 65535, MaxBodySize: 1},
		},
		"negative port": {
			config:         Config{Port: -1, MaxBodySize: 1},
			expectedErrors: []settings.FieldError{{Path: "/server/port", Message: "must be between 1 and 65535"}},
		},
		"port out of range": {
			config:         Config{Port: 65536, MaxBodySize: 1},
			expectedErrors: []settings.FieldError{{Path: "/server/port", Message: "must be between 1 and 65535"}},
		},
		"every field invalid": {
			config: Config{Port: 70000},
			expectedErrors: []settings.FieldError{
				{Path: "/server/port", Message: "must be between 1 and 65535"},
				{Path: "/server/maxBodySize", Message: "must be a positive number of bytes"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.config.Validate()
			if tc.expectedErrors == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, settings.ErrInvalidSetting)
			assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err))
		})
	}
}
