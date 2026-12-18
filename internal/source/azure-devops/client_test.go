// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/urlpath"
)

func TestDoRequestPathSegments(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		segments     []string
		expectedPath string
		expectedErr  error
	}{
		"segments are appended to the organization path": {
			segments:     []string{"_apis", "git", "repositories"},
			expectedPath: "/my-org/_apis/git/repositories",
		},
		"parent reference with slash stays in its segment": {
			segments:     []string{"_apis", "../admin"},
			expectedPath: "/my-org/_apis/..%2Fadmin",
		},
		"escaped parent reference is sent literally": {
			segments:     []string{"_apis", "%2e%2e", "admin"},
			expectedPath: "/my-org/_apis/%252e%252e/admin",
		},
		"parent segment is rejected before any request": {
			segments:    []string{"_apis", "..", "admin"},
			expectedErr: urlpath.ErrInvalidSegment,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var requests atomic.Int32
			var receivedPath atomic.Value
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				receivedPath.Store(r.URL.EscapedPath())
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(server.Close)

			c, err := newClient(server.URL+"/my-org", "my-token", 0)
			require.NoError(t, err)

			resp, err := c.doRequest(t.Context(), http.MethodGet, tc.segments, url.Values{})
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
				assert.Zero(t, requests.Load())
				return
			}
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, tc.expectedPath, receivedPath.Load())
			assert.Equal(t, server.URL+"/my-org", c.organizationURL.String(), "the organization URL must not be modified")
		})
	}
}
