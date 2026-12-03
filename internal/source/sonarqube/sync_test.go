// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sonarqube

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// collect drains results after the sync has returned.
func collect(results chan source.Data) []source.Data {
	close(results)
	data := make([]source.Data, 0, len(results))
	for d := range results {
		data = append(data, d)
	}
	return data
}

func TestStartSyncProcessAllProjects(t *testing.T) {
	t.Parallel()

	s := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		switch r.URL.Path {
		case componentsSearchPath:
			writeJSON(t, w, map[string]any{
				"paging": map[string]any{"total": 2},
				"components": []any{
					map[string]any{"key": "first", "name": "First"},
					map[string]any{"key": "broken", "name": "Broken"},
				},
			})
		case projectBranchesPath:
			writeJSON(t, w, map[string]any{"branches": []any{
				map[string]any{"name": "develop", "isMain": true, "analysisDate": "2026-09-15T10:00:00+0200"},
			}})
		case projectAnalysesPath:
			writeJSON(t, w, map[string]any{"analyses": []any{
				map[string]any{"key": "AZaAnalysis-" + query.Get("project"), "date": "2026-09-15T10:00:00+0200", "revision": testRevision, "projectVersion": "1.2.0"},
			}})
		case qualityGateStatusPath:
			assert.True(t, strings.HasPrefix(query.Get("analysisId"), "AZaAnalysis-"))
			writeJSON(t, w, map[string]any{"projectStatus": map[string]any{"status": "OK", "conditions": []any{
				map[string]any{"metricKey": "new_coverage", "comparator": "LT", "status": "OK", "actualValue": "90", "errorThreshold": "80"},
			}}})
		case qualityGateByProjectPath:
			writeJSON(t, w, map[string]any{"qualityGate": map[string]any{"name": "Sonar way"}})
		case projectLinksPath:
			writeJSON(t, w, map[string]any{"links": []any{map[string]any{"type": "scm", "url": "https://github.com/org/" + query.Get("projectKey")}}})
		case issuesSearchPath:
			assert.False(t, query.Has("branch"), "the main branch is read without naming it")
			if query.Get("components") == "broken" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			issuePage(t, w, []string{"AZa1", "AZa2"}, 2)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	results := make(chan source.Data, 10)
	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{issueType: {}, runType: {}}, results)
	require.ErrorIs(t, err, ErrSonarQubeSource, "a failed project fails the sync once every project has been read")
	assert.ErrorContains(t, err, "project broken")
	assert.NotContains(t, err.Error(), "project first")
	data := collect(results)

	// A project that fails does not cost the others: its run is written, its
	// issues are not.
	require.Len(t, data, 4)
	runs := data[0].Values
	assert.Equal(t, runType, data[0].Type)
	run := runs["run"].(map[string]any)
	assert.Equal(t, "AZaAnalysis-first", run["analysisKey"])
	assert.Equal(t, "1.2.0", run["projectVersion"])
	assert.Equal(t, 2, run["issuesRead"])
	assert.Len(t, run["qualityGateConditions"], 1)
	runAnalysis := runs["analysis"].(map[string]any)
	assert.Equal(t, "OK", runAnalysis["qualityGateStatus"])
	assert.Equal(t, "Sonar way", runAnalysis["qualityGateName"])
	// The key a webhook delivery for the same analysis of the main branch produces.
	assert.Equal(t, "first||2026-09-15T08:00:00Z", runAnalysis["runKey"])

	assert.Equal(t, runType, data[3].Type, "the broken project still has its run")
	data = data[1:3]
	analysis := data[0].Values["analysis"].(map[string]any)
	assert.Equal(t, "first", analysis["projectKey"])
	assert.Equal(t, "First", analysis["projectName"])
	assert.Equal(t, "develop", analysis["branch"])
	assert.Equal(t, true, analysis["isMainBranch"])
	assert.Equal(t, "2026-09-15T08:00:00Z", analysis["analysedAt"])
	assert.Equal(t, s.config.URL, analysis["serverUrl"])

	derived := data[0].Values["derived"].(map[string]any)
	assert.Equal(t, "https://github.com/org/first/blob/"+testRevision+"/src/main/java/App.java#L42", derived["scmUrl"],
		"the revision of the latest analysis is known, so the link points at the commit")
	assert.Equal(t, "first||2026-09-15T08:00:00Z", analysis["runKey"])
}

func TestStartSyncProcessConfiguredProjects(t *testing.T) {
	t.Parallel()

	var searched []string
	var lock sync.Mutex
	s := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		switch r.URL.Path {
		case componentsSearchPath:
			assert.Fail(t, "the configured projects are not listed")
		case componentsShowPath:
			if query.Get("component") == "unknown" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			writeJSON(t, w, map[string]any{"component": map[string]any{"key": query.Get("component"), "name": "Named"}})
		case issuesSearchPath:
			lock.Lock()
			searched = append(searched, query.Get("components"))
			lock.Unlock()
			issuePage(t, w, []string{"AZa-" + query.Get("components")}, 1)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	s.config.ProjectKeys = []string{"known", "unknown"}
	s.scm.provider = providerNone

	results := make(chan source.Data, 10)
	require.NoError(t, s.StartSyncProcess(t.Context(), issueTypes, results))
	data := collect(results)

	lock.Lock()
	sort.Strings(searched)
	assert.Equal(t, []string{"known", "unknown"}, searched)
	lock.Unlock()
	require.Len(t, data, 2)
	assert.Equal(t, "Named", data[0].Values["analysis"].(map[string]any)["projectName"])
	assert.Nil(t, data[1].Values["analysis"].(map[string]any)["projectName"], "a project that cannot be read is synced without its name")
}

func TestStartSyncProcessSkipsUnknownTypes(t *testing.T) {
	t.Parallel()

	s := newTestSource(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		assert.Fail(t, "SonarQube must not be read")
	}))

	results := make(chan source.Data, 1)
	require.NoError(t, s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{"other": {}}, results))
	assert.Empty(t, collect(results))
}

func TestStartSyncProcessListingFailure(t *testing.T) {
	t.Parallel()

	s := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))

	err := s.StartSyncProcess(t.Context(), issueTypes, make(chan source.Data, 1))
	require.ErrorIs(t, err, ErrSonarQubeSource)
}

func TestStartSyncProcessStopsOnCancellation(t *testing.T) {
	t.Parallel()

	s := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case componentsSearchPath:
			writeJSON(t, w, map[string]any{"paging": map[string]any{"total": 1}, "components": []any{map[string]any{"key": "first"}}})
		case issuesSearchPath:
			issuePage(t, w, []string{"AZa1", "AZa2"}, 2)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	ctx, cancel := context.WithCancel(t.Context())
	results := make(chan source.Data) // unbuffered and never read: the send blocks until cancellation
	done := make(chan error, 1)
	go func() { done <- s.StartSyncProcess(ctx, issueTypes, results) }()

	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
}

// failingProjectsHandler lists keys as projects and answers each issue search
// with an issue page, or with 500 for the keys in failing.
func failingProjectsHandler(t *testing.T, keys []string, failing ...string) http.Handler {
	t.Helper()

	components := make([]any, 0, len(keys))
	for _, key := range keys {
		components = append(components, map[string]any{"key": key, "name": key})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		switch r.URL.Path {
		case componentsSearchPath:
			writeJSON(t, w, map[string]any{"paging": map[string]any{"total": len(keys)}, "components": components})
		case issuesSearchPath:
			if slices.Contains(failing, query.Get("components")) {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			issuePage(t, w, []string{"AZa-" + query.Get("components")}, 1)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// projectKeys returns the project key of every emitted item, in order.
func projectKeys(data []source.Data) []string {
	keys := make([]string, 0, len(data))
	for _, d := range data {
		keys = append(keys, d.Values["analysis"].(map[string]any)["projectKey"].(string))
	}
	return keys
}

func TestStartSyncProcessFailedProjects(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		failing      []string
		expectedKeys []string
		expectedErrs []string
	}{
		"no failure": {
			expectedKeys: []string{"alpha", "bravo", "charlie"},
		},
		"the first project fails and the others are synced": {
			failing:      []string{"alpha"},
			expectedKeys: []string{"bravo", "charlie"},
			expectedErrs: []string{"project alpha"},
		},
		"every failure is reported": {
			failing:      []string{"alpha", "charlie"},
			expectedKeys: []string{"bravo"},
			expectedErrs: []string{"project alpha", "project charlie"},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newTestSource(t, failingProjectsHandler(t, []string{"alpha", "bravo", "charlie"}, test.failing...))
			s.scm.provider = providerNone

			results := make(chan source.Data, 10)
			err := s.StartSyncProcess(t.Context(), issueTypes, results)
			assert.Equal(t, test.expectedKeys, projectKeys(collect(results)))

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrSonarQubeSource)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			assert.NotContains(t, err.Error(), "project bravo")
		})
	}
}

func TestStartSyncProcessReportsTimedOutProject(t *testing.T) {
	t.Parallel()

	s := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case componentsSearchPath:
			writeJSON(t, w, map[string]any{"paging": map[string]any{"total": 2}, "components": []any{
				map[string]any{"key": "slow"},
				map[string]any{"key": "fast"},
			}})
		case issuesSearchPath:
			if r.URL.Query().Get("components") == "slow" {
				// Held until the client gives up on the request.
				<-r.Context().Done()
				return
			}
			issuePage(t, w, []string{"AZa1"}, 1)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	s.config.HTTPTimeout = 50 * time.Millisecond
	s.client = newClient(s.config)
	s.scm.provider = providerNone

	results := make(chan source.Data, 10)
	err := s.StartSyncProcess(t.Context(), issueTypes, results)
	require.ErrorIs(t, err, ErrSonarQubeSource, "an API that is too slow is a failure, not a cancellation")
	assert.ErrorContains(t, err, "project slow")
	assert.Equal(t, []string{"fast"}, projectKeys(collect(results)), "the sync goes on after the timeout")
}
