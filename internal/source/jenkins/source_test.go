// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jenkins

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("valid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t, "https://CI.example.com:443/")
		cfg.HTTPTimeout = settings.Duration(10 * time.Second)

		src, err := NewSource(cfg)
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, "https://CI.example.com:443", src.client.baseURL)
		assert.Equal(t, controllerRef{key: "ci.example.com", url: "https://CI.example.com:443"}, src.controller)
		assert.Equal(t, testUsername, src.client.username)
		assert.Equal(t, testAPIToken, src.client.apiToken)
		assert.Equal(t, 10*time.Second, src.client.httpClient.Timeout)
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(DefaultConfig())
		require.ErrorIs(t, err, ErrJenkinsSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		fieldErrors := settings.FieldErrors(err)
		require.Len(t, fieldErrors, 4, "every missing field is reported")
		assert.Equal(t, "/source/connection/parameters/url", fieldErrors[1].Path, "the error names the fields")
		assert.Nil(t, src)
	})
}

func TestHandleErr(t *testing.T) {
	t.Parallel()

	errBoom := errors.New("boom")

	testCases := map[string]struct {
		err      error
		expected error
	}{
		"nil":                       {err: nil},
		"canceled":                  {err: fmt.Errorf("walking: %w", context.Canceled)},
		"joined cancellations":      {err: errors.Join(context.Canceled, fmt.Errorf("sending: %w", context.Canceled))},
		"deadline exceeded":         {err: context.DeadlineExceeded, expected: context.DeadlineExceeded},
		"joined failure and cancel": {err: errors.Join(errBoom, context.Canceled), expected: errBoom},
		"wrapped joined failure":    {err: fmt.Errorf("instance: %w", errors.Join(errBoom, context.Canceled)), expected: errBoom},
		"other":                     {err: errBoom, expected: errBoom},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := handleErr(tc.err)
			if tc.expected == nil {
				assert.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrJenkinsSource)
			assert.ErrorIs(t, err, tc.expected)
		})
	}
}
