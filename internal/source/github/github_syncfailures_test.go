// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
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
	fakeVersion      = "2026-03-10"
	fakeOtherVersion = "2024-01-01"

	fakeReposPath = "/orgs/test-org/repos"
)

// fakeFailure replaces the answer of the fake GitHub API to one route.
type fakeFailure struct {
	status  int
	headers map[string]string
	// hold keeps the request open until the client gives up on it.
	hold bool
}

// fakeGitHub is a GitHub API with two pages of repositories: alpha and bravo on the first page,
// charlie on the second, or all three on a single page when onePage is set. Every repository has
// one language and one workflow run. It records every request as path?page=N@version.
type fakeGitHub struct {
	failures map[string]fakeFailure
	onePage  bool

	lock     sync.Mutex
	requests []string
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	page := r.URL.Query().Get("page")
	version := r.Header.Get("X-GitHub-Api-Version")
	f.lock.Lock()
	f.requests = append(f.requests, r.URL.Path+"?page="+page+"@"+version)
	f.lock.Unlock()

	for _, key := range []string{r.URL.Path + "?page=" + page + "@" + version, r.URL.Path + "?page=" + page, r.URL.Path + "@" + version, r.URL.Path} {
		failure, ok := f.failures[key]
		if !ok {
			continue
		}
		if failure.hold {
			<-r.Context().Done()
			return
		}
		for name, value := range failure.headers {
			w.Header().Set(name, value)
		}
		w.WriteHeader(failure.status)
		w.Write([]byte(`{"message":"failure"}`))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == fakeReposPath && page == "1" && f.onePage:
		json.NewEncoder(w).Encode([]map[string]any{fakeRepository("alpha"), fakeRepository("bravo"), fakeRepository("charlie")})
	case r.URL.Path == fakeReposPath && page == "1":
		w.Header().Set("Link", `<http://example.com/orgs/test-org/repos?page=2>; rel="next"`)
		json.NewEncoder(w).Encode([]map[string]any{fakeRepository("alpha"), fakeRepository("bravo")})
	case r.URL.Path == fakeReposPath && page == "2":
		json.NewEncoder(w).Encode([]map[string]any{fakeRepository("charlie")})
	case strings.HasSuffix(r.URL.Path, "/languages"):
		json.NewEncoder(w).Encode(map[string]float64{"Go": 1000})
	case strings.HasSuffix(r.URL.Path, "/actions/runs"):
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/repos/test-org/"), "/actions/runs")
		json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "workflow_runs": []map[string]any{{"id": name + "-run"}}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// recorded returns the requests received so far.
func (f *fakeGitHub) recorded() []string {
	f.lock.Lock()
	defer f.lock.Unlock()
	return slices.Clone(f.requests)
}

// fakeRepository is a repository of the fake GitHub API.
func fakeRepository(name string) map[string]any {
	return map[string]any{"name": name, "full_name": "test-org/" + name, "owner": map[string]any{"login": "test-org"}}
}

// newFakeGitHubSource returns a Source whose client points at a server backed by fake.
func newFakeGitHubSource(t *testing.T, fake *fakeGitHub) *Source {
	t.Helper()

	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	httpClient := server.Client()
	httpClient.Timeout = 5 * time.Second
	return &Source{
		client: &client{
			baseURL:    server.URL,
			org:        "test-org",
			token:      "test-token",
			pageSize:   100,
			httpClient: httpClient,
		},
	}
}

// itemKeys returns "repository/<name>" or "workflow_run/<id>" for every item.
func itemKeys(t *testing.T, items []source.Data) []string {
	t.Helper()

	keys := make([]string, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case repositoryType:
			keys = append(keys, "repository/"+item.Values[repositoryType].(map[string]any)["name"].(string))
		case workflowRunType:
			keys = append(keys, "workflow_run/"+item.Values[workflowRunType].(map[string]any)["id"].(string))
		default:
			t.Fatalf("unexpected item type %q", item.Type)
		}
	}
	return keys
}

// languagesOf returns, for every repository item, whether it was sent with languages.
func languagesOf(items []source.Data) map[string]bool {
	languages := make(map[string]bool)
	for _, item := range items {
		if item.Type == repositoryType {
			_, ok := item.Values["repositoryLanguages"]
			languages[item.Values[repositoryType].(map[string]any)["name"].(string)] = ok
		}
	}
	return languages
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

// errorMessages returns the message of every Error record in out.
func errorMessages(t *testing.T, out *lockedBuffer) []string {
	t.Helper()

	records := errorRecords(t, out)
	if len(records) == 0 {
		return nil
	}
	messages := make([]string, 0, len(records))
	for _, record := range records {
		messages = append(messages, record["@message"].(string))
	}
	return messages
}

var repositoriesAndRuns = map[string]source.MappingExtras{
	repositoryType:  {testMappingName: {apiVersionKey: fakeVersion}},
	workflowRunType: {testMappingName: {apiVersionKey: fakeVersion}},
}

const (
	languagesLog = "error fetching repository languages, sending the repository without languages"
	runsLog      = "error listing workflow runs, skipping the remaining runs of the repository"
	reposLog     = "error listing repositories, ending the listing"
	rateLimitLog = "rate limit exhausted, stopping the sync"
)

func TestStartSyncProcessFailedParts(t *testing.T) {
	t.Parallel()

	allItems := []string{
		"repository/alpha", "workflow_run/alpha-run",
		"repository/bravo", "workflow_run/bravo-run",
		"repository/charlie", "workflow_run/charlie-run",
	}
	without := func(removed ...string) []string {
		return slices.DeleteFunc(slices.Clone(allItems), func(key string) bool { return slices.Contains(removed, key) })
	}
	allLanguages := map[string]bool{"alpha": true, "bravo": true, "charlie": true}

	testCases := map[string]struct {
		failures          map[string]fakeFailure
		expectedItems     []string
		expectedLanguages map[string]bool
		expectedErrs      []string
		expectedLogs      []string
	}{
		"no failure": {
			expectedItems:     allItems,
			expectedLanguages: allLanguages,
		},
		"a failed languages call sends the repository without languages": {
			failures:          map[string]fakeFailure{"/repos/test-org/bravo/languages": {status: http.StatusInternalServerError}},
			expectedItems:     allItems,
			expectedLanguages: map[string]bool{"alpha": true, "bravo": false, "charlie": true},
			expectedErrs:      []string{"languages of repository test-org/bravo: unexpected status code 500"},
			expectedLogs:      []string{languagesLog},
		},
		"a failed workflow runs page skips the runs of that repository only": {
			failures:          map[string]fakeFailure{"/repos/test-org/alpha/actions/runs": {status: http.StatusInternalServerError}},
			expectedItems:     without("workflow_run/alpha-run"),
			expectedLanguages: allLanguages,
			expectedErrs:      []string{"workflow runs of repository test-org/alpha: unexpected status 500"},
			expectedLogs:      []string{runsLog},
		},
		"a secondary rate limit is an ordinary failure": {
			failures: map[string]fakeFailure{"/repos/test-org/alpha/actions/runs": {
				status:  http.StatusForbidden,
				headers: map[string]string{"Retry-After": "60", "X-Ratelimit-Remaining": "10"},
			}},
			expectedItems:     without("workflow_run/alpha-run"),
			expectedLanguages: allLanguages,
			expectedErrs:      []string{"workflow runs of repository test-org/alpha: unexpected status 403"},
			expectedLogs:      []string{runsLog},
		},
		"a failed repositories page ends the listing and keeps the earlier pages": {
			failures:          map[string]fakeFailure{fakeReposPath + "?page=2": {status: http.StatusInternalServerError}},
			expectedItems:     without("repository/charlie", "workflow_run/charlie-run"),
			expectedLanguages: map[string]bool{"alpha": true, "bravo": true},
			expectedErrs:      []string{"repositories listed with API version 2026-03-10: unexpected status 500"},
			expectedLogs:      []string{reposLog},
		},
		"every failure is reported": {
			failures: map[string]fakeFailure{
				"/repos/test-org/alpha/languages":      {status: http.StatusBadGateway},
				"/repos/test-org/charlie/actions/runs": {status: http.StatusServiceUnavailable},
			},
			expectedItems:     without("workflow_run/charlie-run"),
			expectedLanguages: map[string]bool{"alpha": false, "bravo": true, "charlie": true},
			expectedErrs: []string{
				"languages of repository test-org/alpha: unexpected status code 502",
				"workflow runs of repository test-org/charlie: unexpected status 503",
			},
			expectedLogs: []string{languagesLog, runsLog},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newFakeGitHubSource(t, &fakeGitHub{failures: test.failures})
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, repositoriesAndRuns, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			assert.Equal(t, test.expectedLanguages, languagesOf(items))
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrGitHubSource)
			require.ErrorIs(t, err, ErrRetrievingAssets)
			require.NotErrorIs(t, err, ErrRateLimitExhausted)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			prefix := ErrGitHubSource.Error() + ": " + ErrRetrievingAssets.Error() + ": "
			assert.Len(t, strings.Split(strings.TrimPrefix(err.Error(), prefix), "\n"), len(test.expectedErrs), "one line per failure")
		})
	}
}

func TestStartSyncProcessFailedListingDoesNotStopTheNextOne(t *testing.T) {
	t.Parallel()

	fake := &fakeGitHub{failures: map[string]fakeFailure{
		fakeReposPath + "?page=1@" + fakeOtherVersion: {status: http.StatusInternalServerError},
	}}
	s := newFakeGitHubSource(t, fake)
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(ctx, map[string]source.MappingExtras{
		repositoryType: {
			"a-repos": {apiVersionKey: fakeOtherVersion},
			"b-repos": {apiVersionKey: fakeVersion},
		},
	}, results)
	items := drain(results)

	require.ErrorIs(t, err, ErrGitHubSource)
	assert.ErrorContains(t, err, "repositories listed with API version 2024-01-01: unexpected status 500")
	assert.Equal(t, []string{"repository/alpha", "repository/bravo", "repository/charlie"}, itemKeys(t, items),
		"the listing of the other API version still runs")
	for _, item := range items {
		assert.Equal(t, []string{"b-repos"}, item.Mappings)
	}
	assert.Equal(t, []string{reposLog}, errorMessages(t, logs))
}

func TestStartSyncProcessStopsOnExhaustedRateLimit(t *testing.T) {
	t.Parallel()

	rateLimited := fakeFailure{
		status:  http.StatusForbidden,
		headers: map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "1767225600"},
	}
	// The repositories are listed with two API versions, so that a second listing would follow.
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {
			"a-repos": {apiVersionKey: fakeOtherVersion},
			"b-repos": {apiVersionKey: fakeVersion},
		},
		workflowRunType: {testMappingName: {apiVersionKey: fakeVersion}},
	}

	testCases := map[string]struct {
		failures         map[string]fakeFailure
		expectedItems    []string
		expectedErrs     []string
		expectedLogs     []string
		expectedRequests []string
	}{
		"on a workflow runs page": {
			failures: map[string]fakeFailure{
				"/repos/test-org/alpha/languages":    {status: http.StatusInternalServerError},
				"/repos/test-org/bravo/actions/runs": rateLimited,
			},
			expectedItems: []string{"repository/alpha", "workflow_run/alpha-run", "repository/bravo"},
			expectedErrs: []string{
				"languages of repository test-org/alpha: unexpected status code 500",
				"workflow runs of repository test-org/bravo: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			},
			expectedLogs: []string{languagesLog, rateLimitLog},
			expectedRequests: []string{
				fakeReposPath + "?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/actions/runs?page=1@" + fakeVersion,
				"/repos/test-org/bravo/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/bravo/actions/runs?page=1@" + fakeVersion,
			},
		},
		"on a repositories page": {
			failures: map[string]fakeFailure{
				fakeReposPath + "?page=2": rateLimited,
			},
			expectedItems: []string{"repository/alpha", "workflow_run/alpha-run", "repository/bravo", "workflow_run/bravo-run"},
			expectedErrs: []string{
				"repositories listed with API version 2024-01-01: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			},
			expectedLogs: []string{rateLimitLog},
			expectedRequests: []string{
				fakeReposPath + "?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/actions/runs?page=1@" + fakeVersion,
				"/repos/test-org/bravo/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/bravo/actions/runs?page=1@" + fakeVersion,
				fakeReposPath + "?page=2@" + fakeOtherVersion,
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeGitHub{failures: test.failures}
			s := newFakeGitHubSource(t, fake)
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, typesToSync, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			assert.Equal(t, test.expectedRequests, fake.recorded(), "no request follows the exhausted rate limit")
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))
			records := errorRecords(t, logs)
			assert.Equal(t, "2026-01-01T00:00:00Z", records[len(records)-1]["resetsAt"])

			require.ErrorIs(t, err, ErrGitHubSource)
			require.ErrorIs(t, err, ErrRateLimitExhausted)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
		})
	}
}

func TestStartSyncProcessLanguagesRateLimit(t *testing.T) {
	t.Parallel()

	// The repositories are on a single page, so that no later listing call would stop the sync.
	repositoriesOnly := map[string]source.MappingExtras{
		repositoryType: {testMappingName: {apiVersionKey: fakeVersion}},
	}
	exhausted := map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "1767225600"}
	stopRequests := []string{
		fakeReposPath + "?page=1@" + fakeVersion,
		"/repos/test-org/alpha/languages?page=1@" + fakeVersion,
		"/repos/test-org/bravo/languages?page=1@" + fakeVersion,
	}

	testCases := map[string]struct {
		failure           fakeFailure
		expectedItems     []string
		expectedLanguages map[string]bool
		expectedRequests  []string
		expectedErr       string
		expectedLogs      []string
		expectedStop      bool
	}{
		"a 403 with no remaining requests stops the sync before the repository is sent": {
			failure:           fakeFailure{status: http.StatusForbidden, headers: exhausted},
			expectedItems:     []string{"repository/alpha"},
			expectedLanguages: map[string]bool{"alpha": true},
			expectedRequests:  stopRequests,
			expectedErr:       "languages of repository test-org/bravo: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			expectedLogs:      []string{rateLimitLog},
			expectedStop:      true,
		},
		"a 429 with no remaining requests stops the sync before the repository is sent": {
			failure:           fakeFailure{status: http.StatusTooManyRequests, headers: exhausted},
			expectedItems:     []string{"repository/alpha"},
			expectedLanguages: map[string]bool{"alpha": true},
			expectedRequests:  stopRequests,
			expectedErr:       "languages of repository test-org/bravo: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			expectedLogs:      []string{rateLimitLog},
			expectedStop:      true,
		},
		"a secondary rate limit sends the repository without languages and the sync goes on": {
			failure: fakeFailure{
				status:  http.StatusForbidden,
				headers: map[string]string{"Retry-After": "60", "X-Ratelimit-Remaining": "10"},
			},
			expectedItems:     []string{"repository/alpha", "repository/bravo", "repository/charlie"},
			expectedLanguages: map[string]bool{"alpha": true, "bravo": false, "charlie": true},
			expectedRequests: append(slices.Clone(stopRequests),
				"/repos/test-org/charlie/languages?page=1@"+fakeVersion,
			),
			expectedErr:  "languages of repository test-org/bravo: unexpected status code 403",
			expectedLogs: []string{languagesLog},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeGitHub{
				onePage:  true,
				failures: map[string]fakeFailure{"/repos/test-org/bravo/languages": test.failure},
			}
			s := newFakeGitHubSource(t, fake)
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, repositoriesOnly, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			assert.Equal(t, test.expectedLanguages, languagesOf(items))
			assert.Equal(t, test.expectedRequests, fake.recorded())
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))

			require.ErrorIs(t, err, ErrGitHubSource)
			require.ErrorIs(t, err, ErrRetrievingAssets)
			assert.ErrorContains(t, err, test.expectedErr)
			if !test.expectedStop {
				require.NotErrorIs(t, err, ErrRateLimitExhausted)
				return
			}
			require.ErrorIs(t, err, ErrRateLimitExhausted)
			records := errorRecords(t, logs)
			require.Len(t, records, 1)
			assert.Equal(t, "2026-01-01T00:00:00Z", records[0]["resetsAt"])
		})
	}
}

func TestStartSyncProcessReportsTimedOutCall(t *testing.T) {
	t.Parallel()

	s := newFakeGitHubSource(t, &fakeGitHub{failures: map[string]fakeFailure{
		"/repos/test-org/alpha/actions/runs": {hold: true},
	}})
	s.client.httpClient.Timeout = 50 * time.Millisecond

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(t.Context(), repositoriesAndRuns, results)
	items := drain(results)

	require.ErrorIs(t, err, ErrGitHubSource, "an API that is too slow is a failure, not a cancellation")
	assert.ErrorContains(t, err, "workflow runs of repository test-org/alpha")
	assert.Contains(t, itemKeys(t, items), "workflow_run/charlie-run", "the sync goes on after the timeout")
}

func TestStartSyncProcessCancelledBeforeStart(t *testing.T) {
	t.Parallel()

	fake := &fakeGitHub{}
	s := newFakeGitHubSource(t, fake)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(ctx, repositoriesAndRuns, results)

	require.NoError(t, err, "a cancelled sync is not a failure")
	assert.Empty(t, results)
	assert.Empty(t, fake.recorded())
	assert.Empty(t, errorMessages(t, logs), "a call cut by the cancellation is not logged")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	s := newFakeGitHubSource(t, &fakeGitHub{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- s.StartSyncProcess(ctx, repositoriesAndRuns, results)
	}()

	// Receiving the first repository proves the listing was read: the next step is fetching its
	// workflow runs and sending them, and nobody reads them.
	select {
	case data := <-results:
		require.Equal(t, repositoryType, data.Type)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the first repository never arrived")
	}

	// The margin only lets the sync fetch the workflow runs and reach the blocked send before the
	// context is cancelled.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err, "a cancelled sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
}

func TestRepositoryEmissionsLanguagesFailure(t *testing.T) {
	t.Parallel()

	s := newFakeGitHubSource(t, &fakeGitHub{failures: map[string]fakeFailure{
		"/repos/test-org/alpha/languages": {status: http.StatusInternalServerError},
	}})
	ctx, logs := withCapturedLogs(t.Context())

	data := repositoryEmissions(ctx, s.client, source.MappingExtras{testMappingName: nil}, fakeRepository("alpha"), source.DataOperationUpsert)

	require.Len(t, data, 1)
	assert.Equal(t, map[string]any{repositoryType: fakeRepository("alpha")}, data[0].Values, "the repository is emitted without languages")
	records := errorRecords(t, logs)
	require.Len(t, records, 1)
	assert.Equal(t, languagesLog, records[0]["@message"])
	assert.Equal(t, "test-org/alpha", records[0]["repository"])
}
