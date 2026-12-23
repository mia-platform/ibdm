// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// fixturesDir holds the P4SaMD responses, shared with the integration tests so that both run
// against the same contract.
var fixturesDir = filepath.Join("..", "..", "integration", "testdata", "upstream", "p4samd")

// regulatedMarker fills every field of the fixtures that the source must not forward.
const regulatedMarker = "REGULATED-TEXT"

const (
	cardioID  = "000000a1-0000-4000-8000-000000000000"
	glucoseID = "000000a2-0000-4000-8000-000000000000"
	versionID = "000000b1-0000-4000-8000-000000000000"

	usersRequirementID    = "00000011-0000-4000-8000-000000000000"
	systemRequirementID   = "00000012-0000-4000-8000-000000000000"
	softwareRequirementID = "00000013-0000-4000-8000-000000000000"
	riskID                = "00000021-0000-4000-8000-000000000000"
	controlMeasureID      = "00000031-0000-4000-8000-000000000000"
	linkedTestID          = "00000041-0000-4000-8000-000000000000"
	unitTestID            = "00000042-0000-4000-8000-000000000000"
	changeTestID          = "00000043-0000-4000-8000-000000000000"
	systemItemID          = "00000051-0000-4000-8000-000000000000"
	unitItemID            = "00000052-0000-4000-8000-000000000000"
	soupItemID            = "00000053-0000-4000-8000-000000000000"
	scanFindingID         = "00000061-0000-4000-8000-000000000000"
	sbomID                = "00000071-0000-4000-8000-000000000000"
	generatedDocumentID   = "00000081-0000-4000-8000-000000000000"
	designFileID          = "00000091-0000-4000-8000-000000000000"
)

// cardioPath is the API path of the product with an active version.
const cardioPath = apiPrefix + "/projects/" + cardioID

// fixtureRoute is one answer of the fake P4SaMD.
type fixtureRoute struct {
	Method         string            `yaml:"method"`
	Path           string            `yaml:"path"`
	Query          map[string]string `yaml:"query"`
	RequestHeaders map[string]string `yaml:"requestHeaders"`
	BodyContains   string            `yaml:"bodyContains"`
	Body           string            `yaml:"body"`
}

// matches reports whether the route answers r with body.
func (f fixtureRoute) matches(r *http.Request, body string) bool {
	if f.Method != r.Method || f.Path != r.URL.Path || !strings.Contains(body, f.BodyContains) {
		return false
	}
	for key, value := range f.Query {
		if r.URL.Query().Get(key) != value {
			return false
		}
	}
	for key, value := range f.RequestHeaders {
		if r.Header.Get(key) != value {
			return false
		}
	}
	return true
}

// fakeP4SaMD answers from the fixtures, after the handlers that override a path. A request nothing
// answers gets a 404 and fails the test.
type fakeP4SaMD struct {
	server    *httptest.Server
	routes    []fixtureRoute
	overrides map[string]http.HandlerFunc

	mu       sync.Mutex
	requests []string
	missed   []string
}

// newFakeP4SaMD starts a fake P4SaMD that the test cleanup stops. overrides is keyed by path.
func newFakeP4SaMD(t *testing.T, overrides map[string]http.HandlerFunc) *fakeP4SaMD {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(fixturesDir, "routes.yaml"))
	require.NoError(t, err)
	var table struct {
		Routes []fixtureRoute `yaml:"routes"`
	}
	require.NoError(t, yaml.Unmarshal(content, &table))

	fake := &fakeP4SaMD{routes: table.Routes, overrides: overrides}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(func() {
		fake.server.Close()
		require.Empty(t, fake.missed, "requests the fake P4SaMD does not answer")
	})
	return fake
}

func (f *fakeP4SaMD) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	f.mu.Unlock()

	f.mu.Lock()
	override, found := f.overrides[r.URL.Path]
	f.mu.Unlock()
	if found {
		override(w, r)
		return
	}
	for _, candidate := range f.routes {
		if candidate.matches(r, string(body)) {
			http.ServeFile(w, r, filepath.Join(fixturesDir, candidate.Body))
			return
		}
	}

	if f.serveDerived(w, r) {
		return
	}

	f.mu.Lock()
	f.missed = append(f.missed, r.Method+" "+r.URL.String())
	f.mu.Unlock()
	http.NotFound(w, r)
}

// override replaces the answer to path while the fake runs.
func (f *fakeP4SaMD) override(path string, handler http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.overrides == nil {
		f.overrides = make(map[string]http.HandlerFunc)
	}
	f.overrides[path] = handler
}

// serveDerived answers, from the fixtures of the lists, the reads of one item and of its trace
// links, which only the webhook does. It reports whether r is one of them.
func (f *fakeP4SaMD) serveDerived(w http.ResponseWriter, r *http.Request) bool {
	rows := func(files ...string) []map[string]any {
		items := make([]map[string]any, 0, len(files))
		for _, file := range files {
			var list struct {
				Data struct {
					Items []map[string]any `json:"items"`
				} `json:"data"`
			}
			content, err := os.ReadFile(filepath.Join(fixturesDir, file))
			if err != nil || json.Unmarshal(content, &list) != nil {
				panic("unreadable fixture " + file)
			}
			items = append(items, list.Data.Items...)
		}
		return items
	}
	write := func(data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}

	path, inProduct := strings.CutPrefix(r.URL.Path, cardioPath+"/")
	if !inProduct {
		return false
	}
	if path == "traceability-links" {
		itemType, id := r.URL.Query().Get("itemType"), r.URL.Query().Get("itemId")
		links := slices.DeleteFunc(rows("links-1.json", "links-2.json"), func(link map[string]any) bool {
			return (link["itemType"] != itemType || link["itemId"] != id) && (link["targetType"] != itemType || link["targetId"] != id)
		})
		write(map[string]any{"items": links, "total": len(links)})
		return true
	}

	list, id, _ := strings.Cut(path, "/")
	file, known := map[string]string{"requirements": "requirements.json", "test-cases": "test-cases.json", "software-items": "software-items.json", "risks": ""}[list]
	if !known || id == "" || strings.Contains(id, "/") {
		return false
	}
	if file != "" {
		for _, row := range rows(file) {
			if row["id"] == id {
				write(row)
				return true
			}
		}
	}
	answer(http.StatusNotFound, `{"error":{"code":"not_found"}}`)(w, r)
	return true
}

// calls counts the requests received for path.
func (f *fakeP4SaMD) calls(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	count := 0
	for _, request := range f.requests {
		if strings.HasSuffix(request, " "+path) {
			count++
		}
	}
	return count
}

// answer returns a handler that answers with status and body.
func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// testConfig returns a valid configuration for the P4SaMD at url.
func testConfig(url string) config {
	return config{
		URL:            url,
		PublicURL:      "https://p4samd.example.com",
		ClientID:       "test-client",
		ClientSecret:   "test-secret",
		TestScope:      testScopeLinked,
		HTTPTimeout:    10 * time.Second,
		MaxConcurrency: 4,
	}
}

// newTestSource returns a source for cfg that retries without waiting.
func newTestSource(cfg config) *Source {
	s := &Source{config: cfg, client: newClient(cfg)}
	s.client.retry = instantRetries(nil)
	return s
}

// instantRetries returns a retry policy that does not wait and records in waits, when it is not
// nil, how long it would have waited. The backoff has no spread.
func instantRetries(waits *[]time.Duration) retryPolicy {
	return retryPolicy{
		sleep: func(ctx context.Context, wait time.Duration) error {
			if waits != nil {
				*waits = append(*waits, wait)
			}
			return ctx.Err()
		},
		random: func() float64 { return 0.5 },
	}
}

// allTypes returns every data type of the source, as the pipeline passes them.
func allTypes() map[string]source.MappingExtras {
	return requestTypes(func(yield func(string) bool) {
		for dataType := range maps.Keys(dataTypes) {
			if !yield(dataType) {
				return
			}
		}
	})
}

// requestTypes returns the given data types as the pipeline passes them.
func requestTypes(names func(yield func(string) bool)) map[string]source.MappingExtras {
	types := make(map[string]source.MappingExtras)
	for name := range names {
		types[name] = source.MappingExtras{name: {}}
	}
	return types
}

// syncResult is what a sync emitted, logged and returned.
type syncResult struct {
	data []source.Data
	logs string
	err  error
}

// ofType returns the values emitted for dataType, in order.
func (r syncResult) ofType(dataType string) []map[string]any {
	values := make([]map[string]any, 0)
	for _, data := range r.data {
		if data.Type == dataType {
			values = append(values, data.Values)
		}
	}
	return values
}

// ids returns the id under key of everything emitted for dataType, in order.
func (r syncResult) ids(dataType, key string) []string {
	items := r.ofType(dataType)
	ids := make([]string, 0, len(items))
	for _, values := range items {
		ids = append(ids, values[key].(map[string]any)[keyID].(string))
	}
	return ids
}

// runSync runs a sync to its end and collects what it emits.
func runSync(t *testing.T, s *Source, types map[string]source.MappingExtras) syncResult {
	t.Helper()

	var logs bytes.Buffer
	log := logger.NewLogger(&logs)
	log.SetLevel(logger.TRACE)
	ctx := logger.WithContext(t.Context(), log)

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- s.StartSyncProcess(ctx, types, results)
		close(results)
	}()

	var result syncResult
	for data := range results {
		result.data = append(result.data, data)
	}
	result.err = <-done
	result.logs = logs.String()
	return result
}

// openFixture opens a P4SaMD response.
func openFixture(t *testing.T, name string) io.Reader {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(fixturesDir, name))
	require.NoError(t, err)
	return bytes.NewReader(content)
}
