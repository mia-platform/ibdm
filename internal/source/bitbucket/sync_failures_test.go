// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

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
	fakeWorkspacesPath = "/2.0/user/workspaces"
	fakeWsOneReposPath = "/2.0/repositories/ws-one"
	fakeWsTwoReposPath = "/2.0/repositories/ws-two"

	workspacesLog   = "error listing workspaces, ending the workspace discovery"
	repositoriesLog = "error listing repositories, skipping the remaining repositories of the workspace"
	pipelinesLog    = "error syncing pipelines for repository, skipping"
)

// fakeFailure replaces the answer of the fake Bitbucket API to one route.
type fakeFailure struct {
	status int
	// hold keeps the request open until the client gives up on it.
	hold bool
}

// fakeBitbucket is a Bitbucket API with two pages of workspaces: ws-one on the first page, ws-two
// on the second. ws-one holds alpha on its first page of repositories and bravo on the second;
// ws-two holds charlie. Every repository has one pipeline. Next URLs are absolute, as Bitbucket
// sends them. It records every request as path?page=N.
type fakeBitbucket struct {
	failures map[string]fakeFailure

	lock     sync.Mutex
	requests []string
}

func (f *fakeBitbucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	page := r.URL.Query().Get("page")
	if page == "" {
		page = "1"
	}
	f.lock.Lock()
	f.requests = append(f.requests, r.URL.Path+"?page="+page)
	f.lock.Unlock()

	for _, key := range []string{r.URL.Path + "?page=" + page, r.URL.Path} {
		failure, ok := f.failures[key]
		if !ok {
			continue
		}
		if failure.hold {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(failure.status)
		w.Write([]byte(`{"error":{"message":"failure"}}`))
		return
	}

	nextPage := "http://" + r.Host + r.URL.Path + "?pagelen=100&page=2"
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == fakeWorkspacesPath && page == "1":
		json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{fakeWorkspace("ws-one")}, "next": nextPage})
	case r.URL.Path == fakeWorkspacesPath && page == "2":
		json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{fakeWorkspace("ws-two")}})
	case r.URL.Path == fakeWsOneReposPath && page == "1":
		json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{fakeRepo("ws-one", "alpha")}, "next": nextPage})
	case r.URL.Path == fakeWsOneReposPath && page == "2":
		json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{fakeRepo("ws-one", "bravo")}})
	case r.URL.Path == fakeWsTwoReposPath:
		json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{fakeRepo("ws-two", "charlie")}})
	case strings.HasSuffix(r.URL.Path, "/pipelines"):
		parts := strings.Split(r.URL.Path, "/")
		json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{{"uuid": parts[len(parts)-2] + "-pipe"}}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// recorded returns the requests received so far.
func (f *fakeBitbucket) recorded() []string {
	f.lock.Lock()
	defer f.lock.Unlock()
	return slices.Clone(f.requests)
}

// fakeWorkspace is a workspace access entry of the fake Bitbucket API.
func fakeWorkspace(slug string) map[string]any {
	return map[string]any{"workspace": map[string]any{"slug": slug}}
}

// fakeRepo is a repository of the fake Bitbucket API.
func fakeRepo(workspace, slug string) map[string]any {
	return map[string]any{"slug": slug, "full_name": workspace + "/" + slug}
}

// newFakeBitbucketSource returns a Source whose client points at a server backed by fake.
func newFakeBitbucketSource(t *testing.T, fake *fakeBitbucket) *Source {
	t.Helper()

	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	httpClient := server.Client()
	httpClient.Timeout = 5 * time.Second
	return &Source{
		client: &client{
			baseURL:     server.URL,
			accessToken: "test-token",
			httpClient:  httpClient,
		},
	}
}

// itemKeys returns "repository/<slug>" or "pipeline/<uuid>" for every item.
func itemKeys(t *testing.T, items []source.Data) []string {
	t.Helper()

	keys := make([]string, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case repositoryType:
			keys = append(keys, "repository/"+item.Values[repositoryType].(map[string]any)["slug"].(string))
		case pipelineType:
			keys = append(keys, "pipeline/"+item.Values["pipeline"].(map[string]any)["uuid"].(string))
		default:
			t.Fatalf("unexpected item type %q", item.Type)
		}
	}
	return keys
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

// errorMessages returns the message of every Error record in out.
func errorMessages(t *testing.T, out *lockedBuffer) []string {
	t.Helper()

	var messages []string
	for line := range strings.Lines(out.String()) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record))
		if record["@level"] == "error" {
			messages = append(messages, record["@message"].(string))
		}
	}
	return messages
}

var repositoriesAndPipelines = map[string]source.MappingExtras{
	repositoryType: {},
	pipelineType:   {},
}

func TestStartSyncProcessFailedParts(t *testing.T) {
	t.Parallel()

	allItems := []string{
		"repository/alpha", "pipeline/alpha-pipe",
		"repository/bravo", "pipeline/bravo-pipe",
		"repository/charlie", "pipeline/charlie-pipe",
	}
	without := func(removed ...string) []string {
		return slices.DeleteFunc(slices.Clone(allItems), func(key string) bool { return slices.Contains(removed, key) })
	}

	testCases := map[string]struct {
		workspace     string
		failures      map[string]fakeFailure
		expectedItems []string
		expectedErrs  []string
		expectedLogs  []string
	}{
		"no failure": {
			expectedItems: allItems,
		},
		"a failed pipelines page skips the pipelines of that repository only": {
			failures:      map[string]fakeFailure{fakeWsOneReposPath + "/alpha/pipelines": {status: http.StatusInternalServerError}},
			expectedItems: without("pipeline/alpha-pipe"),
			expectedErrs:  []string{"pipelines of repository ws-one/alpha: unexpected status 500"},
			expectedLogs:  []string{pipelinesLog},
		},
		"a failed repositories page ends that workspace and keeps the earlier pages": {
			failures:      map[string]fakeFailure{fakeWsOneReposPath + "?page=2": {status: http.StatusInternalServerError}},
			expectedItems: without("repository/bravo", "pipeline/bravo-pipe"),
			expectedErrs:  []string{"repositories of workspace ws-one: unexpected status 500"},
			expectedLogs:  []string{repositoriesLog},
		},
		"a failed first repositories page skips the workspace and the next workspace is read": {
			failures:      map[string]fakeFailure{fakeWsOneReposPath + "?page=1": {status: http.StatusUnauthorized}},
			expectedItems: []string{"repository/charlie", "pipeline/charlie-pipe"},
			expectedErrs:  []string{"repositories of workspace ws-one: unexpected status 401"},
			expectedLogs:  []string{repositoriesLog},
		},
		"a failed workspaces page ends the discovery and keeps the workspaces already read": {
			failures:      map[string]fakeFailure{fakeWorkspacesPath + "?page=2": {status: http.StatusInternalServerError}},
			expectedItems: without("repository/charlie", "pipeline/charlie-pipe"),
			expectedErrs:  []string{"workspaces: unexpected status 500"},
			expectedLogs:  []string{workspacesLog},
		},
		"a configured workspace reports its failed repositories page": {
			workspace:     "ws-one",
			failures:      map[string]fakeFailure{fakeWsOneReposPath + "?page=2": {status: http.StatusInternalServerError}},
			expectedItems: []string{"repository/alpha", "pipeline/alpha-pipe"},
			expectedErrs:  []string{"repositories of workspace ws-one: unexpected status 500"},
			expectedLogs:  []string{repositoriesLog},
		},
		"every failure is reported": {
			failures: map[string]fakeFailure{
				fakeWsOneReposPath + "/bravo/pipelines": {status: http.StatusBadGateway},
				fakeWsTwoReposPath:                      {status: http.StatusServiceUnavailable},
			},
			expectedItems: []string{"repository/alpha", "pipeline/alpha-pipe", "repository/bravo"},
			expectedErrs: []string{
				"pipelines of repository ws-one/bravo: unexpected status 502",
				"repositories of workspace ws-two: unexpected status 503",
			},
			expectedLogs: []string{pipelinesLog, repositoriesLog},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newFakeBitbucketSource(t, &fakeBitbucket{failures: test.failures})
			s.workspace = test.workspace
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, repositoriesAndPipelines, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrBitbucketSource)
			require.ErrorIs(t, err, ErrRetrievingAssets)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			prefix := ErrBitbucketSource.Error() + ": " + ErrRetrievingAssets.Error() + ": "
			assert.Len(t, strings.Split(strings.TrimPrefix(err.Error(), prefix), "\n"), len(test.expectedErrs), "one line per failure")
		})
	}
}

func TestStartSyncProcessReportsTimedOutCall(t *testing.T) {
	t.Parallel()

	s := newFakeBitbucketSource(t, &fakeBitbucket{failures: map[string]fakeFailure{
		fakeWsOneReposPath + "/alpha/pipelines": {hold: true},
	}})
	s.client.httpClient.Timeout = 50 * time.Millisecond
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(ctx, repositoriesAndPipelines, results)
	items := drain(results)

	require.ErrorIs(t, err, ErrBitbucketSource, "an API that is too slow is a failure, not a cancellation")
	assert.ErrorContains(t, err, "pipelines of repository ws-one/alpha")
	assert.Contains(t, itemKeys(t, items), "pipeline/charlie-pipe", "the sync goes on after the timeout")
	assert.Equal(t, []string{pipelinesLog}, errorMessages(t, logs))
}

func TestStartSyncProcessCancelledBeforeStart(t *testing.T) {
	t.Parallel()

	fake := &fakeBitbucket{}
	s := newFakeBitbucketSource(t, fake)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(ctx, repositoriesAndPipelines, results)

	require.NoError(t, err, "a cancelled sync is not a failure")
	assert.Empty(t, results)
	assert.Empty(t, fake.recorded())
	assert.Empty(t, errorMessages(t, logs), "a call cut by the cancellation is not logged")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	s := newFakeBitbucketSource(t, &fakeBitbucket{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- s.StartSyncProcess(ctx, repositoriesAndPipelines, results)
	}()

	// Receiving the first repository proves the listing was read: the next step is fetching its
	// pipelines and sending them, and nobody reads them.
	select {
	case data := <-results:
		require.Equal(t, repositoryType, data.Type)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the first repository never arrived")
	}

	// The margin only lets the sync fetch the pipelines and reach the blocked send before the
	// context is cancelled.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err, "a cancelled sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
	assert.Empty(t, errorMessages(t, logs))
}
