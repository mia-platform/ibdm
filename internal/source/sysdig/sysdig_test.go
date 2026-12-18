// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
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
		cfg.Connection.Parameters.VulnerabilityURL = testVulnerabilityURL
		cfg.Connection.Secrets.VulnerabilityToken = testSecret(t, testVulnerabilityToken)
		cfg.HTTPTimeout = settings.Duration(15 * time.Second)
		cfg.PageSize = 500
		cfg.Webhook.Path = "/hooks/sysdig"

		src, err := NewSource(cfg)
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, knownTypes, src.queries, "the sync reads every supported data type")
		assert.Equal(t, apiSettings{URL: testURL, APIToken: testAPIToken, HTTPTimeout: 15 * time.Second, PageSize: 500}, src.api)
		assert.Equal(t, 15*time.Second, src.client.Timeout)
		assert.Equal(t, testVulnerabilityURL, src.vulnClient.baseURL)
		assert.Equal(t, testVulnerabilityToken, src.vulnClient.bearerToken)
		assert.Equal(t, 15*time.Second, src.vulnClient.httpClient.Timeout)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "/hooks/sysdig", webhook.Path)
	})

	t.Run("vulnerability api falls back to url and api-token", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(testConfig(t))
		require.NoError(t, err)
		assert.Equal(t, testURL, src.vulnClient.baseURL)
		assert.Equal(t, testAPIToken, src.vulnClient.bearerToken)

		webhook, err := src.GetWebhook(t.Context(), nil, nil)
		require.NoError(t, err, "the webhook needs nothing more than the sync")
		assert.Equal(t, "/sysdig/webhook", webhook.Path)
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(DefaultConfig())
		require.ErrorIs(t, err, ErrSysdigSource)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.Equal(t, []settings.FieldError{
			{Path: "/source/connection/authMethod", Message: "must be api-token"},
			{Path: "/source/connection/parameters/url", Message: "required"},
			{Path: "/source/connection/secrets/api-token", Message: "required"},
		}, settings.FieldErrors(err))
		assert.Nil(t, src)
	})
}

// TestStartSyncProcess replaces the package-level timeSource, so neither it nor
// its subtests run in parallel with the other tests that sync.
func TestStartSyncProcess(t *testing.T) {
	fixedTime := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	originalTimeSource := timeSource
	t.Cleanup(func() { timeSource = originalTimeSource })
	timeSource = func() time.Time { return fixedTime }

	tests := map[string]struct {
		typesToSync map[string]source.MappingExtras
		pages       []sysqlResponse
		expectData  []source.Data
	}{
		"single vulnerability type": {
			typesToSync: map[string]source.MappingExtras{
				"vulnerability": nil,
			},
			pages: []sysqlResponse{
				{
					Items: []map[string]any{
						{
							"vuln": map[string]any{"name": "CVE-2024-0001", "severity": "High"},
							"img":  map[string]any{"imageId": "sha256:abc", "imageReference": "nginx:latest"},
						},
					},
					Summary: sysqlSummary{FetchedItemsCount: 1},
				},
				{
					Items:   []map[string]any{},
					Summary: sysqlSummary{FetchedItemsCount: 0},
				},
			},
			expectData: []source.Data{
				{
					Type:      "vulnerability",
					Operation: source.DataOperationUpsert,
					Time:      fixedTime,
					Values: map[string]any{
						"vuln": map[string]any{"name": "CVE-2024-0001", "severity": "High"},
						"img":  map[string]any{"imageId": "sha256:abc", "imageReference": "nginx:latest"},
					},
				},
			},
		},
		"unknown type is skipped": {
			typesToSync: map[string]source.MappingExtras{
				"unknown-type": nil,
			},
			pages:      nil,
			expectData: nil,
		},
		"mixed known and unknown types": {
			typesToSync: map[string]source.MappingExtras{
				"vulnerability":  nil,
				"something-else": nil,
			},
			pages: []sysqlResponse{
				{
					Items: []map[string]any{
						{
							"vuln": map[string]any{"name": "CVE-2024-0002", "severity": "Low"},
							"img":  map[string]any{"imageId": "sha256:def", "imageReference": "alpine:3.18"},
						},
					},
					Summary: sysqlSummary{FetchedItemsCount: 1},
				},
				{
					Items:   []map[string]any{},
					Summary: sysqlSummary{FetchedItemsCount: 0},
				},
			},
			expectData: []source.Data{
				{
					Type:      "vulnerability",
					Operation: source.DataOperationUpsert,
					Time:      fixedTime,
					Values: map[string]any{
						"vuln": map[string]any{"name": "CVE-2024-0002", "severity": "Low"},
						"img":  map[string]any{"imageId": "sha256:def", "imageReference": "alpine:3.18"},
					},
				},
			},
		},
		"empty results": {
			typesToSync: map[string]source.MappingExtras{
				"vulnerability": nil,
			},
			pages: []sysqlResponse{
				{
					Items:   []map[string]any{},
					Summary: sysqlSummary{FetchedItemsCount: 0},
				},
			},
			expectData: nil,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var pageIndex atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				idx := int(pageIndex.Add(1)) - 1
				if tc.pages == nil || idx >= len(tc.pages) {
					t.Error("unexpected API request")
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				err := json.NewEncoder(w).Encode(tc.pages[idx])
				assert.NoError(t, err)
			}))
			t.Cleanup(server.Close)

			src := &Source{
				api: apiSettings{
					URL:         server.URL,
					APIToken:    "test-token",
					HTTPTimeout: 10 * time.Second,
					PageSize:    100,
				},
				client:  server.Client(),
				queries: knownTypes,
			}

			results := make(chan source.Data, 100)
			err := src.StartSyncProcess(t.Context(), tc.typesToSync, results)
			close(results)

			require.NoError(t, err)

			var got []source.Data
			for d := range results {
				got = append(got, d)
			}

			assert.Len(t, got, len(tc.expectData))
			for i, expected := range tc.expectData {
				assert.Equal(t, expected.Type, got[i].Type)
				assert.Equal(t, expected.Operation, got[i].Operation)
				assert.Equal(t, expected.Time, got[i].Time)
				assert.Equal(t, expected.Values, got[i].Values)
			}
		})
	}
}

func TestStartSyncProcessContextCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	src := &Source{
		api: apiSettings{
			URL:         "http://localhost",
			APIToken:    "test-token",
			HTTPTimeout: 10 * time.Second,
			PageSize:    100,
		},
		client:  http.DefaultClient,
		queries: knownTypes,
	}

	results := make(chan source.Data, 100)
	err := src.StartSyncProcess(ctx, map[string]source.MappingExtras{"vulnerability": nil}, results)
	close(results)

	assert.NoError(t, err)
	assert.Empty(t, results)
}

func TestStartSyncProcessConcurrencyGuard(t *testing.T) {
	t.Parallel()

	blockCh := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-blockCh
		resp := sysqlResponse{
			Items:   []map[string]any{},
			Summary: sysqlSummary{FetchedItemsCount: 0},
		}
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	src := &Source{
		api: apiSettings{
			URL:         server.URL,
			APIToken:    "test-token",
			HTTPTimeout: 10 * time.Second,
			PageSize:    100,
		},
		client:  server.Client(),
		queries: knownTypes,
	}

	results := make(chan source.Data, 100)
	typesToSync := map[string]source.MappingExtras{"vulnerability": nil}

	var wg sync.WaitGroup

	// Start first sync that blocks on the server.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = src.StartSyncProcess(t.Context(), typesToSync, results)
	}()

	// Give the first goroutine time to acquire the lock.
	// We use a short spin-wait instead of time.Sleep.
	require.Eventually(t, func() bool {
		return !src.syncLock.TryLock()
	}, 5*time.Second, 10*time.Millisecond, "first sync should have acquired the lock")

	// Second sync should return immediately due to lock.
	err := src.StartSyncProcess(t.Context(), typesToSync, results)
	assert.NoError(t, err)

	// Unblock the first sync.
	close(blockCh)
	wg.Wait()
}

func TestStartSyncProcessAPIError(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, err := w.Write([]byte("forbidden"))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	src := &Source{
		api: apiSettings{
			URL:         server.URL,
			APIToken:    "test-token",
			HTTPTimeout: 10 * time.Second,
			PageSize:    100,
		},
		client:  server.Client(),
		queries: knownTypes,
	}

	results := make(chan source.Data, 100)
	err := src.StartSyncProcess(t.Context(), map[string]source.MappingExtras{"vulnerability": nil}, results)
	close(results)

	require.ErrorIs(t, err, ErrSysdigSource, "a failed data type fails the sync")
	assert.ErrorContains(t, err, "data type vulnerability")
	assert.ErrorContains(t, err, "status 403")
	assert.Empty(t, results)
}
