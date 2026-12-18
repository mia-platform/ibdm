// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestExtractWorkspaceSlug(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input    map[string]any
		expected string
	}{
		"nested workspace object": {
			input:    map[string]any{"workspace": map[string]any{"slug": "my-ws"}},
			expected: "my-ws",
		},
		"top-level slug fallback": {
			input:    map[string]any{"slug": "my-ws"},
			expected: "my-ws",
		},
		"empty map": {
			input:    map[string]any{},
			expected: "",
		},
		"workspace without slug": {
			input:    map[string]any{"workspace": map[string]any{"name": "no-slug"}},
			expected: "",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, extractWorkspaceSlug(tc.input))
		})
	}
}

func TestExtractRepoSlug(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input    map[string]any
		expected string
	}{
		"has slug": {
			input:    map[string]any{"slug": "my-repo", "name": "My Repo"},
			expected: "my-repo",
		},
		"fallback to name": {
			input:    map[string]any{"name": "my-repo"},
			expected: "my-repo",
		},
		"empty map": {
			input:    map[string]any{},
			expected: "",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, extractRepoSlug(tc.input))
		})
	}
}

func TestPipelineTimeOrNow(t *testing.T) {
	setupFixedTime(t)

	testCases := map[string]struct {
		input    map[string]any
		expected time.Time
	}{
		"valid completed_on": {
			input:    map[string]any{"completed_on": "2025-01-10T10:05:30Z"},
			expected: time.Date(2025, 1, 10, 10, 5, 30, 0, time.UTC),
		},
		"fallback to created_on": {
			input:    map[string]any{"created_on": "2025-01-10T10:00:00Z"},
			expected: time.Date(2025, 1, 10, 10, 0, 0, 0, time.UTC),
		},
		"fallback to timeSource": {
			input:    map[string]any{},
			expected: testFixedTime,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.expected, pipelineTimeOrNow(tc.input))
		})
	}
}

func TestSplitFullName(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input        string
		expectedWS   string
		expectedRepo string
	}{
		"valid full name": {
			input: "workspace/repo", expectedWS: "workspace", expectedRepo: "repo",
		},
		"no slash": {
			input: "repo-only", expectedWS: "", expectedRepo: "",
		},
		"empty string": {
			input: "", expectedWS: "", expectedRepo: "",
		},
		"multiple slashes": {
			input: "workspace/repo/extra", expectedWS: "workspace", expectedRepo: "repo/extra",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ws, repo := splitFullName(tc.input)
			assert.Equal(t, tc.expectedWS, ws)
			assert.Equal(t, tc.expectedRepo, repo)
		})
	}
}

func TestSyncWorkspaceAssetsEmptySlugSkipped(t *testing.T) {
	setupFixedTime(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/user/workspaces":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					// workspace with empty slug — should be skipped
					{"workspace": map[string]any{"name": "no-slug"}},
					// valid workspace
					{"workspace": map[string]any{"slug": "valid-ws"}},
				},
			})
		case "/2.0/repositories/valid-ws":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"full_name": "valid-ws/repo1", "slug": "repo1"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	s := &Source{
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  server.Client(),
		},
	}

	results := make(chan source.Data, 10)
	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{repositoryType: {}}, results)
	require.NoError(t, err)
	close(results)

	var items []source.Data
	for d := range results {
		items = append(items, d)
	}
	require.Len(t, items, 1)
	assert.Equal(t, "valid-ws/repo1", items[0].Values["repository"].(map[string]any)["full_name"])
}

func TestSyncRepositoryPipelinesEmptyRepoSlug(t *testing.T) {
	s := &Source{
		client: &client{},
	}

	results := make(chan source.Data, 10)
	// Repo map with no slug or name fields → extractRepoSlug returns "" → returns nil
	err := s.syncRepositoryPipelines(t.Context(), "ws", map[string]any{}, results)
	require.NoError(t, err)
	assert.Empty(t, results)
}
