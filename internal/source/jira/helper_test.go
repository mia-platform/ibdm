// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
)

const (
	testToken        = "my-token"
	testEmail        = "jira-reader@example.com"
	testCloudID      = "11111111-2222-3333-4444-555555555555"
	testCloudSiteURL = "https://example.atlassian.net"
	testAPIRoot      = "/rest/api/2"
	testJQL          = "project = PROJ AND summary ~ \"my secret words\""
	testPageSize     = 2

	testProjectKey = "PROJ"
	testOtherKey   = "OPS"
)

// testFixedTime is the time of the fake clock of the retry policy and of the emissions.
var testFixedTime = time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC)

func init() {
	timeSource = func() time.Time { return testFixedTime }
}

// fakeResponse is the canned response of a fake Jira route.
type fakeResponse struct {
	status  int
	body    string
	headers map[string]string
}

// fakeRequest is a request received by the fake Jira.
type fakeRequest struct {
	method string
	path   string
	query  url.Values
	header http.Header
	body   string
}

// fakeJira serves canned responses keyed by method, path and, optionally, the encoded query. A
// route with several responses serves them in order, then repeats the last one. A validation
// of queries with no route of its own is answered query by query: with the body of the route
// of queryOutcomeRoute when there is one, as valid otherwise. Requests without
// the test credentials, sent with HTTP basic or as a bearer token, are refused with 401. Every authenticated request is recorded, and
// so is the peak number of requests in flight at once. When hold is set, every request waits
// until it is closed.
type fakeJira struct {
	mu       sync.Mutex
	routes   map[string][]fakeResponse
	served   map[string]int
	requests []fakeRequest
	inFlight int
	peak     int
	hold     chan struct{}
}

func newFakeJira(routes map[string][]fakeResponse) *fakeJira {
	return &fakeJira{routes: routes, served: make(map[string]int)}
}

// getRoute returns the key of the route of a GET request for path, relative to the API root,
// with query.
func getRoute(path string, query url.Values) string {
	key := http.MethodGet + " " + testAPIRoot + path
	if len(query) > 0 {
		key += "?" + query.Encode()
	}
	return key
}

func (f *fakeJira) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !hasTestCredentials(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errorMessages":["You are not authenticated."]}`))
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	f.mu.Lock()
	f.requests = append(f.requests, fakeRequest{method: r.Method, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone(), body: string(body)})
	f.inFlight++
	f.peak = max(f.peak, f.inFlight)
	hold := f.hold
	key := r.Method + " " + r.URL.Path + "?" + r.URL.Query().Encode()
	responses, found := f.routes[key]
	if !found {
		key = r.Method + " " + r.URL.Path
		responses, found = f.routes[key]
	}
	var response fakeResponse
	if found && len(responses) > 0 {
		response = responses[min(f.served[key], len(responses)-1)]
		f.served[key]++
	}
	if !found && r.Method == http.MethodPost && r.URL.Path == testAPIRoot+jqlParsePath {
		response, found = f.parseAnswer(body), true
	}
	if !found && r.Method == http.MethodGet && r.URL.Path == testAPIRoot+projectSearchPath {
		response, found = f.projectSearchAnswer(r.URL.Query()), true
	}
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()

	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}

	if !found {
		http.NotFound(w, r)
		return
	}

	for key, value := range response.headers {
		w.Header().Set(key, value)
	}
	w.Header().Set("Content-Type", "application/json")
	status := response.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(response.body))
}

// queryOutcomeRoute returns the key of the route giving the outcome of jql in a validation: its
// body is the outcome without the query, such as {"errors":["..."]}.
func queryOutcomeRoute(jql string) string {
	return "PARSE " + jql
}

// parseAnswer answers the validation of the queries of body, a jql/parse request: each query
// takes the outcome of its route, and is valid when it has none. It must be called with f.mu
// held.
func (f *fakeJira) parseAnswer(body []byte) fakeResponse {
	var request struct {
		Queries []string `json:"queries"`
	}
	if err := json.Unmarshal(body, &request); err != nil || len(request.Queries) == 0 {
		return fakeResponse{status: http.StatusBadRequest, body: `{"errorMessages":["The request is malformed."]}`}
	}

	outcomes := make([]map[string]any, 0, len(request.Queries))
	for _, query := range request.Queries {
		outcome := map[string]any{"structure": map[string]any{}}
		if responses, found := f.routes[queryOutcomeRoute(query)]; found && len(responses) > 0 {
			outcome = map[string]any{}
			if err := json.Unmarshal([]byte(responses[0].body), &outcome); err != nil {
				panic(err)
			}
		}
		outcome["query"] = query
		outcomes = append(outcomes, outcome)
	}
	encoded, err := json.Marshal(map[string]any{"queries": outcomes})
	if err != nil {
		panic(err)
	}
	return fakeResponse{body: string(encoded)}
}

// projectSearchAnswer answers a project search with no route of its own: the only page holds,
// for every key asked for, the body of the route of the project with that key when it answers
// with success. It must be called with f.mu held.
func (f *fakeJira) projectSearchAnswer(query url.Values) fakeResponse {
	values := make([]json.RawMessage, 0, len(query["keys"]))
	for _, key := range query["keys"] {
		responses := f.routes[getRoute(projectPath+key, nil)]
		if len(responses) == 0 || (responses[0].status != 0 && responses[0].status != http.StatusOK) {
			continue
		}
		values = append(values, json.RawMessage(responses[0].body))
	}
	return fakeResponse{body: projectSearchPage(0, true, values...)}
}

// projectSearchPage returns a page of a project search starting at startAt holding projects, the
// last page when last is set.
func projectSearchPage(startAt int, last bool, projects ...json.RawMessage) string {
	encoded, err := json.Marshal(map[string]any{
		"startAt": startAt, "maxResults": projectSearchBatchSize, "total": len(projects), "isLast": last, "values": projects,
	})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// parsedQueries returns the queries of every validation request received, one list per request.
func (f *fakeJira) parsedQueries(t *testing.T) [][]string {
	t.Helper()

	var batches [][]string
	for _, request := range f.recorded() {
		if request.method != http.MethodPost || request.path != testAPIRoot+jqlParsePath {
			continue
		}
		var body struct {
			Queries []string `json:"queries"`
		}
		require.NoError(t, json.Unmarshal([]byte(request.body), &body))
		batches = append(batches, body.Queries)
	}
	return batches
}

// hasTestCredentials reports whether r carries testEmail and testToken with HTTP basic, or
// testToken as a bearer token.
func hasTestCredentials(r *http.Request) bool {
	if email, token, ok := r.BasicAuth(); ok {
		return email == testEmail && token == testToken
	}
	return r.Header.Get("Authorization") == "Bearer "+testToken
}

// testAuth returns the authentication with testEmail and testToken.
func testAuth() authSettings {
	return newAPITokenAuth(newCredential(testEmail), newCredential(testToken))
}

// testGatewayPrefix is the path of the test site on the gateway, before the API root.
const testGatewayPrefix = "/ex/jira/" + testCloudID

// withScopedToken is an option of newTestSource that authenticates with a scoped token through
// the gateway: the test server becomes the gateway and the site URL is testCloudSiteURL. The handler
// of the test server must strip testGatewayPrefix.
func withScopedToken(s *sourceSettings) {
	s.auth = newScopedTokenAuth(testCloudID, newCredential(testToken))
	s.gatewayURL = s.siteURL
	s.siteURL = testCloudSiteURL
}

// recorded returns the recorded requests, in order.
func (f *fakeJira) recorded() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// paths returns the paths of the recorded requests, in order.
func (f *fakeJira) paths() []string {
	requests := f.recorded()
	paths := make([]string, 0, len(requests))
	for _, request := range requests {
		paths = append(paths, request.path)
	}
	return paths
}

// currentInFlight returns the number of requests in flight.
func (f *fakeJira) currentInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inFlight
}

// peakInFlight returns the peak number of requests in flight at once.
func (f *fakeJira) peakInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peak
}

// recordingSleeper replaces the sleeper of the retry policy: it records the waits and returns at
// once, or with the context error when the context is done.
type recordingSleeper struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (s *recordingSleeper) sleep(ctx context.Context, wait time.Duration) error {
	s.mu.Lock()
	s.waits = append(s.waits, wait)
	s.mu.Unlock()
	return ctx.Err()
}

// recordedWaits returns the recorded waits, in order.
func (s *recordingSleeper) recordedWaits() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.waits)
}

// newTestSource returns a Source reading a test server serving handler, with the settings
// changed by options. Its retry policy runs on testFixedTime, records its waits in the returned
// sleeper instead of waiting, and applies no jitter.
func newTestSource(t *testing.T, handler http.Handler, options ...func(*sourceSettings)) (*Source, *recordingSleeper) {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	s := newSettings(server.URL, testAuth(), testProjectKey)
	s.httpTimeout = 5 * time.Second
	s.pageSize = testPageSize
	for _, option := range options {
		option(&s)
	}

	src, err := newSource(s)
	require.NoError(t, err)

	sleeper := &recordingSleeper{}
	src.client.retry.now = func() time.Time { return testFixedTime }
	src.client.retry.sleep = sleeper.sleep
	src.client.retry.random = func() float64 { return 0.5 }

	return src, sleeper
}

// lockedBuffer is a bytes.Buffer safe for concurrent writes.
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

// contextWithLogger returns a context of t carrying a logger at the TRACE level that writes to
// the returned buffer.
func contextWithLogger(t *testing.T) (context.Context, *lockedBuffer) {
	t.Helper()

	out := &lockedBuffer{}
	log := logger.NewLogger(out)
	log.SetLevel(logger.TRACE)
	return logger.WithContext(t.Context(), log), out
}
