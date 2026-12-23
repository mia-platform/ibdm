// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClient(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		config    apiSettings
		expectErr bool
	}{
		"valid config": {
			config: apiSettings{
				URLSchema:     "https",
				URLHost:       "nexus.example.com",
				TokenName:     "mytoken",
				TokenPasscode: "secret",
				HTTPTimeout:   30 * time.Second,
			},
		},
		"invalid URL": {
			config: apiSettings{
				URLSchema:     "ht tp",
				URLHost:       "nexus.example.com",
				TokenName:     "mytoken",
				TokenPasscode: "secret",
				HTTPTimeout:   30 * time.Second,
			},
			expectErr: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, err := newClient(tc.config)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.config.TokenName, c.tokenName)
			assert.Equal(t, tc.config.TokenPasscode, c.tokenPasscode)
			assert.Equal(t, tc.config.URLSchema+"://"+tc.config.URLHost, c.baseURL.String())
		})
	}
}

func TestDoRequest(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		handler      http.HandlerFunc
		segments     []string
		queryParams  url.Values
		expectErr    bool
		expectStatus int
		validateAuth bool
	}{
		"successful request with basic auth": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				user, pass, ok := r.BasicAuth()
				assert.True(t, ok)
				assert.Equal(t, "test-token", user)
				assert.Equal(t, "test-passcode", pass)
				assert.Equal(t, "application/json", r.Header.Get("Accept"))
				w.WriteHeader(http.StatusOK)
			},
			segments:     []string{"v1", "repositories"},
			expectStatus: http.StatusOK,
		},
		"request with query parameters": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "maven-central", r.URL.Query().Get("repository"))
				assert.Equal(t, "abc123", r.URL.Query().Get("continuationToken"))
				w.WriteHeader(http.StatusOK)
			},
			segments: []string{"v1", "components"},
			queryParams: url.Values{
				"repository":        {"maven-central"},
				"continuationToken": {"abc123"},
			},
			expectStatus: http.StatusOK,
		},
		"request uses service/rest base path": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/service/rest/v1/repositories", r.URL.Path)
				w.WriteHeader(http.StatusOK)
			},
			segments:     []string{"v1", "repositories"},
			expectStatus: http.StatusOK,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := testClient(t, tc.handler)

			resp, err := c.doRequest(t.Context(), tc.segments, tc.queryParams)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tc.expectStatus, resp.StatusCode)
		})
	}
}

func TestDoRequestUnderContextPath(t *testing.T) {
	t.Parallel()

	var requestedPath atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath.Store(r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)

	c, err := newClient(apiSettings{URLSchema: u.Scheme, URLHost: u.Host + "/nexus", HTTPTimeout: 5 * time.Second})
	require.NoError(t, err)

	resp, err := c.doRequest(t.Context(), []string{"v1", "repositories"}, nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "/nexus/service/rest/v1/repositories", requestedPath.Load(), "the API path is below the context path")
}

func TestListRepositories(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		handler     http.HandlerFunc
		expectErr   bool
		expectCount int
		expectFirst string
	}{
		"successful response with two repositories": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/service/rest/v1/repositories", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				repos := []map[string]any{
					{"name": "maven-central", "format": "maven2", "type": "proxy", "url": "https://nexus.example.com/repository/maven-central", "attributes": map[string]any{}},
					{"name": "docker-hosted", "format": "docker", "type": "hosted", "url": "https://nexus.example.com/repository/docker-hosted", "attributes": map[string]any{}},
				}
				require.NoError(t, json.NewEncoder(w).Encode(repos))
			},
			expectCount: 2,
			expectFirst: "maven-central",
		},
		"empty repository list": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				require.NoError(t, json.NewEncoder(w).Encode([]map[string]any{}))
			},
			expectCount: 0,
		},
		"server error": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, err := w.Write([]byte("internal error"))
				require.NoError(t, err)
			},
			expectErr: true,
		},
		"unauthorized": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, err := w.Write([]byte("unauthorized"))
				require.NoError(t, err)
			},
			expectErr: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := testClient(t, tc.handler)

			repos, err := c.listRepositories(t.Context())
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Len(t, repos, tc.expectCount)
			if tc.expectFirst != "" && len(repos) > 0 {
				assert.Equal(t, tc.expectFirst, repos[0]["name"])
			}
		})
	}
}

func TestGetRepository(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		handler    http.HandlerFunc
		repoName   string
		expectErr  bool
		expectName string
	}{
		"successful response": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/service/rest/v1/repositories/maven-central", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				repo := map[string]any{
					"name": "maven-central", "format": "maven2", "type": "proxy",
					"url": "https://nexus.example.com/repository/maven-central", "attributes": map[string]any{},
				}
				require.NoError(t, json.NewEncoder(w).Encode(repo))
			},
			repoName:   "maven-central",
			expectName: "maven-central",
		},
		"repository not found": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, err := w.Write([]byte("not found"))
				require.NoError(t, err)
			},
			repoName:  "nonexistent",
			expectErr: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := testClient(t, tc.handler)

			repo, err := c.getRepository(t.Context(), tc.repoName)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectName, repo["name"])
		})
	}
}

func TestContextCancellation(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode([]map[string]any{}))
	})

	c := testClient(t, handler)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // cancel immediately

	_, err := c.listRepositories(ctx)
	require.Error(t, err)
}
