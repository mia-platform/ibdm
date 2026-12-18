// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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

// testQueries maps three fictional data types to the SysQL queries the fake
// upstream of dataTypesHandler tells apart.
var testQueries = map[string]string{
	"alpha":   "MATCH Alpha",
	"bravo":   "MATCH Bravo",
	"charlie": "MATCH Charlie",
}

// dataTypesHandler answers the first page of each query of testQueries with
// one item naming its data type, and the next page empty. It answers 500 to
// the data types in failing, and to the second page of those in failingNext.
func dataTypesHandler(t *testing.T, failing, failingNext []string) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request sysqlRequest
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		dataType := ""
		for name, query := range testQueries {
			if strings.HasPrefix(request.Query, query+" ") {
				dataType = name
			}
		}
		firstPage := strings.HasSuffix(request.Query, " OFFSET 0;")
		if slices.Contains(failing, dataType) || (!firstPage && slices.Contains(failingNext, dataType)) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		page := sysqlResponse{Items: []map[string]any{}}
		if firstPage {
			page = sysqlResponse{
				Items:   []map[string]any{{"dataType": dataType}},
				Summary: sysqlSummary{FetchedItemsCount: 1},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(page))
	})
}

// newTestSyncSource returns a Source that syncs the data types of testQueries
// from an upstream served by handler.
func newTestSyncSource(t *testing.T, handler http.Handler) *Source {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Source{
		api: apiSettings{
			URL:         server.URL,
			APIToken:    "test-token",
			HTTPTimeout: 10 * time.Second,
			PageSize:    100,
		},
		client:  server.Client(),
		queries: testQueries,
	}
}

// syncAllTestTypes runs a sync of every data type of testQueries and returns
// its error and the data type of every emitted item, sorted.
func syncAllTestTypes(t *testing.T, src *Source) ([]string, error) {
	t.Helper()

	typesToSync := make(map[string]source.MappingExtras, len(testQueries))
	for dataType := range testQueries {
		typesToSync[dataType] = nil
	}

	results := make(chan source.Data, 10)
	err := src.StartSyncProcess(t.Context(), typesToSync, results)
	close(results)

	emitted := []string{}
	for data := range results {
		assert.Equal(t, data.Type, data.Values["dataType"], "an item is emitted with the data type that read it")
		emitted = append(emitted, data.Type)
	}
	slices.Sort(emitted)
	return emitted, err
}

func TestStartSyncProcessFailedDataTypes(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		failing       []string
		expectedTypes []string
		expectedErrs  []string
	}{
		"no failure": {
			expectedTypes: []string{"alpha", "bravo", "charlie"},
		},
		"a data type fails and the others are synced": {
			failing:       []string{"alpha"},
			expectedTypes: []string{"bravo", "charlie"},
			expectedErrs:  []string{"data type alpha"},
		},
		"every failure is reported": {
			failing:       []string{"alpha", "charlie"},
			expectedTypes: []string{"bravo"},
			expectedErrs:  []string{"data type alpha", "data type charlie"},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := newTestSyncSource(t, dataTypesHandler(t, test.failing, nil))
			emitted, err := syncAllTestTypes(t, src)
			assert.Equal(t, test.expectedTypes, emitted)

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrSysdigSource)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			assert.NotContains(t, err.Error(), "data type bravo")
		})
	}
}

func TestStartSyncProcessFailedPageEndsDataType(t *testing.T) {
	t.Parallel()

	src := newTestSyncSource(t, dataTypesHandler(t, nil, []string{"alpha"}))
	emitted, err := syncAllTestTypes(t, src)

	require.ErrorIs(t, err, ErrSysdigSource)
	assert.ErrorContains(t, err, "data type alpha")
	assert.NotContains(t, err.Error(), "data type bravo")
	assert.Equal(t, []string{"alpha", "bravo", "charlie"}, emitted,
		"the page read before the failure is kept and the other data types are synced")
}

func TestStartSyncProcessReportsTimedOutDataType(t *testing.T) {
	t.Parallel()

	fixture := dataTypesHandler(t, nil, nil)
	src := newTestSyncSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		if strings.Contains(string(body), testQueries["alpha"]) {
			// Held until the client gives up on the request.
			<-r.Context().Done()
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		fixture.ServeHTTP(w, r)
	}))
	src.client.Timeout = 50 * time.Millisecond

	emitted, err := syncAllTestTypes(t, src)
	require.ErrorIs(t, err, ErrSysdigSource, "an API that is too slow is a failure, not a cancellation")
	assert.ErrorContains(t, err, "data type alpha")
	assert.Equal(t, []string{"bravo", "charlie"}, emitted, "the sync goes on after the timeout")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(sysqlResponse{
			Items: []map[string]any{
				{"vuln": map[string]any{"name": "CVE-2024-0001"}},
				{"vuln": map[string]any{"name": "CVE-2024-0002"}},
			},
			Summary: sysqlSummary{FetchedItemsCount: 2},
		}))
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

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- src.StartSyncProcess(ctx, map[string]source.MappingExtras{vulnerabilityType: nil}, results)
	}()

	// Receiving the first item proves the page was read: the next step is
	// sending the second item of the same page, which nobody reads.
	select {
	case data := <-results:
		assert.Equal(t, map[string]any{"name": "CVE-2024-0001"}, data.Values["vuln"])
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the first item never arrived")
	}

	// Moving from one send to the next takes no I/O; the margin only lets the
	// sync reach the blocked send before the context is cancelled.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err, "a cancelled sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
}
