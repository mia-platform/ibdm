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

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// testMappingName names the single mapping a test registers for a type, reproducing the
// one-extra-per-type configuration sources received before extras were grouped by mapping.
const testMappingName = "my-mapping"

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
