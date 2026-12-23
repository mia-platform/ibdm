// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	testPersonalToken = "my-token"

	typeFailureLog = "error listing type, skipping its remaining items"

	// unauthorizedBody is the error answer of the API to an expired or revoked token.
	unauthorizedBody = `{"$id":"1","message":"TF400813: The user is not authorized to access this resource.","typeKey":"UnauthorizedRequestException"}`
)

// Pages of the fake API: the repositories are on a single page, the teams on two.
const (
	repositoriesPage = "repositories"
	teamsPage1       = "teams-1"
	teamsPage2       = "teams-2"
)

// fakeFailure replaces the answer of the fake API to one page.
type fakeFailure struct {
	status int
	body   string
	// hang holds the request until the client drops it.
	hang bool
}

// fakeAPI is a fake Azure DevOps API answering as the one of the sync tests, except for the pages
// listed in failures, and counting the requests it receives.
type fakeAPI struct {
	*httptest.Server

	mu       sync.Mutex
	requests []string
}

func newFakeAPI(t *testing.T, failures map[string]fakeFailure) *fakeAPI {
	t.Helper()

	api := &fakeAPI{}
	api.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		assert.True(t, ok, "every request is authenticated")
		assert.Empty(t, user)
		assert.Equal(t, testPersonalToken, password)

		page, body := pageOf(r)
		api.mu.Lock()
		api.requests = append(api.requests, page)
		api.mu.Unlock()

		if failure, ok := failures[page]; ok {
			if failure.hang {
				<-r.Context().Done()
				return
			}
			w.WriteHeader(failure.status)
			_, err := w.Write([]byte(failure.body))
			assert.NoError(t, err)
			return
		}

		if body == nil {
			assert.Fail(t, "unexpected remote call", "request", r.RequestURI)
			http.NotFound(w, r)
			return
		}
		if page == teamsPage1 {
			w.Header().Set(continuationHeader, "123")
		}
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write(body)
		assert.NoError(t, err)
	}))
	t.Cleanup(api.Close)

	return api
}

// pageOf returns the page r asks for and its body in the fake API, nil when the request is
// unknown.
func pageOf(r *http.Request) (string, []byte) {
	switch {
	case r.URL.Path == "/_apis/git/repositories":
		return repositoriesPage, repositoriesRawJSON
	case r.URL.Path == "/_apis/teams" && r.URL.Query().Get("continuationToken") == "123":
		return teamsPage2, teamsRawJSON2
	case r.URL.Path == "/_apis/teams":
		return teamsPage1, teamsRawJSON1
	default:
		return r.URL.Path, nil
	}
}

// received returns the pages requested so far, in order.
func (api *fakeAPI) received() []string {
	api.mu.Lock()
	defer api.mu.Unlock()
	return append([]string{}, api.requests...)
}

// newTestSource returns a Source reading from api.
func newTestSource(api *fakeAPI) *Source {
	return &Source{
		api: apiSettings{
			OrganizationURL: api.URL,
			PersonalToken:   testPersonalToken,
		},
	}
}

// itemNames returns the name of every item in items.
func itemNames(items []source.Data) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, fmt.Sprint(item.Values["name"]))
	}
	return names
}

// drain closes results and returns what was written on it.
func drain(results chan source.Data) []source.Data {
	close(results)
	items := make([]source.Data, 0, len(results))
	for item := range results {
		items = append(items, item)
	}
	return items
}

// lockedBuffer is a bytes.Buffer safe for concurrent writes and reads.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// withCapturedLogs returns ctx carrying a logger whose JSON records are written to the returned
// buffer.
func withCapturedLogs(ctx context.Context) (context.Context, *lockedBuffer) {
	out := &lockedBuffer{}
	return logger.WithContext(ctx, logger.NewLogger(out)), out
}

// errorRecords returns every Error record in out.
func errorRecords(t *testing.T, out *lockedBuffer) []map[string]any {
	t.Helper()

	var records []map[string]any
	for line := range strings.Lines(out.String()) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record))
		if record["@level"] == "error" {
			records = append(records, record)
		}
	}
	return records
}

var bothTypes = map[string]source.MappingExtras{
	gitRepositoryType: nil,
	teamType:          nil,
}

func TestStartSyncProcessFailedTypes(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		failures         map[string]fakeFailure
		expectedItems    []string
		expectedErrs     []string
		expectedTypes    []string
		expectedRequests []string
	}{
		"no failure": {
			expectedItems:    []string{"repo1", "repo2", "team1", "team2"},
			expectedRequests: []string{repositoriesPage, teamsPage1, teamsPage2},
		},
		"an error answer skips the type and the next type runs": {
			failures: map[string]fakeFailure{
				repositoriesPage: {status: http.StatusUnauthorized, body: unauthorizedBody},
			},
			expectedItems: []string{"team1", "team2"},
			expectedErrs: []string{
				"type gitrepository: unexpected status 401: TF400813: The user is not authorized to access this resource.",
			},
			expectedTypes:    []string{gitRepositoryType},
			expectedRequests: []string{repositoriesPage, teamsPage1, teamsPage2},
		},
		"a failed later page ends the type and keeps the earlier pages": {
			failures: map[string]fakeFailure{
				teamsPage2: {status: http.StatusInternalServerError, body: "upstream unavailable\n"},
			},
			expectedItems:    []string{"repo1", "repo2", "team1"},
			expectedErrs:     []string{"type team: unexpected status 500: upstream unavailable"},
			expectedTypes:    []string{teamType},
			expectedRequests: []string{repositoriesPage, teamsPage1, teamsPage2},
		},
		"an error answer without a message keeps its body": {
			failures: map[string]fakeFailure{
				teamsPage1: {status: http.StatusNotFound, body: `{"typeKey":"ProjectDoesNotExistException"}`},
			},
			expectedItems:    []string{"repo1", "repo2"},
			expectedErrs:     []string{`type team: unexpected status 404: {"typeKey":"ProjectDoesNotExistException"}`},
			expectedTypes:    []string{teamType},
			expectedRequests: []string{repositoriesPage, teamsPage1},
		},
		"an unreadable page is a failure": {
			failures: map[string]fakeFailure{
				repositoriesPage: {status: http.StatusOK, body: "not json"},
			},
			expectedItems:    []string{"team1", "team2"},
			expectedErrs:     []string{"type gitrepository: failed to decode response: "},
			expectedTypes:    []string{gitRepositoryType},
			expectedRequests: []string{repositoriesPage, teamsPage1, teamsPage2},
		},
		"every failure is reported": {
			failures: map[string]fakeFailure{
				repositoriesPage: {status: http.StatusUnauthorized, body: unauthorizedBody},
				teamsPage1:       {status: http.StatusForbidden, body: unauthorizedBody},
			},
			expectedItems: []string{},
			expectedErrs: []string{
				"type gitrepository: unexpected status 401: TF400813",
				"type team: unexpected status 403: TF400813",
			},
			expectedTypes:    []string{gitRepositoryType, teamType},
			expectedRequests: []string{repositoriesPage, teamsPage1},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			api := newFakeAPI(t, test.failures)
			devOpsSource := newTestSource(api)
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := devOpsSource.StartSyncProcess(ctx, bothTypes, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemNames(items))
			assert.Equal(t, test.expectedRequests, api.received())
			assert.Nil(t, devOpsSource.syncContext.Load(), "the sync leaves no cancel function behind")

			records := errorRecords(t, logs)
			loggedTypes := make([]string, 0, len(records))
			for _, record := range records {
				assert.Equal(t, typeFailureLog, record["@message"])
				assert.NotContains(t, record["error"], testPersonalToken)
				loggedTypes = append(loggedTypes, record["type"].(string))
			}
			if len(test.expectedTypes) == 0 {
				assert.Empty(t, loggedTypes, "a successful sync logs no error")
			} else {
				assert.Equal(t, test.expectedTypes, loggedTypes, "one Error log per failed type")
			}

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrDevOpsSource)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			assert.NotContains(t, err.Error(), testPersonalToken)
			assert.Equal(t, len(test.expectedTypes), strings.Count(err.Error(), "type "), "one entry per failed type")
		})
	}
}

func TestStartSyncProcessTruncatesTheErrorBody(t *testing.T) {
	t.Parallel()

	api := newFakeAPI(t, map[string]fakeFailure{
		teamsPage1: {status: http.StatusBadGateway, body: strings.Repeat("x", 4*maxErrorBodySize)},
	})
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data, 20)
	err := newTestSource(api).StartSyncProcess(ctx, map[string]source.MappingExtras{teamType: nil}, results)
	items := drain(results)

	require.ErrorIs(t, err, ErrDevOpsSource)
	assert.ErrorContains(t, err, "type team: unexpected status 502: "+strings.Repeat("x", maxErrorBodySize))
	assert.NotContains(t, err.Error(), strings.Repeat("x", maxErrorBodySize+1), "the body is truncated")
	assert.Empty(t, items)
	assert.Len(t, errorRecords(t, logs), 1)
}

func TestSyncResourcesTimedOutRequestIsAFailure(t *testing.T) {
	t.Parallel()

	api := newFakeAPI(t, map[string]fakeFailure{
		repositoriesPage: {hang: true},
	})
	serverURL, err := url.Parse(api.URL)
	require.NoError(t, err)
	devOpsClient := &client{
		organizationURL: serverURL,
		personalToken:   testPersonalToken,
		client:          http.Client{Timeout: 50 * time.Millisecond},
	}
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data, 20)
	errs := syncResources(ctx, logger.FromContext(ctx), devOpsClient, bothTypes, results)
	items := drain(results)

	require.Len(t, errs, 1)
	require.ErrorIs(t, errs[0], context.DeadlineExceeded)
	assert.ErrorContains(t, errs[0], "type gitrepository: ")
	assert.Equal(t, []string{"team1", "team2"}, itemNames(items), "the next type still runs")
	assert.Len(t, errorRecords(t, logs), 1)
}

func TestStartSyncProcessSkipsUnknownTypes(t *testing.T) {
	t.Parallel()

	api := newFakeAPI(t, nil)
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data, 20)
	err := newTestSource(api).StartSyncProcess(ctx, map[string]source.MappingExtras{"pipeline": nil, teamType: nil}, results)
	items := drain(results)

	require.NoError(t, err)
	assert.Equal(t, []string{"team1", "team2"}, itemNames(items))
	assert.Equal(t, []string{teamsPage1, teamsPage2}, api.received(), "an unknown type sends no request")
	assert.Empty(t, errorRecords(t, logs))
}

func TestStartSyncProcessCancelledBeforeStart(t *testing.T) {
	t.Parallel()

	api := newFakeAPI(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data, 20)
	err := newTestSource(api).StartSyncProcess(ctx, bothTypes, results)

	require.NoError(t, err, "a cancelled sync is not a failure")
	assert.Empty(t, results)
	assert.Empty(t, errorRecords(t, logs), "a request cut by the cancellation is not logged")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	api := newFakeAPI(t, nil)
	devOpsSource := newTestSource(api)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- devOpsSource.StartSyncProcess(ctx, bothTypes, results)
	}()

	// Receiving the first repository proves the page was read: the next step is sending the
	// second repository, and nobody reads it.
	select {
	case data := <-results:
		require.Equal(t, "repo1", data.Values["name"])
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the first repository never arrived")
	}

	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err, "a cancelled sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
	assert.Empty(t, errorRecords(t, logs))
	assert.Nil(t, devOpsSource.syncContext.Load(), "the sync leaves no cancel function behind")
}
