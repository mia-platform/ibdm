// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartSyncProcess(t *testing.T) {
	t.Parallel()

	sampleRepos := []map[string]any{
		{"name": "maven-central", "format": "maven2", "type": "proxy", "url": "https://nexus.example.com/repository/maven-central", "attributes": map[string]any{}},
		{"name": "docker-hosted", "format": "docker", "type": "hosted", "url": "https://nexus.example.com/repository/docker-hosted", "attributes": map[string]any{}},
	}

	sampleComponents := componentsPageResponse{
		Items: []map[string]any{
			{
				"id":         "comp1",
				"repository": "docker-hosted",
				"format":     "docker",
				"name":       "my-image",
				"version":    "1.0.0",
				"assets": []any{
					map[string]any{
						"downloadUrl": "https://nexus.example.com/repository/docker-hosted/v2/my-image/manifests/1.0.0",
						"path":        "v2/my-image/manifests/1.0.0",
						"id":          "asset1",
						"repository":  "docker-hosted",
						"format":      "docker",
						"checksum":    map[string]any{"sha1": "abc123", "sha256": "def456"},
						"contentType": "application/vnd.docker.distribution.manifest.v2+json",
						"fileSize":    float64(1234),
					},
					map[string]any{
						"downloadUrl": "https://nexus.example.com/repository/docker-hosted/v2/my-image/blobs/sha256:abc",
						"path":        "v2/my-image/blobs/sha256:abc",
						"id":          "asset2",
						"repository":  "docker-hosted",
						"format":      "docker",
						"checksum":    map[string]any{"sha1": "xyz789", "sha256": "uvw012"},
						"contentType": "application/vnd.docker.distribution.layer.v1.tar+gzip",
						"fileSize":    float64(654321),
					},
				},
				"tags": []any{},
			},
		},
		ContinuationToken: nil,
	}

	standardMux := func() *http.ServeMux {
		mux := http.NewServeMux()
		mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(sampleRepos)
		})
		mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			repo := r.URL.Query().Get("repository")
			if repo == "docker-hosted" {
				_ = json.NewEncoder(w).Encode(sampleComponents)
			} else {
				_ = json.NewEncoder(w).Encode(componentsPageResponse{Items: []map[string]any{}, ContinuationToken: nil})
			}
		})
		return mux
	}

	testCases := map[string]struct {
		handler            http.Handler
		specificRepository string
		typesToSync        map[string]source.MappingExtras
		expectedDataCount  int
		validateData       func(t *testing.T, data []source.Data)
	}{
		"sync docker images from all repos": {
			handler:     standardMux(),
			typesToSync: map[string]source.MappingExtras{dockerImageType: {}},
			// docker-hosted: 1 dockerImageType (1 component with 2 assets); maven-central: 0 (non-docker skipped)
			expectedDataCount: 1,
			validateData: func(t *testing.T, data []source.Data) {
				t.Helper()
				d := data[0]
				assert.Equal(t, dockerImageType, d.Type)
				assert.Equal(t, source.DataOperationUpsert, d.Operation)
				assert.Equal(t, testTime, d.Time)
				assert.NotEmpty(t, d.Values["host"])
				assert.Equal(t, "my-image", d.Values["name"])
				assert.Equal(t, "1.0.0", d.Values["version"])
				asserts, ok := d.Values["assets"].([]map[string]any)
				require.True(t, ok, "assets must be []map[string]any")
				assert.Len(t, asserts, 2)
				assert.Nil(t, d.Values["asset"])
			},
		},
		"sync with specific repository": {
			handler: func() http.Handler {
				mux := http.NewServeMux()
				mux.HandleFunc("/service/rest/v1/repositories/docker-hosted", func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(sampleRepos[1])
				})
				mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, r *http.Request) {
					require.Equal(t, "docker-hosted", r.URL.Query().Get("repository"))
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(sampleComponents)
				})
				// List all repos should NOT be called.
				mux.HandleFunc("/service/rest/v1/repositories", func(_ http.ResponseWriter, _ *http.Request) {
					t.Fatal("list all repositories should not be called when specific repo is set")
				})
				return mux
			}(),
			specificRepository: "docker-hosted",
			typesToSync:        map[string]source.MappingExtras{dockerImageType: {}},
			// 1 dockerImageType (1 component with 2 assets)
			expectedDataCount: 1,
			validateData: func(t *testing.T, data []source.Data) {
				t.Helper()
				d := data[0]
				assert.Equal(t, dockerImageType, d.Type)
				assert.NotEmpty(t, d.Values["host"])
				asserts, ok := d.Values["assets"].([]map[string]any)
				require.True(t, ok, "assets must be []map[string]any")
				assert.Len(t, asserts, 2)
			},
		},
		"unknown type is skipped": {
			handler:           standardMux(),
			typesToSync:       map[string]source.MappingExtras{"unknown-type": {}},
			expectedDataCount: 0,
		},
		"empty typesToSync": {
			handler: func() http.Handler {
				return http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
					t.Fatal("no API calls should be made when typesToSync is empty")
				})
			}(),
			typesToSync:       map[string]source.MappingExtras{},
			expectedDataCount: 0,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestSource(t, tc.handler, tc.specificRepository)

			ch := make(chan source.Data, 100)
			var data []source.Data

			done := make(chan struct{})
			go func() {
				defer close(done)
				data = collectData(t, ch)
			}()

			err := s.StartSyncProcess(t.Context(), tc.typesToSync, ch)
			close(ch)
			<-done

			require.NoError(t, err)
			assert.Len(t, data, tc.expectedDataCount)
			if tc.validateData != nil {
				tc.validateData(t, data)
			}
		})
	}
}

func TestFanOut(t *testing.T) {
	t.Parallel()

	componentWith3Assets := componentsPageResponse{
		Items: []map[string]any{
			{
				"id":         "comp1",
				"repository": "docker-hosted",
				"format":     "docker",
				"name":       "my-image",
				"version":    "2.0.0",
				"assets": []any{
					map[string]any{"id": "a1", "path": "v2/my-image/manifests/2.0.0", "checksum": map[string]any{"sha256": "hash1"}},
					map[string]any{"id": "a2", "path": "v2/my-image/blobs/sha256:aaa", "checksum": map[string]any{"sha256": "hash2"}},
					map[string]any{"id": "a3", "path": "v2/my-image/blobs/sha256:bbb", "checksum": map[string]any{"sha256": "hash3"}},
				},
				"tags": []any{},
			},
		},
		ContinuationToken: nil,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"name": "docker-hosted", "format": "docker", "type": "hosted"},
		})
	})
	mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(componentWith3Assets)
	})

	s := newTestSource(t, mux, "")
	ch := make(chan source.Data, 100)
	var data []source.Data

	done := make(chan struct{})
	go func() {
		defer close(done)
		data = collectData(t, ch)
	}()

	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, ch)
	close(ch)
	<-done

	require.NoError(t, err)
	// 1 dockerImageType (1 component with 3 assets)
	require.Len(t, data, 1)

	d := data[0]
	assert.Equal(t, dockerImageType, d.Type)
	assert.Equal(t, "my-image", d.Values["name"])
	assert.Equal(t, "2.0.0", d.Values["version"])
	assert.Equal(t, "docker", d.Values["format"])
	assert.Equal(t, s.config.URLHost, d.Values["host"])
	assert.Nil(t, d.Values["asset"], "singular asset key must not be present")

	assets, ok := d.Values["assets"].([]map[string]any)
	require.True(t, ok, "assets must be []map[string]any")
	require.Len(t, assets, 3)

	expectedAssets := []struct{ id, path string }{
		{"a1", "v2/my-image/manifests/2.0.0"},
		{"a2", "v2/my-image/blobs/sha256:aaa"},
		{"a3", "v2/my-image/blobs/sha256:bbb"},
	}
	for i, expected := range expectedAssets {
		assert.Equal(t, expected.id, assets[i]["id"])
		assert.Equal(t, expected.path, assets[i]["path"])
	}
}

func TestZeroAssetsSkipped(t *testing.T) {
	t.Parallel()

	componentWithNoAssets := componentsPageResponse{
		Items: []map[string]any{
			{
				"id":         "comp1",
				"repository": "docker-hosted",
				"format":     "docker",
				"name":       "empty-image",
				"version":    "1.0.0",
				"assets":     []any{},
				"tags":       []any{},
			},
		},
		ContinuationToken: nil,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"name": "docker-hosted", "format": "docker", "type": "hosted"},
		})
	})
	mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(componentWithNoAssets)
	})

	s := newTestSource(t, mux, "")
	ch := make(chan source.Data, 100)
	var data []source.Data

	done := make(chan struct{})
	go func() {
		defer close(done)
		data = collectData(t, ch)
	}()

	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, ch)
	close(ch)
	<-done

	require.NoError(t, err)
	assert.Empty(t, data)
}

func TestConcurrencyGuard(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("no API calls should be made when the sync lock is already held")
	})

	s := newTestSource(t, mux, "")

	// Simulate an in-flight sync by holding the lock.
	s.syncLock.Lock()

	ch := make(chan source.Data, 100)
	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, ch)
	close(ch)

	assert.NoError(t, err)
	assert.Empty(t, collectData(t, ch))

	s.syncLock.Unlock()
}

func TestContextCancellationInSync(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"name": "docker-hosted", "format": "docker", "type": "hosted"},
		})
	})
	mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		token := "next"
		_ = json.NewEncoder(w).Encode(componentsPageResponse{
			Items: []map[string]any{
				{
					"id": "comp1", "repository": "docker-hosted", "format": "docker",
					"name": "my-image", "version": "1.0",
					"assets": []any{map[string]any{"id": "a1", "path": "v2/my-image/manifests/1.0"}},
					"tags":   []any{},
				},
			},
			ContinuationToken: &token,
		})
	})

	s := newTestSource(t, mux, "")
	ctx, cancel := context.WithCancel(t.Context())

	ch := make(chan source.Data, 100)
	done := make(chan error, 1)
	go func() {
		done <- s.StartSyncProcess(ctx, map[string]source.MappingExtras{dockerImageType: {}}, ch)
		close(ch)
	}()

	// Read one item then cancel.
	<-ch
	cancel()

	err := <-done
	assert.NoError(t, err)
}

func TestHandleErr(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		err       error
		expectNil bool
		expectIs  error
	}{
		"nil error": {
			err:       nil,
			expectNil: true,
		},
		"context canceled": {
			err:       context.Canceled,
			expectNil: true,
		},
		"regular error": {
			err:      errors.New("something failed"),
			expectIs: ErrNexusSource,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			result := handleErr(tc.err)
			if tc.expectNil {
				assert.NoError(t, result)
				return
			}
			require.Error(t, result)
			assert.ErrorIs(t, result, tc.expectIs)
		})
	}
}

func TestComponentWrapper(t *testing.T) {
	t.Parallel()

	component := map[string]any{
		"id":         "comp-id",
		"repository": "maven-central",
		"format":     "maven2",
		"group":      "org.example",
		"name":       "mylib",
		"version":    "2.0.0",
		"tags":       []any{"stable"},
	}

	assets := []map[string]any{
		{
			"id":          "a1",
			"path":        "org/example/mylib/2.0.0/mylib-2.0.0.jar",
			"downloadUrl": "https://nexus.example.com/repo/mylib-2.0.0.jar",
			"checksum":    map[string]any{"sha256": "abc"},
		},
		{
			"id":   "a2",
			"path": "org/example/mylib/2.0.0/mylib-2.0.0.jar.sha256",
		},
	}

	result := componentWrapper(component, assets, "nexus.example.com")

	assert.Equal(t, "nexus.example.com", result["host"])
	assert.Equal(t, "comp-id", result["id"])
	assert.Equal(t, "maven-central", result["repository"])
	assert.Equal(t, "maven2", result["format"])
	assert.Equal(t, "org.example", result["group"])
	assert.Equal(t, "mylib", result["name"])
	assert.Equal(t, "2.0.0", result["version"])
	assert.Equal(t, []any{"stable"}, result["tags"])
	assert.Equal(t, assets, result["assets"])
	assert.Nil(t, result["asset"], "singular asset key must not be present")
}

// failingRepositoriesHandler lists names as docker repositories and answers
// each components request with one docker component named after the
// repository, or with 500 for the repositories in failing.
func failingRepositoriesHandler(t *testing.T, names []string, failing ...string) http.Handler {
	t.Helper()

	repos := make([]map[string]any, 0, len(names))
	for _, name := range names {
		repos = append(repos, map[string]any{"name": name, "format": "docker", "type": "hosted"})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(repos))
	})
	mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, r *http.Request) {
		repo := r.URL.Query().Get("repository")
		if slices.Contains(failing, repo) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(dockerComponentPage(repo)))
	})
	return mux
}

// dockerComponentPage returns a last components page with one docker component
// of repo, named after it.
func dockerComponentPage(repo string) componentsPageResponse {
	return componentsPageResponse{
		Items: []map[string]any{
			{
				"id": repo + "-image", "repository": repo, "format": "docker",
				"name": repo + "-image", "version": "1.0.0",
				"assets": []any{map[string]any{"id": repo + "-asset", "path": "v2/" + repo + "-image/manifests/1.0.0"}},
			},
		},
	}
}

// imageRepositories returns the repository of every emitted item, in order.
func imageRepositories(data []source.Data) []string {
	repos := make([]string, 0, len(data))
	for _, d := range data {
		repos = append(repos, d.Values["repository"].(string))
	}
	return repos
}

func TestStartSyncProcessFailedRepositories(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		failing       []string
		expectedRepos []string
		expectedErrs  []string
	}{
		"no failure": {
			expectedRepos: []string{"alpha", "bravo", "charlie"},
		},
		"the first repository fails and the others are synced": {
			failing:       []string{"alpha"},
			expectedRepos: []string{"bravo", "charlie"},
			expectedErrs:  []string{"repository alpha"},
		},
		"every failure is reported": {
			failing:       []string{"alpha", "charlie"},
			expectedRepos: []string{"bravo"},
			expectedErrs:  []string{"repository alpha", "repository charlie"},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newTestSource(t, failingRepositoriesHandler(t, []string{"alpha", "bravo", "charlie"}, test.failing...), "")

			ch := make(chan source.Data, 10)
			err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, ch)
			close(ch)
			assert.Equal(t, test.expectedRepos, imageRepositories(collectData(t, ch)))

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrNexusSource)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			assert.NotContains(t, err.Error(), "repository bravo")
		})
	}
}

func TestStartSyncProcessFailedPageEndsRepository(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode([]map[string]any{
			{"name": "alpha", "format": "docker", "type": "hosted"},
			{"name": "bravo", "format": "docker", "type": "hosted"},
		}))
	})
	mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		repo := query.Get("repository")
		if repo == "alpha" && query.Get("continuationToken") != "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		page := dockerComponentPage(repo)
		if repo == "alpha" {
			token := "alpha-page-2"
			page.ContinuationToken = &token
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(page))
	})

	s := newTestSource(t, mux, "")
	ch := make(chan source.Data, 10)
	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, ch)
	close(ch)

	require.ErrorIs(t, err, ErrNexusSource)
	assert.ErrorContains(t, err, "repository alpha")
	assert.Equal(t, []string{"alpha", "bravo"}, imageRepositories(collectData(t, ch)),
		"the page read before the failure is kept and the next repository is synced")
}

func TestStartSyncProcessReportsTimedOutRepository(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode([]map[string]any{
			{"name": "slow", "format": "docker", "type": "hosted"},
			{"name": "fast", "format": "docker", "type": "hosted"},
		}))
	})
	mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, r *http.Request) {
		repo := r.URL.Query().Get("repository")
		if repo == "slow" {
			// Held until the client gives up on the request.
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(dockerComponentPage(repo)))
	})

	s := newTestSource(t, mux, "")
	s.client.httpClient.Timeout = 50 * time.Millisecond

	ch := make(chan source.Data, 10)
	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, ch)
	close(ch)

	require.ErrorIs(t, err, ErrNexusSource, "an API that is too slow is a failure, not a cancellation")
	assert.ErrorContains(t, err, "repository slow")
	assert.Equal(t, []string{"fast"}, imageRepositories(collectData(t, ch)), "the sync goes on after the timeout")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	page := dockerComponentPage("alpha")
	second := dockerComponentPage("alpha").Items[0]
	second["version"] = "2.0.0"
	page.Items = append(page.Items, second)

	mux := http.NewServeMux()
	mux.HandleFunc("/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode([]map[string]any{
			{"name": "alpha", "format": "docker", "type": "hosted"},
		}))
	})
	mux.HandleFunc("/service/rest/v1/components", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(page))
	})

	s := newTestSource(t, mux, "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ch := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- s.StartSyncProcess(ctx, map[string]source.MappingExtras{dockerImageType: {}}, ch)
	}()

	// Receiving the first image proves the page was read: the next step is
	// sending the second image of the same page, which nobody reads.
	select {
	case data := <-ch:
		assert.Equal(t, "1.0.0", data.Values["version"])
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the first image never arrived")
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
