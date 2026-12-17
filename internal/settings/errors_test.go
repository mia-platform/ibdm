// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFieldErrorError(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		violation FieldError
		expected  string
	}{
		"nested path": {
			violation: FieldError{Path: "/source/webhook/secret", Message: "required"},
			expected:  "/source/webhook/secret: required",
		},
		"document itself": {
			violation: FieldError{Message: "must be object"},
			expected:  "(document): must be object",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, tc.violation.Error())
		})
	}
}

func TestNewInvalidConfiguration(t *testing.T) {
	t.Parallel()

	violations := []FieldError{
		{Path: "/source/b", Message: "required"},
		{Path: "/destination", Message: "unknown field"},
		{Path: "/source/a", Message: "z"},
		{Path: "/source/a", Message: "a"},
	}
	err := NewInvalidConfiguration(violations)

	require.ErrorIs(t, err, ErrInvalidConfiguration)
	assert.Equal(t, "invalid configuration: /destination: unknown field; /source/a: a; /source/a: z; /source/b: required", err.Error())

	var invalid *InvalidConfigurationError
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, "/destination", invalid.Errors[0].Path)
	assert.Equal(t, "/source/b", violations[0].Path, "the input is not reordered")
}

func TestFieldErrors(t *testing.T) {
	t.Parallel()

	first := FieldError{Path: "/a", Message: "one"}
	second := FieldError{Path: "/b", Message: "two"}
	third := FieldError{Path: "/c", Message: "three"}

	testCases := map[string]struct {
		err      error
		expected []FieldError
	}{
		"nil": {},
		"no violation": {
			err: errors.New("plain"),
		},
		"single": {
			err:      first,
			expected: []FieldError{first},
		},
		"joined and wrapped": {
			err:      fmt.Errorf("%w: %w", ErrMissingSetting, errors.Join(first, fmt.Errorf("context: %w", second))),
			expected: []FieldError{first, second},
		},
		"invalid configuration error": {
			err:      fmt.Errorf("loading: %w", NewInvalidConfiguration([]FieldError{third, first})),
			expected: []FieldError{first, third},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, FieldErrors(tc.err))
		})
	}
}

func TestModeValid(t *testing.T) {
	t.Parallel()

	assert.True(t, ModeNone.Valid())
	assert.True(t, ModeSync.Valid())
	assert.True(t, ModeRun.Valid())
	assert.False(t, Mode("watch").Valid())
}
