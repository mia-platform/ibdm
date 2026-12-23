// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

func TestSyncRepositoryWorkflowRuns(t *testing.T) {
	fixedTime := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	originalTimeSource := timeSource
	t.Cleanup(func() { timeSource = originalTimeSource })
	timeSource = func() time.Time { return fixedTime }

	testCases := map[string]struct {
		repo         map[string]any
		handler      http.HandlerFunc
		expectedData []source.Data
		expectErr    string
	}{
		"valid path with runs": {
			repo: map[string]any{"name": "repo1", "owner": map[string]any{"login": "test-org"}},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{
					"total_count":   2,
					"workflow_runs": []map[string]any{{"id": float64(10), "name": "Build"}, {"id": float64(11), "name": "Test"}},
				})
			},
			expectedData: []source.Data{
				{
					Type:      workflowRunType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{workflowRunType: map[string]any{"id": float64(10), "name": "Build"}},
					Time:      fixedTime,
				},
				{
					Type:      workflowRunType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{workflowRunType: map[string]any{"id": float64(11), "name": "Test"}},
					Time:      fixedTime,
				},
			},
		},
		"empty runs returns no data": {
			repo: map[string]any{"name": "repo1", "owner": map[string]any{"login": "test-org"}},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"total_count": 0, "workflow_runs": []map[string]any{}})
			},
			expectedData: nil,
		},
		"API error on runs returns error": {
			repo: map[string]any{"name": "repo1", "owner": map[string]any{"login": "test-org"}},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			expectErr: "workflow runs of repository test-org/repo1: unexpected status 500",
		},
		"missing owner skips silently": {
			repo: map[string]any{"name": "repo1"},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				t.Fatal("no API call should be made when owner is missing")
			},
			expectedData: nil,
		},
		"missing name skips silently": {
			repo: map[string]any{"owner": map[string]any{"login": "test-org"}},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				t.Fatal("no API call should be made when name is missing")
			},
			expectedData: nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			t.Cleanup(server.Close)

			s := &Source{
				client: &client{
					baseURL:    server.URL,
					org:        "test-org",
					token:      "test-token",
					pageSize:   100,
					httpClient: server.Client(),
				},
			}

			results := make(chan source.Data, 100)
			err := s.syncRepositoryWorkflowRuns(t.Context(), logger.NewLogger(io.Discard), tc.repo, "2026-03-10", nil, results)
			close(results)

			if tc.expectErr != "" {
				require.ErrorContains(t, err, tc.expectErr)
				return
			}

			require.NoError(t, err)

			var got []source.Data
			for d := range results {
				got = append(got, d)
			}

			assert.Equal(t, tc.expectedData, got)
		})
	}
}

func TestSyncRepositoryWorkflowRunsContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Link", `<http://example.com?page=2>; rel="next"`)
		json.NewEncoder(w).Encode(map[string]any{
			"total_count":   1,
			"workflow_runs": []map[string]any{{"id": float64(1)}},
		})
	}))
	t.Cleanup(server.Close)

	s := &Source{
		client: &client{
			baseURL:    server.URL,
			org:        "test-org",
			token:      "test-token",
			pageSize:   100,
			httpClient: server.Client(),
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	repo := map[string]any{"name": "repo1", "owner": map[string]any{"login": "test-org"}}
	results := make(chan source.Data, 100)
	err := s.syncRepositoryWorkflowRuns(ctx, logger.NewLogger(io.Discard), repo, "2026-03-10", nil, results)

	require.NoError(t, err, "a cancelled listing is not a failure")
	assert.Empty(t, results)
}

func TestStartSyncProcessWithWorkflowRunType(t *testing.T) {
	fixedTime := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	originalTimeSource := timeSource
	t.Cleanup(func() { timeSource = originalTimeSource })
	timeSource = func() time.Time { return fixedTime }

	testCases := map[string]struct {
		typesToSync  map[string]source.MappingExtras
		handler      http.HandlerFunc
		expectedData []source.Data
		expectErr    error
	}{
		"workflow_run only": {
			typesToSync: map[string]source.MappingExtras{
				workflowRunType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/orgs/test-org/repos":
					json.NewEncoder(w).Encode([]map[string]any{
						{"name": "repo1", "owner": map[string]any{"login": "test-org"}},
					})
				case "/repos/test-org/repo1/actions/runs":
					json.NewEncoder(w).Encode(map[string]any{
						"total_count":   1,
						"workflow_runs": []map[string]any{{"id": float64(10), "name": "Build"}},
					})
				}
			},
			expectedData: []source.Data{
				{
					Type:      workflowRunType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{workflowRunType: map[string]any{"id": float64(10), "name": "Build"}},
					Time:      fixedTime,
				},
			},
		},
		"both repository and workflow_run types": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType:  {testMappingName: {"apiVersion": "2026-03-10"}},
				workflowRunType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/orgs/test-org/repos":
					json.NewEncoder(w).Encode([]map[string]any{
						{"id": float64(1), "name": "repo1", "owner": map[string]any{"login": "test-org"}},
					})
				case "/repos/test-org/repo1/actions/runs":
					json.NewEncoder(w).Encode(map[string]any{
						"total_count":   1,
						"workflow_runs": []map[string]any{{"id": float64(10), "name": "Build"}},
					})
				}
			},
			expectedData: []source.Data{
				{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{repositoryType: map[string]any{"id": float64(1), "name": "repo1", "owner": map[string]any{"login": "test-org"}}},
					Time:      fixedTime,
				},
				{
					Type:      workflowRunType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{workflowRunType: map[string]any{"id": float64(10), "name": "Build"}},
					Time:      fixedTime,
				},
			},
		},
		"unknown type alongside workflow_run": {
			typesToSync: map[string]source.MappingExtras{
				workflowRunType: {testMappingName: {"apiVersion": "2026-03-10"}},
				"unknowntype":   {},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/orgs/test-org/repos":
					json.NewEncoder(w).Encode([]map[string]any{
						{"name": "repo1", "owner": map[string]any{"login": "test-org"}},
					})
				case "/repos/test-org/repo1/actions/runs":
					json.NewEncoder(w).Encode(map[string]any{
						"total_count":   1,
						"workflow_runs": []map[string]any{{"id": float64(10)}},
					})
				}
			},
			expectedData: []source.Data{
				{
					Type:      workflowRunType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{workflowRunType: map[string]any{"id": float64(10)}},
					Time:      fixedTime,
				},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			t.Cleanup(server.Close)

			s := &Source{
				config: sourceSettings{
					URL:   server.URL,
					Org:   "test-org",
					Token: "test-token",
				},
				client: &client{
					baseURL:    server.URL,
					org:        "test-org",
					token:      "test-token",
					pageSize:   100,
					httpClient: server.Client(),
				},
			}

			results := make(chan source.Data, 100)
			err := s.StartSyncProcess(t.Context(), tc.typesToSync, results)
			close(results)

			if tc.expectErr != nil {
				require.ErrorIs(t, err, tc.expectErr)
				return
			}

			require.NoError(t, err)

			var got []source.Data
			for d := range results {
				got = append(got, d)
			}

			assert.Equal(t, tc.expectedData, got)
		})
	}
}
