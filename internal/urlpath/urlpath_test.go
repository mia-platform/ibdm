// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package urlpath

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJoin(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		base        string
		segments    []string
		expected    string
		expectedErr error
	}{
		"no segments returns the base": {
			base:     "https://example.com/api",
			expected: "https://example.com/api",
		},
		"segments are appended in order": {
			base:     "https://example.com/api",
			segments: []string{"v1", "components", "my-component"},
			expected: "https://example.com/api/v1/components/my-component",
		},
		"base with trailing slash": {
			base:     "https://example.com/api/",
			segments: []string{"v1"},
			expected: "https://example.com/api/v1",
		},
		"base query is kept": {
			base:     "https://example.com/api?key=value",
			segments: []string{"v1"},
			expected: "https://example.com/api/v1?key=value",
		},
		"slash inside a segment stays in the segment": {
			base:     "https://example.com/api",
			segments: []string{"v1", "my/component"},
			expected: "https://example.com/api/v1/my%2Fcomponent",
		},
		"parent reference with slash cannot climb": {
			base:     "https://example.com/api",
			segments: []string{"v1", "../admin"},
			expected: "https://example.com/api/v1/..%2Fadmin",
		},
		"escaped parent reference is sent literally": {
			base:     "https://example.com/api",
			segments: []string{"v1", "%2e%2e"},
			expected: "https://example.com/api/v1/%252e%252e",
		},
		"query and fragment characters are escaped": {
			base:     "https://example.com/api",
			segments: []string{"a?b#c"},
			expected: "https://example.com/api/a%3Fb%23c",
		},
		"parent segment is rejected": {
			base:        "https://example.com/api",
			segments:    []string{"v1", ".."},
			expectedErr: ErrInvalidSegment,
		},
		"current segment is rejected": {
			base:        "https://example.com/api",
			segments:    []string{"."},
			expectedErr: ErrInvalidSegment,
		},
		"empty segment is rejected": {
			base:        "https://example.com/api",
			segments:    []string{"v1", ""},
			expectedErr: ErrInvalidSegment,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, err := url.Parse(tc.base)
			require.NoError(t, err)

			joined, err := Join(base, tc.segments...)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
				assert.Nil(t, joined)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, joined.String())
			assert.Equal(t, tc.base, base.String(), "the base must not be modified")
		})
	}
}

func TestJoinDoesNotAliasTheBase(t *testing.T) {
	t.Parallel()

	base, err := url.Parse("https://example.com/api")
	require.NoError(t, err)

	joined, err := Join(base)
	require.NoError(t, err)
	joined.RawQuery = "key=value"

	assert.Equal(t, "https://example.com/api", base.String())
}

func TestSplit(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		path        string
		expected    []string
		expectedErr error
	}{
		"single segment": {
			path:     "openid-configuration",
			expected: []string{"openid-configuration"},
		},
		"several segments": {
			path:     ".well-known/openid-configuration",
			expected: []string{".well-known", "openid-configuration"},
		},
		"leading, trailing and repeated slashes are ignored": {
			path:     "/custom//discovery/",
			expected: []string{"custom", "discovery"},
		},
		"empty path": {
			path: "",
		},
		"parent segment is rejected": {
			path:        "custom/../discovery",
			expectedErr: ErrInvalidSegment,
		},
		"current segment is rejected": {
			path:        "./discovery",
			expectedErr: ErrInvalidSegment,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			segments, err := Split(tc.path)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, segments)
		})
	}
}
