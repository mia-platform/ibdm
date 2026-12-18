// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("valid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t)
		cfg.Connection.Parameters.BaseURL = "https://github.example.com/"
		cfg.HTTPTimeout = settings.Duration(10 * time.Second)
		cfg.PageSize = 50
		cfg.Webhook = WebhookConfig{Path: "/webhook/custom", Secret: testSecret(t, testWebhookSecret)}

		src, err := NewSource(cfg)
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, "https://github.example.com/api/v3", src.client.baseURL)
		assert.Equal(t, testOrganization, src.client.org)
		assert.Equal(t, testToken, src.client.token)
		assert.Equal(t, 50, src.client.pageSize)
		assert.Equal(t, 10*time.Second, src.client.httpClient.Timeout)
		assert.Equal(t, "/webhook/custom", src.config.WebhookPath)
		assert.Equal(t, testWebhookSecret, src.config.WebhookSecret)
	})

	t.Run("webhook secret not needed to build", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(testConfig(t))
		require.NoError(t, err)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrGitHubSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.Equal(t, []settings.FieldError{{Path: "/source/webhook/secret", Message: "required in run mode"}}, settings.FieldErrors(err))
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(DefaultConfig())
		require.ErrorIs(t, err, ErrGitHubSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.Equal(t, []settings.FieldError{
			{Path: "/source/connection/authMethod", Message: "must be pat"},
			{Path: "/source/connection/secrets/token", Message: "required"},
			{Path: "/source/organization", Message: "required"},
		}, settings.FieldErrors(err), "the error names the fields")
		assert.Nil(t, src)
	})
}

func TestStartSyncProcess(t *testing.T) {
	fixedTime := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	originalTimeSource := timeSource
	t.Cleanup(func() { timeSource = originalTimeSource })
	timeSource = func() time.Time { return fixedTime }

	testCases := map[string]struct {
		typesToSync  map[string]source.MappingExtras
		handler      http.HandlerFunc
		expectedData []source.Data
		expectErr    error
		errMessage   string
		errorLogs    []string
	}{
		"single repository type with data": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode([]map[string]any{
					{"id": float64(1), "name": "repo1"},
					{"id": float64(2), "name": "repo2"},
				})
			},
			expectedData: []source.Data{
				{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{repositoryType: map[string]any{"id": float64(1), "name": "repo1"}},
					Time:      fixedTime,
				},
				{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{repositoryType: map[string]any{"id": float64(2), "name": "repo2"}},
					Time:      fixedTime,
				},
			},
		},
		"unknown type is skipped": {
			typesToSync: map[string]source.MappingExtras{
				"unknowntype": {},
			},
			handler: func(_ http.ResponseWriter, _ *http.Request) {
				t.Fatal("no API request should be made for unknown types")
			},
			expectedData: nil,
		},
		"mixed known and unknown types": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
				"unknowntype":  {},
			},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode([]map[string]any{
					{"id": float64(1), "name": "repo1"},
				})
			},
			expectedData: []source.Data{
				{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{repositoryType: map[string]any{"id": float64(1), "name": "repo1"}},
					Time:      fixedTime,
				},
			},
		},
		"empty API response pushes no data": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode([]map[string]any{})
			},
			expectedData: nil,
		},
		"API error returns wrapped error": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`{"message":"error"}`))
			},
			expectedData: nil,
			expectErr:    ErrGitHubSource,
			errMessage:   "repositories listed with API version 2026-03-10: unexpected status 500",
			errorLogs:    []string{"error listing repositories, ending the listing"},
		},
		"repository with full_name fetches languages": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/orgs/test-org/repos":
					json.NewEncoder(w).Encode([]map[string]any{
						{"id": float64(1), "name": "repo1", "full_name": "test-org/repo1"},
					})
				case "/repos/test-org/repo1/languages":
					json.NewEncoder(w).Encode(map[string]float64{"Go": 100000})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			},
			expectedData: []source.Data{
				{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values: map[string]any{
						repositoryType:        map[string]any{"id": float64(1), "name": "repo1", "full_name": "test-org/repo1"},
						"repositoryLanguages": map[string]float64{"Go": 100},
					},
					Time: fixedTime,
				},
			},
		},
		"a failed languages call sends the repository without languages and fails the sync": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/orgs/test-org/repos":
					json.NewEncoder(w).Encode([]map[string]any{
						{"id": float64(1), "name": "repo1", "full_name": "test-org/repo1"},
					})
				default:
					w.WriteHeader(http.StatusInternalServerError)
				}
			},
			expectedData: []source.Data{
				{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values:    map[string]any{repositoryType: map[string]any{"id": float64(1), "name": "repo1", "full_name": "test-org/repo1"}},
					Time:      fixedTime,
				},
			},
			expectErr:  ErrGitHubSource,
			errorLogs:  []string{"error fetching repository languages, sending the repository without languages"},
			errMessage: "languages of repository test-org/repo1: unexpected status code 500",
		},
		"an empty languages answer is a repository without languages, not a failure": {
			typesToSync: map[string]source.MappingExtras{
				repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/orgs/test-org/repos":
					json.NewEncoder(w).Encode([]map[string]any{
						{"id": float64(1), "name": "repo1", "full_name": "test-org/repo1"},
					})
				case "/repos/test-org/repo1/languages":
					json.NewEncoder(w).Encode(map[string]float64{})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			},
			expectedData: []source.Data{
				{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values: map[string]any{
						repositoryType:        map[string]any{"id": float64(1), "name": "repo1", "full_name": "test-org/repo1"},
						"repositoryLanguages": map[string]float64{},
					},
					Time: fixedTime,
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

			ctx, logs := withCapturedLogs(t.Context())
			results := make(chan source.Data, 100)

			err := s.StartSyncProcess(ctx, tc.typesToSync, results)
			close(results)

			var got []source.Data
			for d := range results {
				got = append(got, d)
			}
			assert.Equal(t, tc.expectedData, got)

			if tc.expectErr != nil {
				require.ErrorIs(t, err, tc.expectErr)
				assert.ErrorContains(t, err, tc.errMessage)
				if tc.errorLogs != nil {
					assert.Equal(t, tc.errorLogs, errorMessages(t, logs))
				}
				return
			}

			require.NoError(t, err)
			assert.Empty(t, errorMessages(t, logs))
		})
	}
}

func TestStartSyncProcessConcurrencyGuard(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]map[string]any{})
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

	// Lock the mutex to simulate a running sync
	s.syncLock.Lock()

	results := make(chan source.Data, 100)
	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{
		repositoryType: {},
	}, results)

	// Should return nil immediately without error
	require.NoError(t, err)

	s.syncLock.Unlock()
}

func TestStartSyncProcessContextCancellation(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Link", `<http://example.com?page=2>; rel="next"`)
		json.NewEncoder(w).Encode([]map[string]any{{"id": float64(1)}})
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
	cancel() // Cancel immediately

	results := make(chan source.Data, 100)
	err := s.StartSyncProcess(ctx, map[string]source.MappingExtras{
		repositoryType: {testMappingName: {"apiVersion": "2026-03-10"}},
	}, results)

	// Context cancellation returns nil
	require.NoError(t, err)
}

func TestApiVersionFromExtra(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		extra    source.Extra
		expected string
	}{
		"explicit version": {
			extra:    source.Extra{"apiVersion": "2024-01-01"},
			expected: "2024-01-01",
		},
		"absent key uses default": {
			extra:    source.Extra{},
			expected: defaultAPIVersion,
		},
		"empty string uses default": {
			extra:    source.Extra{"apiVersion": ""},
			expected: defaultAPIVersion,
		},
		"nil extra uses default": {
			extra:    nil,
			expected: defaultAPIVersion,
		},
		"non-string value uses default": {
			extra:    source.Extra{"apiVersion": 123},
			expected: defaultAPIVersion,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, apiVersionFromExtra(tc.extra))
		})
	}
}

func TestExtractOwnerRepo(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		repo      map[string]any
		wantOwner string
		wantName  string
	}{
		"valid repo": {
			repo:      map[string]any{"name": "my-repo", "owner": map[string]any{"login": "org-name"}},
			wantOwner: "org-name",
			wantName:  "my-repo",
		},
		"missing owner field": {
			repo:      map[string]any{"name": "my-repo"},
			wantOwner: "",
			wantName:  "my-repo",
		},
		"owner is not an object": {
			repo:      map[string]any{"name": "my-repo", "owner": "string"},
			wantOwner: "",
			wantName:  "my-repo",
		},
		"missing name field": {
			repo:      map[string]any{"owner": map[string]any{"login": "org"}},
			wantOwner: "org",
			wantName:  "",
		},
		"missing login in owner": {
			repo:      map[string]any{"name": "repo", "owner": map[string]any{}},
			wantOwner: "",
			wantName:  "repo",
		},
		"empty map": {
			repo:      map[string]any{},
			wantOwner: "",
			wantName:  "",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			owner, repoName := extractOwnerRepo(tc.repo)
			assert.Equal(t, tc.wantOwner, owner)
			assert.Equal(t, tc.wantName, repoName)
		})
	}
}
