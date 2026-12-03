// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartSyncProcess(t *testing.T) {
	singleProject := []map[string]any{{"id": float64(1), "name": "my-project", "updated_at": "2024-01-01T12:00:00Z"}}
	singlePipeline := []map[string]any{{"id": float64(100), "status": "success", "updated_at": "2024-01-02T12:00:00Z"}}

	testCases := map[string]struct {
		handler           http.HandlerFunc
		typesToSync       map[string]source.MappingExtras
		expectedDataCount int
		checkData         func(t *testing.T, data []source.Data)
		expectErr         bool
		lockBeforeRun     bool
	}{
		"sync projects": {
			handler: paginatedHandler(t, map[string]any{
				"/api/v4/projects":                 singleProject,
				"/api/v4/projects/1/languages":     map[string]any{"Go": 100.0},
				"/api/v4/projects/1/access_tokens": []map[string]any{},
			}),
			typesToSync: map[string]source.MappingExtras{
				projectResource: nil,
			},
			expectedDataCount: 1,
			checkData: func(t *testing.T, data []source.Data) {
				t.Helper()
				assert.Equal(t, projectResource, data[0].Type)
				assert.Equal(t, source.DataOperationUpsert, data[0].Operation)
				innerProject, _ := data[0].Values["project"].(map[string]any)
				assert.Equal(t, "my-project", innerProject["name"])
				assert.Equal(t, map[string]any{"Go": 100.0}, data[0].Values["project_languages"])
			},
		},
		"sync pipelines only without project resource is no-op": {
			handler:           paginatedHandler(t, map[string]any{}),
			typesToSync:       map[string]source.MappingExtras{pipelineResource: nil},
			expectedDataCount: 0,
		},
		"sync projects and pipelines": {
			handler: paginatedHandler(t, map[string]any{
				"/api/v4/projects":                 singleProject,
				"/api/v4/projects/1/pipelines":     singlePipeline,
				"/api/v4/projects/1/pipelines/100": map[string]any{"id": float64(100), "status": "success"},
				"/api/v4/projects/1/languages":     map[string]any{"Go": 100.0},
				"/api/v4/projects/1/access_tokens": []map[string]any{},
			}),
			typesToSync: map[string]source.MappingExtras{
				projectResource:  nil,
				pipelineResource: nil,
			},
			expectedDataCount: 2,
		},
		"unknown type is no-op": {
			handler:           paginatedHandler(t, map[string]any{}),
			typesToSync:       map[string]source.MappingExtras{"unknown": nil},
			expectedDataCount: 0,
		},
		"already running returns early": {
			handler:           paginatedHandler(t, map[string]any{}),
			typesToSync:       map[string]source.MappingExtras{projectResource: nil},
			lockBeforeRun:     true,
			expectedDataCount: 0,
		},
		"sync group access tokens": {
			handler: paginatedHandler(t, map[string]any{
				"/api/v4/groups":                  []map[string]any{{"id": float64(10), "name": "my-group"}},
				"/api/v4/groups/10/access_tokens": []map[string]any{{"id": float64(1), "name": "token-a"}, {"id": float64(2), "name": "token-b"}},
			}),
			typesToSync: map[string]source.MappingExtras{
				accessTokenResource: nil,
			},
			expectedDataCount: 2,
			checkData: func(t *testing.T, data []source.Data) {
				t.Helper()
				for _, d := range data {
					assert.Equal(t, accessTokenResource, d.Type)
					assert.Equal(t, source.DataOperationUpsert, d.Operation)
				}
			},
		},
		"sync projects emits project access tokens": {
			handler: paginatedHandler(t, map[string]any{
				"/api/v4/projects":                 singleProject,
				"/api/v4/projects/1/languages":     map[string]any{"Go": 100.0},
				"/api/v4/projects/1/access_tokens": []map[string]any{{"id": float64(10), "name": "tok-a"}, {"id": float64(11), "name": "tok-b"}},
				"/api/v4/groups":                   []map[string]any{},
			}),
			typesToSync: map[string]source.MappingExtras{
				projectResource:     nil,
				accessTokenResource: nil,
			},
			expectedDataCount: 3, // 1 project + 2 access tokens
			checkData: func(t *testing.T, data []source.Data) {
				t.Helper()
				types := make(map[string]int)
				for _, d := range data {
					types[d.Type]++
					assert.Equal(t, source.DataOperationUpsert, d.Operation)
				}
				assert.Equal(t, 1, types[projectResource])
				assert.Equal(t, 2, types[accessTokenResource])

				var tokenData []source.Data
				for _, d := range data {
					if d.Type == accessTokenResource {
						tokenData = append(tokenData, d)
					}
				}
				for _, d := range tokenData {
					assert.Contains(t, d.Values, "project")
					assert.Contains(t, d.Values, "token")
					innerProject, _ := d.Values["project"].(map[string]any)
					assert.Equal(t, "my-project", innerProject["name"])
				}
			},
		},
		"sync projects access tokens API error": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v4/projects":
					w.Header().Set("x-total-pages", "1")
					jsonResponse(t, w, singleProject)
				case "/api/v4/projects/1/languages":
					jsonResponse(t, w, map[string]any{"Go": 100.0})
				case "/api/v4/projects/1/access_tokens":
					w.WriteHeader(http.StatusInternalServerError)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			},
			typesToSync: map[string]source.MappingExtras{
				projectResource:     nil,
				accessTokenResource: nil,
			},
			expectErr: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()

			s := &Source{
				c: newTestGitLabClient(t, srv),
			}

			if tc.lockBeforeRun {
				s.syncLock.Lock()
				defer s.syncLock.Unlock()
			}

			results := make(chan source.Data, 10)
			err := s.StartSyncProcess(t.Context(), tc.typesToSync, results)

			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			close(results)

			var received []source.Data
			for d := range results {
				received = append(received, d)
			}

			assert.Len(t, received, tc.expectedDataCount)

			if tc.checkData != nil && len(received) > 0 {
				tc.checkData(t, received)
			}
		})
	}
}

// fakeAnswer is the answer of the fake GitLab API to one route.
type fakeAnswer struct {
	body       any
	totalPages int
}

// fakeGitLabRoutes is a GitLab API with three pages of projects: project 1 on the first page has
// one access token and two pipelines, projects 2 and 3 on the next pages have none. Group 10 has
// one access token.
func fakeGitLabRoutes() map[string]fakeAnswer {
	return map[string]fakeAnswer{
		"/api/v4/projects?page=1":          {body: []map[string]any{{"id": float64(1), "name": "alpha"}}, totalPages: 3},
		"/api/v4/projects?page=2":          {body: []map[string]any{{"id": float64(2), "name": "bravo"}}, totalPages: 3},
		"/api/v4/projects?page=3":          {body: []map[string]any{{"id": float64(3), "name": "charlie"}}, totalPages: 3},
		"/api/v4/projects/1/languages":     {body: map[string]any{"Go": 100.0}},
		"/api/v4/projects/2/languages":     {body: map[string]any{"Shell": 100.0}},
		"/api/v4/projects/3/languages":     {body: map[string]any{"Python": 100.0}},
		"/api/v4/projects/1/access_tokens": {body: []map[string]any{{"id": float64(101), "name": "alpha-token"}}, totalPages: 1},
		"/api/v4/projects/2/access_tokens": {body: []map[string]any{}, totalPages: 1},
		"/api/v4/projects/3/access_tokens": {body: []map[string]any{}, totalPages: 1},
		"/api/v4/projects/1/pipelines":     {body: []map[string]any{{"id": float64(11)}, {"id": float64(12)}}, totalPages: 1},
		"/api/v4/projects/2/pipelines":     {body: []map[string]any{}, totalPages: 1},
		"/api/v4/projects/3/pipelines":     {body: []map[string]any{}, totalPages: 1},
		"/api/v4/projects/1/pipelines/11":  {body: map[string]any{"id": float64(11), "status": "success"}},
		"/api/v4/projects/1/pipelines/12":  {body: map[string]any{"id": float64(12), "status": "failed"}},
		"/api/v4/groups?page=1":            {body: []map[string]any{{"id": float64(10), "name": "my-group"}}, totalPages: 1},
		"/api/v4/groups/10/access_tokens":  {body: []map[string]any{{"id": float64(201), "name": "group-token"}}, totalPages: 1},
	}
}

// fakeGitLabHandler answers from routes, looked up by path and page, then by path alone. A key
// in statuses answers with that status and no body instead.
func fakeGitLabHandler(t *testing.T, routes map[string]fakeAnswer, statuses map[string]int) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		keys := []string{r.URL.Path}
		if page := r.URL.Query().Get("page"); page != "" {
			keys = []string{r.URL.Path + "?page=" + page, r.URL.Path}
		}
		for _, key := range keys {
			if status, ok := statuses[key]; ok {
				w.WriteHeader(status)
				return
			}
			if answer, ok := routes[key]; ok {
				if answer.totalPages > 0 {
					w.Header().Set("x-total-pages", strconv.Itoa(answer.totalPages))
				}
				jsonResponse(t, w, answer.body)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}
}

// itemKeys returns "type/id" for every item; access tokens are "accesstoken/<owner> <id>/<id>".
func itemKeys(t *testing.T, items []source.Data) []string {
	t.Helper()

	idOf := func(value any) string {
		id, err := getIDFromItem(value.(map[string]any))
		require.NoError(t, err)
		return id
	}

	keys := make([]string, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case projectResource:
			keys = append(keys, "project/"+idOf(item.Values[projectResource]))
		case pipelineResource:
			keys = append(keys, "pipeline/"+idOf(item.Values["pipeline"]))
		case accessTokenResource:
			owner := "project "
			ownerItem, ok := item.Values[projectResource]
			if !ok {
				owner, ownerItem = "group ", item.Values["group"]
			}
			owner += idOf(ownerItem)
			keys = append(keys, "accesstoken/"+owner+"/"+idOf(item.Values["token"]))
		default:
			t.Fatalf("unexpected item type %q", item.Type)
		}
	}
	return keys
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

var allSyncTypes = map[string]source.MappingExtras{
	projectResource:     {},
	pipelineResource:    {},
	accessTokenResource: {},
}

func TestStartSyncProcessFailedParts(t *testing.T) {
	t.Parallel()

	allItems := []string{
		"project/1", "accesstoken/project 1/101", "pipeline/11", "pipeline/12",
		"project/2", "project/3",
		"accesstoken/group 10/201",
	}
	without := func(removed ...string) []string {
		return slices.DeleteFunc(slices.Clone(allItems), func(key string) bool { return slices.Contains(removed, key) })
	}

	testCases := map[string]struct {
		statuses          map[string]int
		bodies            map[string]any
		expectedItems     []string
		expectedLanguages map[string]any
		expectedErrs      []string
		expectedLogs      []string
	}{
		"no failure": {
			expectedItems:     allItems,
			expectedLanguages: map[string]any{"Go": 100.0},
		},
		"an empty languages answer is a project without languages, not a failure": {
			bodies:            map[string]any{"/api/v4/projects/1/languages": map[string]any{}},
			expectedItems:     allItems,
			expectedLanguages: map[string]any{},
		},
		"a failed languages call sends the project without languages and syncs its tokens and pipelines": {
			statuses:          map[string]int{"/api/v4/projects/1/languages": http.StatusInternalServerError},
			expectedItems:     allItems,
			expectedLanguages: map[string]any{},
			expectedErrs:      []string{"languages of project 1: GitLab API returned status 500"},
			expectedLogs:      []string{"error fetching project languages, sending the project without languages"},
		},
		"a failed projects page is skipped and the next page is read": {
			statuses:          map[string]int{"/api/v4/projects?page=2": http.StatusInternalServerError},
			expectedItems:     without("project/2"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedErrs:      []string{"projects: page 2: GitLab API returned status 500"},
			expectedLogs:      []string{"error listing projects, skipping the page"},
		},
		"a failed project access tokens page skips those tokens only": {
			statuses:          map[string]int{"/api/v4/projects/1/access_tokens": http.StatusInternalServerError},
			expectedItems:     without("accesstoken/project 1/101"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedErrs:      []string{"access tokens of project 1: page 1"},
			expectedLogs:      []string{"error listing project access tokens, skipping the page"},
		},
		"project access tokens without permission are skipped and are not a failure": {
			statuses:          map[string]int{"/api/v4/projects/1/access_tokens": http.StatusForbidden},
			expectedItems:     without("accesstoken/project 1/101"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedLogs:      []string{"skipping project access tokens: insufficient permissions"},
		},
		"a failed pipelines page skips those pipelines only": {
			statuses:          map[string]int{"/api/v4/projects/1/pipelines": http.StatusInternalServerError},
			expectedItems:     without("pipeline/11", "pipeline/12"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedErrs:      []string{"pipelines of project 1: page 1"},
			expectedLogs:      []string{"error listing project pipelines, skipping the page"},
		},
		"a failed pipeline is skipped and the next one is read": {
			statuses:          map[string]int{"/api/v4/projects/1/pipelines/11": http.StatusInternalServerError},
			expectedItems:     without("pipeline/11"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedErrs:      []string{"pipeline 11 of project 1: GitLab API returned status 500"},
			expectedLogs:      []string{"error fetching pipeline, skipping it"},
		},
		"a failed groups page does not stop the project walk": {
			statuses:          map[string]int{"/api/v4/groups?page=1": http.StatusInternalServerError},
			expectedItems:     without("accesstoken/group 10/201"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedErrs:      []string{"groups: page 1"},
			expectedLogs:      []string{"error listing groups, skipping the page"},
		},
		"a failed group access tokens page skips those tokens only": {
			statuses:          map[string]int{"/api/v4/groups/10/access_tokens": http.StatusInternalServerError},
			expectedItems:     without("accesstoken/group 10/201"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedErrs:      []string{"access tokens of group 10: page 1"},
			expectedLogs:      []string{"error listing group access tokens, skipping the page"},
		},
		"every failure is reported": {
			statuses: map[string]int{
				"/api/v4/projects/2/languages": http.StatusBadGateway,
				"/api/v4/groups?page=1":        http.StatusServiceUnavailable,
			},
			expectedItems:     without("accesstoken/group 10/201"),
			expectedLanguages: map[string]any{"Go": 100.0},
			expectedErrs: []string{
				"languages of project 2: GitLab API returned status 502",
				"groups: page 1: GitLab API returned status 503",
			},
			expectedLogs: []string{
				"error fetching project languages, sending the project without languages",
				"error listing groups, skipping the page",
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			routes := fakeGitLabRoutes()
			for key, body := range test.bodies {
				answer := routes[key]
				answer.body = body
				routes[key] = answer
			}
			srv := httptest.NewServer(fakeGitLabHandler(t, routes, test.statuses))
			defer srv.Close()

			s := &Source{c: newTestGitLabClient(t, srv)}
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, allSyncTypes, results)
			close(results)

			items := make([]source.Data, 0, len(results))
			for item := range results {
				items = append(items, item)
			}
			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			require.NotEmpty(t, items)
			assert.Equal(t, test.expectedLanguages, items[0].Values["project_languages"], "languages of project 1")
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrRetrievingAssets)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			assert.Len(t, strings.Split(strings.TrimPrefix(err.Error(), ErrRetrievingAssets.Error()+": "), "\n"), len(test.expectedErrs),
				"one line per failure")
		})
	}
}

func TestStartSyncProcessReportsTimedOutCall(t *testing.T) {
	t.Parallel()

	handler := fakeGitLabHandler(t, fakeGitLabRoutes(), nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/projects/1/pipelines/11" {
			// Held until the client gives up on the request.
			<-r.Context().Done()
			return
		}
		handler(w, r)
	}))
	defer srv.Close()

	s := &Source{c: newTestGitLabClient(t, srv)}
	s.c.http.Timeout = 50 * time.Millisecond

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(t.Context(), allSyncTypes, results)
	close(results)

	require.ErrorIs(t, err, ErrRetrievingAssets, "an API that is too slow is a failure, not a cancellation")
	assert.ErrorContains(t, err, "pipeline 11 of project 1")

	items := make([]source.Data, 0, len(results))
	for item := range results {
		items = append(items, item)
	}
	assert.Contains(t, itemKeys(t, items), "pipeline/12", "the sync goes on after the timeout")
}

func TestStartSyncProcessCancelledBeforeStart(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(fakeGitLabHandler(t, fakeGitLabRoutes(), nil))
	defer srv.Close()

	s := &Source{c: newTestGitLabClient(t, srv)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(ctx, allSyncTypes, results)

	require.NoError(t, err, "a cancelled sync is not a failure")
	assert.Empty(t, results)
	assert.Empty(t, errorMessages(t, logs), "a call cut by the cancellation is not logged")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(fakeGitLabHandler(t, fakeGitLabRoutes(), nil))
	defer srv.Close()

	s := &Source{c: newTestGitLabClient(t, srv)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- s.StartSyncProcess(ctx, map[string]source.MappingExtras{projectResource: {}, pipelineResource: {}}, results)
	}()

	// Receiving the first pipeline proves the pipelines page was read: the next step is
	// fetching the second pipeline and sending it, and nobody reads it.
	for _, expected := range []string{projectResource, pipelineResource} {
		select {
		case data := <-results:
			require.Equal(t, expected, data.Type)
		case <-time.After(5 * time.Second):
			require.FailNow(t, "an item never arrived", expected)
		}
	}

	// The margin only lets the sync fetch the second pipeline and reach the blocked send
	// before the context is cancelled.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err, "a cancelled sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
}
