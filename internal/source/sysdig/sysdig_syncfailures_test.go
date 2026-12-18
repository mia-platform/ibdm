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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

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
