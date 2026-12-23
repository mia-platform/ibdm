// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartSyncProcessFailedParts(t *testing.T) {
	t.Parallel()

	allItems := []string{
		"repository/alpha", "workflow_run/alpha-run",
		"repository/bravo", "workflow_run/bravo-run",
		"repository/charlie", "workflow_run/charlie-run",
	}
	without := func(removed ...string) []string {
		return slices.DeleteFunc(slices.Clone(allItems), func(key string) bool { return slices.Contains(removed, key) })
	}
	allLanguages := map[string]bool{"alpha": true, "bravo": true, "charlie": true}

	testCases := map[string]struct {
		failures          map[string]fakeFailure
		expectedItems     []string
		expectedLanguages map[string]bool
		expectedErrs      []string
		expectedLogs      []string
	}{
		"no failure": {
			expectedItems:     allItems,
			expectedLanguages: allLanguages,
		},
		"a failed languages call sends the repository without languages": {
			failures:          map[string]fakeFailure{"/repos/test-org/bravo/languages": {status: http.StatusInternalServerError}},
			expectedItems:     allItems,
			expectedLanguages: map[string]bool{"alpha": true, "bravo": false, "charlie": true},
			expectedErrs:      []string{"languages of repository test-org/bravo: unexpected status code 500"},
			expectedLogs:      []string{languagesLog},
		},
		"a failed workflow runs page skips the runs of that repository only": {
			failures:          map[string]fakeFailure{"/repos/test-org/alpha/actions/runs": {status: http.StatusInternalServerError}},
			expectedItems:     without("workflow_run/alpha-run"),
			expectedLanguages: allLanguages,
			expectedErrs:      []string{"workflow runs of repository test-org/alpha: unexpected status 500"},
			expectedLogs:      []string{runsLog},
		},
		"a secondary rate limit is an ordinary failure": {
			failures: map[string]fakeFailure{"/repos/test-org/alpha/actions/runs": {
				status:  http.StatusForbidden,
				headers: map[string]string{"Retry-After": "60", "X-Ratelimit-Remaining": "10"},
			}},
			expectedItems:     without("workflow_run/alpha-run"),
			expectedLanguages: allLanguages,
			expectedErrs:      []string{"workflow runs of repository test-org/alpha: unexpected status 403"},
			expectedLogs:      []string{runsLog},
		},
		"a failed repositories page ends the listing and keeps the earlier pages": {
			failures:          map[string]fakeFailure{fakeReposPath + "?page=2": {status: http.StatusInternalServerError}},
			expectedItems:     without("repository/charlie", "workflow_run/charlie-run"),
			expectedLanguages: map[string]bool{"alpha": true, "bravo": true},
			expectedErrs:      []string{"repositories listed with API version 2026-03-10: unexpected status 500"},
			expectedLogs:      []string{reposLog},
		},
		"every failure is reported": {
			failures: map[string]fakeFailure{
				"/repos/test-org/alpha/languages":      {status: http.StatusBadGateway},
				"/repos/test-org/charlie/actions/runs": {status: http.StatusServiceUnavailable},
			},
			expectedItems:     without("workflow_run/charlie-run"),
			expectedLanguages: map[string]bool{"alpha": false, "bravo": true, "charlie": true},
			expectedErrs: []string{
				"languages of repository test-org/alpha: unexpected status code 502",
				"workflow runs of repository test-org/charlie: unexpected status 503",
			},
			expectedLogs: []string{languagesLog, runsLog},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newFakeGitHubSource(t, &fakeGitHub{failures: test.failures})
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, repositoriesAndRuns, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			assert.Equal(t, test.expectedLanguages, languagesOf(items))
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrGitHubSource)
			require.ErrorIs(t, err, ErrRetrievingAssets)
			require.NotErrorIs(t, err, ErrRateLimitExhausted)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			prefix := ErrGitHubSource.Error() + ": " + ErrRetrievingAssets.Error() + ": "
			assert.Len(t, strings.Split(strings.TrimPrefix(err.Error(), prefix), "\n"), len(test.expectedErrs), "one line per failure")
		})
	}
}

func TestStartSyncProcessFailedListingDoesNotStopTheNextOne(t *testing.T) {
	t.Parallel()

	fake := &fakeGitHub{failures: map[string]fakeFailure{
		fakeReposPath + "?page=1@" + fakeOtherVersion: {status: http.StatusInternalServerError},
	}}
	s := newFakeGitHubSource(t, fake)
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(ctx, map[string]source.MappingExtras{
		repositoryType: {
			"a-repos": {apiVersionKey: fakeOtherVersion},
			"b-repos": {apiVersionKey: fakeVersion},
		},
	}, results)
	items := drain(results)

	require.ErrorIs(t, err, ErrGitHubSource)
	assert.ErrorContains(t, err, "repositories listed with API version 2024-01-01: unexpected status 500")
	assert.Equal(t, []string{"repository/alpha", "repository/bravo", "repository/charlie"}, itemKeys(t, items),
		"the listing of the other API version still runs")
	for _, item := range items {
		assert.Equal(t, []string{"b-repos"}, item.Mappings)
	}
	assert.Equal(t, []string{reposLog}, errorMessages(t, logs))
}

func TestStartSyncProcessReportsTimedOutCall(t *testing.T) {
	t.Parallel()

	s := newFakeGitHubSource(t, &fakeGitHub{failures: map[string]fakeFailure{
		"/repos/test-org/alpha/actions/runs": {hold: true},
	}})
	s.client.httpClient.Timeout = 50 * time.Millisecond

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(t.Context(), repositoriesAndRuns, results)
	items := drain(results)

	require.ErrorIs(t, err, ErrGitHubSource, "an API that is too slow is a failure, not a cancellation")
	assert.ErrorContains(t, err, "workflow runs of repository test-org/alpha")
	assert.Contains(t, itemKeys(t, items), "workflow_run/charlie-run", "the sync goes on after the timeout")
}

func TestStartSyncProcessCancelledBeforeStart(t *testing.T) {
	t.Parallel()

	fake := &fakeGitHub{}
	s := newFakeGitHubSource(t, fake)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data, 20)
	err := s.StartSyncProcess(ctx, repositoriesAndRuns, results)

	require.NoError(t, err, "a cancelled sync is not a failure")
	assert.Empty(t, results)
	assert.Empty(t, fake.recorded())
	assert.Empty(t, errorMessages(t, logs), "a call cut by the cancellation is not logged")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	s := newFakeGitHubSource(t, &fakeGitHub{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- s.StartSyncProcess(ctx, repositoriesAndRuns, results)
	}()

	// Receiving the first repository proves the listing was read: the next step is fetching its
	// workflow runs and sending them, and nobody reads them.
	select {
	case data := <-results:
		require.Equal(t, repositoryType, data.Type)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the first repository never arrived")
	}

	// The margin only lets the sync fetch the workflow runs and reach the blocked send before the
	// context is cancelled.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err, "a cancelled sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
}

func TestRepositoryEmissionsLanguagesFailure(t *testing.T) {
	t.Parallel()

	s := newFakeGitHubSource(t, &fakeGitHub{failures: map[string]fakeFailure{
		"/repos/test-org/alpha/languages": {status: http.StatusInternalServerError},
	}})
	ctx, logs := withCapturedLogs(t.Context())

	data := repositoryEmissions(ctx, s.client, source.MappingExtras{testMappingName: nil}, fakeRepository("alpha"), source.DataOperationUpsert)

	require.Len(t, data, 1)
	assert.Equal(t, map[string]any{repositoryType: fakeRepository("alpha")}, data[0].Values, "the repository is emitted without languages")
	records := errorRecords(t, logs)
	require.Len(t, records, 1)
	assert.Equal(t, languagesLog, records[0]["@message"])
	assert.Equal(t, "test-org/alpha", records[0]["repository"])
}
