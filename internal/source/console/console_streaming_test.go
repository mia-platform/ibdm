// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestSource_StartSyncProcess_streaming(t *testing.T) {
	projectsHandler := func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/backend/projects/":
			json.NewEncoder(w).Encode([]map[string]any{
				{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"},
				{"_id": "p2", "projectId": "project-2", "defaultBranch": "main"},
			})
		case "/backend/projects/p1/revisions", "/backend/projects/p2/revisions":
			json.NewEncoder(w).Encode([]map[string]any{{"name": "main"}})
		case "/backend/projects/p1/revisions/main/configuration", "/backend/projects/p2/revisions/main/configuration":
			json.NewEncoder(w).Encode(map[string]any{"services": map[string]any{}})
		default:
			return false
		}
		return true
	}

	t.Run("sends items before the walk ends", func(t *testing.T) {
		ctx := t.Context()

		secondRevisionsRequested := make(chan struct{})
		releaseSecondRevisions := make(chan struct{})
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/backend/projects/p2/revisions" {
				close(secondRevisionsRequested)
				select {
				case <-releaseSecondRevisions:
				case <-r.Context().Done():
					return
				}
			}
			if !projectsHandler(w, r) {
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)
		t.Cleanup(func() {
			select {
			case <-releaseSecondRevisions:
			default:
				close(releaseSecondRevisions)
			}
		})

		results := make(chan source.Data)
		syncErr := make(chan error, 1)
		go func() {
			syncErr <- s.StartSyncProcess(ctx, map[string]source.MappingExtras{projectResource: {}, revisionResource: {}}, results)
			close(results)
		}()

		receive := func() source.Data {
			t.Helper()
			select {
			case data := <-results:
				return data
			case <-time.After(2 * time.Second):
				t.Fatal("timeout waiting for an item")
				return source.Data{}
			}
		}

		first := receive()
		assert.Equal(t, projectResource, first.Type)
		assert.Equal(t, "p1", first.Values[projectResource].(map[string]any)["_id"])
		second := receive()
		assert.Equal(t, revisionResource, second.Type)
		assert.Equal(t, "p1", second.Values[projectResource].(map[string]any)["_id"])
		third := receive()
		assert.Equal(t, projectResource, third.Type)
		assert.Equal(t, "p2", third.Values[projectResource].(map[string]any)["_id"])

		select {
		case <-secondRevisionsRequested:
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for the revisions request of the second project")
		}
		select {
		case err := <-syncErr:
			t.Fatalf("sync ended while the revisions of the second project were still pending: %v", err)
		default:
		}

		close(releaseSecondRevisions)
		last := receive()
		assert.Equal(t, revisionResource, last.Type)
		assert.Equal(t, "p2", last.Values[projectResource].(map[string]any)["_id"])

		select {
		case err := <-syncErr:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for the sync to end")
		}
		_, open := <-results
		assert.False(t, open, "no item expected after the last revision")
	})

	t.Run("returns nil when the context is cancelled while a send is blocked", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !projectsHandler(w, r) {
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		results := make(chan source.Data)
		syncErr := make(chan error, 1)
		go func() {
			syncErr <- s.StartSyncProcess(ctx, map[string]source.MappingExtras{projectResource: {}}, results)
		}()

		// Receiving the first project proves the project list was fetched.
		// With only projects selected the walk makes no further Console call,
		// so its next step is sending the second project, which nobody reads.
		select {
		case data := <-results:
			assert.Equal(t, "p1", data.Values[projectResource].(map[string]any)["_id"])
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for the first project")
		}

		// Moving from one send to the next takes no I/O; the margin only lets
		// the walk reach the blocked send before the context is cancelled.
		time.Sleep(100 * time.Millisecond)
		cancel()

		select {
		case err := <-syncErr:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("sync did not end after the context was cancelled")
		}
	})

	t.Run("releases the sync lock when it ends", func(t *testing.T) {
		ctx := t.Context()

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !projectsHandler(w, r) {
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)
		typesToSync := map[string]source.MappingExtras{projectResource: {}}

		firstRun, err := syncItems(ctx, t, s, typesToSync)
		require.NoError(t, err)
		assert.Len(t, firstRun, 2)

		secondRun, err := syncItems(ctx, t, s, typesToSync)
		require.NoError(t, err)
		assert.Len(t, secondRun, 2)
	})

	t.Run("does nothing while another sync holds the lock", func(t *testing.T) {
		ctx := t.Context()

		var requests atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})
		s := newSyncTestSource(t, handler)

		s.syncLock.Lock()
		defer s.syncLock.Unlock()

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{projectResource: {}})
		require.NoError(t, err)
		assert.Empty(t, data)
		assert.Zero(t, requests.Load())
	})

	t.Run("does nothing when no known type is selected", func(t *testing.T) {
		ctx := t.Context()

		var requests atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})
		s := newSyncTestSource(t, handler)

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{"unknown-type": {}})
		require.NoError(t, err)
		assert.Empty(t, data)
		assert.Zero(t, requests.Load())
	})
}

func TestSource_StartSyncProcess_requestsPerSelection(t *testing.T) {
	// Three projects with two revisions each: two default to main, one has no
	// default branch.
	const projectCount = 3

	newCountingSource := func(t *testing.T) (*Source, *sync.Map) {
		t.Helper()

		var requests sync.Map
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter, _ := requests.LoadOrStore(r.URL.Path, new(atomic.Int32))
			counter.(*atomic.Int32).Add(1)

			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				json.NewEncoder(w).Encode([]map[string]any{
					{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"},
					{"_id": "p2", "projectId": "project-2", "defaultBranch": "main"},
					{"_id": "p3", "projectId": "project-3"},
				})
			case "/backend/projects/p1/revisions", "/backend/projects/p2/revisions", "/backend/projects/p3/revisions":
				json.NewEncoder(w).Encode([]map[string]any{{"name": "main"}, {"name": "feature"}})
			case "/backend/projects/p1/revisions/main/configuration", "/backend/projects/p2/revisions/main/configuration":
				json.NewEncoder(w).Encode(map[string]any{"services": map[string]any{
					"svc-1": map[string]any{"name": "svc-1", "type": "custom", "advanced": false},
					"cr-1":  map[string]any{"name": "cr-1", "type": "custom-resource"},
				}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		return newSyncTestSource(t, handler), &requests
	}

	countPaths := func(requests *sync.Map) map[string]int32 {
		counts := make(map[string]int32)
		requests.Range(func(key, value any) bool {
			counts[key.(string)] = value.(*atomic.Int32).Load()
			return true
		})
		return counts
	}

	revisionPaths := map[string]int32{
		"/backend/projects/p1/revisions": 1,
		"/backend/projects/p2/revisions": 1,
		"/backend/projects/p3/revisions": 1,
	}
	defaultBranchConfigurationPaths := map[string]int32{
		"/backend/projects/p1/revisions/main/configuration": 1,
		"/backend/projects/p2/revisions/main/configuration": 1,
	}
	merge := func(maps ...map[string]int32) map[string]int32 {
		result := map[string]int32{"/backend/projects/": 1}
		for _, m := range maps {
			for path, count := range m {
				result[path] = count
			}
		}
		return result
	}

	tests := map[string]struct {
		typesToSync      map[string]source.MappingExtras
		expectedRequests map[string]int32
		expectedItems    int
	}{
		"projects read only the project list": {
			typesToSync:      map[string]source.MappingExtras{projectResource: {}},
			expectedRequests: merge(),
			expectedItems:    projectCount,
		},
		"revisions read the revisions of every project and no configuration": {
			typesToSync:      map[string]source.MappingExtras{revisionResource: {}},
			expectedRequests: merge(revisionPaths),
			expectedItems:    projectCount * 2,
		},
		"services read only the default branch configurations": {
			typesToSync:      map[string]source.MappingExtras{serviceResource: {}},
			expectedRequests: merge(revisionPaths, defaultBranchConfigurationPaths),
			expectedItems:    2,
		},
		"custom resources read only the default branch configurations": {
			typesToSync:      map[string]source.MappingExtras{customResourceResource: {}},
			expectedRequests: merge(revisionPaths, defaultBranchConfigurationPaths),
			expectedItems:    2,
		},
		"every project walk type reads each default branch configuration once": {
			typesToSync:      allProjectWalkTypes,
			expectedRequests: merge(revisionPaths, defaultBranchConfigurationPaths),
			expectedItems:    projectCount + projectCount*2 + 2 + 2,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			s, requests := newCountingSource(t)

			data, err := syncItems(t.Context(), t, s, tc.typesToSync)
			require.NoError(t, err)
			assert.Len(t, data, tc.expectedItems)
			assert.Equal(t, tc.expectedRequests, countPaths(requests))
		})
	}
}
