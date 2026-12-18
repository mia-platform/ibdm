// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartSyncProcessStopsOnExhaustedRateLimit(t *testing.T) {
	t.Parallel()

	rateLimited := fakeFailure{
		status:  http.StatusForbidden,
		headers: map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "1767225600"},
	}
	// The repositories are listed with two API versions, so that a second listing would follow.
	typesToSync := map[string]source.MappingExtras{
		repositoryType: {
			"a-repos": {apiVersionKey: fakeOtherVersion},
			"b-repos": {apiVersionKey: fakeVersion},
		},
		workflowRunType: {testMappingName: {apiVersionKey: fakeVersion}},
	}

	testCases := map[string]struct {
		failures         map[string]fakeFailure
		expectedItems    []string
		expectedErrs     []string
		expectedLogs     []string
		expectedRequests []string
	}{
		"on a workflow runs page": {
			failures: map[string]fakeFailure{
				"/repos/test-org/alpha/languages":    {status: http.StatusInternalServerError},
				"/repos/test-org/bravo/actions/runs": rateLimited,
			},
			expectedItems: []string{"repository/alpha", "workflow_run/alpha-run", "repository/bravo"},
			expectedErrs: []string{
				"languages of repository test-org/alpha: unexpected status code 500",
				"workflow runs of repository test-org/bravo: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			},
			expectedLogs: []string{languagesLog, rateLimitLog},
			expectedRequests: []string{
				fakeReposPath + "?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/actions/runs?page=1@" + fakeVersion,
				"/repos/test-org/bravo/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/bravo/actions/runs?page=1@" + fakeVersion,
			},
		},
		"on a repositories page": {
			failures: map[string]fakeFailure{
				fakeReposPath + "?page=2": rateLimited,
			},
			expectedItems: []string{"repository/alpha", "workflow_run/alpha-run", "repository/bravo", "workflow_run/bravo-run"},
			expectedErrs: []string{
				"repositories listed with API version 2024-01-01: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			},
			expectedLogs: []string{rateLimitLog},
			expectedRequests: []string{
				fakeReposPath + "?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/alpha/actions/runs?page=1@" + fakeVersion,
				"/repos/test-org/bravo/languages?page=1@" + fakeOtherVersion,
				"/repos/test-org/bravo/actions/runs?page=1@" + fakeVersion,
				fakeReposPath + "?page=2@" + fakeOtherVersion,
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeGitHub{failures: test.failures}
			s := newFakeGitHubSource(t, fake)
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, typesToSync, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			assert.Equal(t, test.expectedRequests, fake.recorded(), "no request follows the exhausted rate limit")
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))
			records := errorRecords(t, logs)
			assert.Equal(t, "2026-01-01T00:00:00Z", records[len(records)-1]["resetsAt"])

			require.ErrorIs(t, err, ErrGitHubSource)
			require.ErrorIs(t, err, ErrRateLimitExhausted)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
		})
	}
}

func TestStartSyncProcessLanguagesRateLimit(t *testing.T) {
	t.Parallel()

	// The repositories are on a single page, so that no later listing call would stop the sync.
	repositoriesOnly := map[string]source.MappingExtras{
		repositoryType: {testMappingName: {apiVersionKey: fakeVersion}},
	}
	exhausted := map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "1767225600"}
	stopRequests := []string{
		fakeReposPath + "?page=1@" + fakeVersion,
		"/repos/test-org/alpha/languages?page=1@" + fakeVersion,
		"/repos/test-org/bravo/languages?page=1@" + fakeVersion,
	}

	testCases := map[string]struct {
		failure           fakeFailure
		expectedItems     []string
		expectedLanguages map[string]bool
		expectedRequests  []string
		expectedErr       string
		expectedLogs      []string
		expectedStop      bool
	}{
		"a 403 with no remaining requests stops the sync before the repository is sent": {
			failure:           fakeFailure{status: http.StatusForbidden, headers: exhausted},
			expectedItems:     []string{"repository/alpha"},
			expectedLanguages: map[string]bool{"alpha": true},
			expectedRequests:  stopRequests,
			expectedErr:       "languages of repository test-org/bravo: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			expectedLogs:      []string{rateLimitLog},
			expectedStop:      true,
		},
		"a 429 with no remaining requests stops the sync before the repository is sent": {
			failure:           fakeFailure{status: http.StatusTooManyRequests, headers: exhausted},
			expectedItems:     []string{"repository/alpha"},
			expectedLanguages: map[string]bool{"alpha": true},
			expectedRequests:  stopRequests,
			expectedErr:       "languages of repository test-org/bravo: rate limit exhausted (resets at 2026-01-01T00:00:00Z)",
			expectedLogs:      []string{rateLimitLog},
			expectedStop:      true,
		},
		"a secondary rate limit sends the repository without languages and the sync goes on": {
			failure: fakeFailure{
				status:  http.StatusForbidden,
				headers: map[string]string{"Retry-After": "60", "X-Ratelimit-Remaining": "10"},
			},
			expectedItems:     []string{"repository/alpha", "repository/bravo", "repository/charlie"},
			expectedLanguages: map[string]bool{"alpha": true, "bravo": false, "charlie": true},
			expectedRequests: append(slices.Clone(stopRequests),
				"/repos/test-org/charlie/languages?page=1@"+fakeVersion,
			),
			expectedErr:  "languages of repository test-org/bravo: unexpected status code 403",
			expectedLogs: []string{languagesLog},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeGitHub{
				onePage:  true,
				failures: map[string]fakeFailure{"/repos/test-org/bravo/languages": test.failure},
			}
			s := newFakeGitHubSource(t, fake)
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := s.StartSyncProcess(ctx, repositoriesOnly, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, itemKeys(t, items))
			assert.Equal(t, test.expectedLanguages, languagesOf(items))
			assert.Equal(t, test.expectedRequests, fake.recorded())
			assert.Equal(t, test.expectedLogs, errorMessages(t, logs))

			require.ErrorIs(t, err, ErrGitHubSource)
			require.ErrorIs(t, err, ErrRetrievingAssets)
			assert.ErrorContains(t, err, test.expectedErr)
			if !test.expectedStop {
				require.NotErrorIs(t, err, ErrRateLimitExhausted)
				return
			}
			require.ErrorIs(t, err, ErrRateLimitExhausted)
			records := errorRecords(t, logs)
			require.Len(t, records, 1)
			assert.Equal(t, "2026-01-01T00:00:00Z", records[0]["resetsAt"])
		})
	}
}
