// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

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
