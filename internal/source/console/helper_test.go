// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

var (
	testTime = time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
)

func init() {
	timeSource = func() time.Time {
		return testTime
	}
}

func signedHeaders(body []byte, secret, sigPrefix string) http.Header {
	hasher := sha256.New()
	hasher.Write(body)
	hasher.Write([]byte(secret))
	sig := sigPrefix + hex.EncodeToString(hasher.Sum(nil))
	h := http.Header{}
	h.Add(authHeaderName, sig)
	return h
}

// syncItems runs StartSyncProcess on an unbuffered channel drained by a
// collecting goroutine, and returns the items it received and the error.
func syncItems(ctx context.Context, t *testing.T, s *Source, typesToSync map[string]source.MappingExtras) ([]source.Data, error) {
	t.Helper()

	results := make(chan source.Data)
	collected := make(chan []source.Data)
	go func() {
		var items []source.Data
		for data := range results {
			items = append(items, data)
		}
		collected <- items
	}()

	err := s.StartSyncProcess(ctx, typesToSync, results)
	close(results)
	return <-collected, err
}

// newSyncTestSource starts a fake Console API serving handler and returns a
// Source pointed at it.
func newSyncTestSource(t *testing.T, handler http.Handler) *Source {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	s, err := NewSource(noneConfig(t, server.URL))
	require.NoError(t, err)
	return s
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

// capturedLogs collects the JSON log records written through a logger.
type capturedLogs struct {
	out *lockedBuffer
}

// withCapturedLogs returns ctx carrying a trace-level logger whose records are
// collected by the returned capturedLogs.
func withCapturedLogs(ctx context.Context) (context.Context, *capturedLogs) {
	out := &lockedBuffer{}
	log := logger.NewLogger(out)
	log.SetLevel(logger.TRACE)
	return logger.WithContext(ctx, log), &capturedLogs{out: out}
}

// records returns the log records at level.
func (c *capturedLogs) records(t *testing.T, level string) []map[string]any {
	t.Helper()

	var records []map[string]any
	scanner := bufio.NewScanner(bytes.NewBufferString(c.out.String()))
	for scanner.Scan() {
		var record map[string]any
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &record))
		if record["@level"] == level {
			records = append(records, record)
		}
	}
	require.NoError(t, scanner.Err())
	return records
}

// itemNames returns "type/name" for every item, where name is the name of the
// service, custom resource or revision, or the _id of the project.
func itemNames(t *testing.T, items []source.Data) []string {
	t.Helper()

	names := make([]string, 0, len(items))
	for _, item := range items {
		var name any
		switch item.Type {
		case projectResource:
			name = item.Values[projectResource].(map[string]any)["_id"]
		case revisionResource:
			name = item.Values[revisionResource].(map[string]any)["name"]
		case serviceResource:
			name = item.Values["service"].(map[string]any)["name"]
		case customResourceResource:
			name = item.Values["customResource"].(map[string]any)["name"]
		default:
			t.Fatalf("unexpected item type %q", item.Type)
		}
		names = append(names, item.Type+"/"+name.(string))
	}
	return names
}

var allProjectWalkTypes = map[string]source.MappingExtras{
	projectResource:        {},
	revisionResource:       {},
	serviceResource:        {},
	customResourceResource: {},
}
