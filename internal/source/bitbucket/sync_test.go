// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartSyncProcessRepositoriesOnly(t *testing.T) {
	setupFixedTime(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/repositories/my-workspace":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"full_name": "my-workspace/repo1", "slug": "repo1"},
					{"full_name": "my-workspace/repo2", "slug": "repo2"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	s := &Source{
		workspace: "my-workspace",
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  server.Client(),
		},
	}

	results := make(chan source.Data, 10)
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.NoError(t, err)
	close(results)

	var items []source.Data
	for d := range results {
		items = append(items, d)
	}

	require.Len(t, items, 2)
	assert.Equal(t, repositoryType, items[0].Type)
	assert.Equal(t, source.DataOperationUpsert, items[0].Operation)
	assert.Equal(t, "my-workspace/repo1", items[0].Values["repository"].(map[string]any)["full_name"])
	assert.Equal(t, testFixedTime, items[0].Time)
	assert.Equal(t, "my-workspace/repo2", items[1].Values["repository"].(map[string]any)["full_name"])
}

func TestStartSyncProcessPipelinesOnly(t *testing.T) {
	setupFixedTime(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/repositories/ws":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"full_name": "ws/repo1", "slug": "repo1"},
				},
			})
		case "/2.0/repositories/ws/repo1/pipelines":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"uuid": "{pipe-1}", "build_number": float64(1)},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	s := &Source{
		workspace: "ws",
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  server.Client(),
		},
	}

	results := make(chan source.Data, 10)
	typesToSync := map[string]source.MappingExtras{
		pipelineType: {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.NoError(t, err)
	close(results)

	var items []source.Data
	for d := range results {
		items = append(items, d)
	}

	require.Len(t, items, 1)
	assert.Equal(t, pipelineType, items[0].Type)
	assert.Equal(t, source.DataOperationUpsert, items[0].Operation)
	assert.Equal(t, "{pipe-1}", items[0].Values["pipeline"].(map[string]any)["uuid"])
	assert.Equal(t, "ws/repo1", items[0].Values["repository"].(map[string]any)["full_name"])
	assert.Equal(t, testFixedTime, items[0].Time)
}

func TestStartSyncProcessBothTypes(t *testing.T) {
	setupFixedTime(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/repositories/ws":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"full_name": "ws/repo1", "slug": "repo1"},
				},
			})
		case "/2.0/repositories/ws/repo1/pipelines":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"uuid": "{pipe-1}", "build_number": float64(1)},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	s := &Source{
		workspace: "ws",
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  server.Client(),
		},
	}

	results := make(chan source.Data, 10)
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {},
		pipelineType:   {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.NoError(t, err)
	close(results)

	var items []source.Data
	for d := range results {
		items = append(items, d)
	}

	require.Len(t, items, 2)
	assert.Equal(t, repositoryType, items[0].Type)
	assert.Equal(t, pipelineType, items[1].Type)
}

func TestStartSyncProcessWorkspaceAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"server error"}`))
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
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrBitbucketSource)
}

func TestStartSyncProcessRepositoryAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/user/workspaces":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"workspace": map[string]any{"slug": "ws"}},
				},
			})
		case "/2.0/repositories/ws":
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":"server error"}`))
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
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrBitbucketSource)
}

func TestStartSyncProcessPipelineAPIErrorContinuesAndFails(t *testing.T) {
	setupFixedTime(t)

	var pipelineCallCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/repositories/ws":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"full_name": "ws/repo1", "slug": "repo1"},
					{"full_name": "ws/repo2", "slug": "repo2"},
				},
			})
		case "/2.0/repositories/ws/repo1/pipelines":
			pipelineCallCount.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":"pipeline error"}`))
		case "/2.0/repositories/ws/repo2/pipelines":
			pipelineCallCount.Add(1)
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"uuid": "{pipe-2}", "build_number": float64(1)},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	s := &Source{
		workspace: "ws",
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  server.Client(),
		},
	}

	results := make(chan source.Data, 10)
	typesToSync := map[string]source.MappingExtras{
		pipelineType: {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.ErrorIs(t, err, ErrBitbucketSource)
	require.ErrorIs(t, err, ErrRetrievingAssets)
	assert.ErrorContains(t, err, "pipelines of repository ws/repo1: unexpected status 500")
	close(results)

	var items []source.Data
	for d := range results {
		items = append(items, d)
	}

	// repo1 pipeline fails, repo2 pipeline succeeds
	require.Len(t, items, 1)
	assert.Equal(t, pipelineType, items[0].Type)
	assert.Equal(t, int32(2), pipelineCallCount.Load())
}

func TestStartSyncProcessContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"values": []map[string]any{{"slug": "ws"}},
			"next":   "http://never-called/next",
		})
	}))
	t.Cleanup(server.Close)

	s := &Source{
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  server.Client(),
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	results := make(chan source.Data, 10)
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {},
	}

	err := s.StartSyncProcess(ctx, typesToSync, results)
	require.NoError(t, err)
}

func TestStartSyncProcessSyncLockAlreadyHeld(t *testing.T) {
	s := &Source{
		client: &client{},
	}

	s.syncLock.Lock()
	defer s.syncLock.Unlock()

	results := make(chan source.Data, 10)
	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{repositoryType: {}}, results)
	require.NoError(t, err)
}

func TestStartSyncProcessUnknownTypeSkipped(t *testing.T) {
	s := &Source{
		workspace: "ws",
		client:    &client{},
	}

	results := make(chan source.Data, 10)
	typesToSync := map[string]source.MappingExtras{
		"unknown_type": {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.NoError(t, err)
	close(results)

	var items []source.Data
	for d := range results {
		items = append(items, d)
	}
	assert.Empty(t, items)
}

func TestStartSyncProcessWithWorkspaceDiscovery(t *testing.T) {
	setupFixedTime(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/user/workspaces":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"workspace": map[string]any{"slug": "ws1"}},
					{"workspace": map[string]any{"slug": "ws2"}},
				},
			})
		case "/2.0/repositories/ws1":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"full_name": "ws1/repo1", "slug": "repo1"},
				},
			})
		case "/2.0/repositories/ws2":
			json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"full_name": "ws2/repo2", "slug": "repo2"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	s := &Source{
		// workspace is empty — should discover
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  server.Client(),
		},
	}

	results := make(chan source.Data, 10)
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {},
	}

	err := s.StartSyncProcess(t.Context(), typesToSync, results)
	require.NoError(t, err)
	close(results)

	var items []source.Data
	for d := range results {
		items = append(items, d)
	}

	require.Len(t, items, 2)
	assert.Equal(t, "ws1/repo1", items[0].Values["repository"].(map[string]any)["full_name"])
	assert.Equal(t, "ws2/repo2", items[1].Values["repository"].(map[string]any)["full_name"])
}

func TestStartSyncProcessContextCanceledDuringRequest(t *testing.T) {
	// Use a pre-cancelled context so doRequest returns context.Canceled: a call cut by the
	// cancellation is not a failure and StartSyncProcess returns nil.
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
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
	err := s.StartSyncProcess(cancelledCtx, map[string]source.MappingExtras{repositoryType: {}}, results)
	require.NoError(t, err)
}
