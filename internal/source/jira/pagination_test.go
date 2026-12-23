// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testListingJQL = "project = PROJ"
	testFields     = "summary,status"
)

func TestPageInfoNext(t *testing.T) {
	t.Parallel()

	isLast := true
	notLast := false

	testCases := map[string]struct {
		page         pageInfo
		count        int
		expectedNext int
		expectedMore bool
	}{
		"first of several pages":    {page: pageInfo{StartAt: 0, MaxResults: 2, Total: 5}, count: 2, expectedNext: 2, expectedMore: true},
		"last page by total":        {page: pageInfo{StartAt: 4, MaxResults: 2, Total: 5}, count: 1, expectedNext: 5},
		"exactly full last page":    {page: pageInfo{StartAt: 2, MaxResults: 2, Total: 4}, count: 2, expectedNext: 4},
		"smaller page than asked":   {page: pageInfo{StartAt: 0, MaxResults: 100, Total: 150}, count: 50, expectedNext: 50, expectedMore: true},
		"empty page":                {page: pageInfo{StartAt: 0, MaxResults: 2, Total: 5}, count: 0},
		"is last":                   {page: pageInfo{StartAt: 0, MaxResults: 2, IsLast: &isLast}, count: 2, expectedNext: 2},
		"not last without a total":  {page: pageInfo{StartAt: 0, MaxResults: 2, IsLast: &notLast}, count: 2, expectedNext: 2, expectedMore: true},
		"is last wins over a total": {page: pageInfo{StartAt: 0, MaxResults: 2, Total: 10, IsLast: &isLast}, count: 2, expectedNext: 2},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			next, more := tc.page.next(tc.count)
			assert.Equal(t, tc.expectedMore, more)
			if more {
				assert.Equal(t, tc.expectedNext, next)
			}
		})
	}
}

// summaryPage returns a search page holding the work items with ids, with a summary, followed
// by the page with the token next, the last page when next is empty.
func summaryPage(next string, ids ...int) string {
	issues := make([]string, 0, len(ids))
	for _, id := range ids {
		issues = append(issues, fmt.Sprintf(`{"id":"%d","key":"PROJ-%d","fields":{"summary":"my summary"}}`, id, id-10000))
	}
	return searchPage(next, issues...)
}

// idPage returns a search page holding the work items with ids and nothing else, followed by the
// page with the token next, the last page when next is empty.
func idPage(next string, ids ...int) string {
	issues := make([]string, 0, len(ids))
	for _, id := range ids {
		issues = append(issues, fmt.Sprintf(`{"id":"%d"}`, id))
	}
	return searchPage(next, issues...)
}

// idRoute returns the route of the page with token of a search of jql asking for ids only.
func idRoute(jql, token string) string {
	return getRoute(searchPath, searchValues(jql, idField, idPageSize, token))
}

// collectIDs runs a listing and returns the ids of the work items it yields, in order.
func collectIDs(t *testing.T, src *Source, jql string, fields []string) ([]string, error) {
	t.Helper()

	var ids []string
	err := src.client.searchIssues(t.Context(), jql, fields, func(issues []json.RawMessage) error {
		for _, raw := range issues {
			var issue issueID
			require.NoError(t, json.Unmarshal(raw, &issue))
			ids = append(ids, issue.ID)
		}
		return nil
	})
	return ids, err
}

func TestSearchIssuesFollowsThePageTokenToTheLastPage(t *testing.T) {
	t.Parallel()

	route := func(token string) string {
		return getRoute(searchPath, searchValues(testListingJQL, testFields, testPageSize, token))
	}
	fake := newFakeJira(map[string][]fakeResponse{
		route(""):           {{body: summaryPage(pageToken(1), 10000, 10001)}},
		route(pageToken(1)): {{body: summaryPage(pageToken(2), 10002, 10003)}},
		route(pageToken(2)): {{body: summaryPage("", 10004)}},
	})
	src, _ := newTestSource(t, fake)

	ids, err := collectIDs(t, src, testListingJQL, strings.Split(testFields, ","))
	require.NoError(t, err)
	assert.Equal(t, []string{"10000", "10001", "10002", "10003", "10004"}, ids)

	requests := fake.recorded()
	require.Len(t, requests, 3)
	for i, request := range requests {
		assert.Equal(t, http.MethodGet, request.method)
		assert.Equal(t, "/rest/api/2/search/jql", request.path)
		assert.Equal(t, testListingJQL, request.query.Get("jql"), "the query is sent as written: no order is added")
		assert.Equal(t, testFields, request.query.Get("fields"))
		assert.Equal(t, strconv.Itoa(testPageSize), request.query.Get("maxResults"), "a read with fields asks for the configured page size")
		assert.Equal(t, pageToken(i), request.query.Get("nextPageToken"))
		assert.False(t, request.query.Has("startAt"))
		assert.False(t, request.query.Has("reconcileIssues"))
	}
}

func TestSearchIssuesEndOfTheListing(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		pages    []string
		expected []string
	}{
		"is last with a token": {
			pages:    []string{`{"issues":[{"id":"10000"}],"isLast":true,"nextPageToken":"page-token-1"}`},
			expected: []string{"10000"},
		},
		"no token without is last": {
			pages:    []string{`{"issues":[{"id":"10000"}]}`},
			expected: []string{"10000"},
		},
		"a token without is last": {
			pages:    []string{`{"issues":[{"id":"10000"}],"nextPageToken":"page-token-1"}`, `{"issues":[{"id":"10001"}],"nextPageToken":null}`},
			expected: []string{"10000", "10001"},
		},
		"fewer work items than asked, then an empty last page": {
			pages:    []string{idPage(pageToken(1), 10000), idPage("")},
			expected: []string{"10000"},
		},
		"an empty result": {
			pages: []string{idPage("")},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			routes := make(map[string][]fakeResponse)
			for i, page := range tc.pages {
				routes[getRoute(searchPath, searchValues(testListingJQL, testFields, testPageSize, pageToken(i)))] = []fakeResponse{{body: page}}
			}
			fake := newFakeJira(routes)
			src, _ := newTestSource(t, fake)

			ids, err := collectIDs(t, src, testListingJQL, strings.Split(testFields, ","))
			require.NoError(t, err)
			assert.Equal(t, tc.expected, ids)
			assert.Len(t, fake.recorded(), len(tc.pages))
		})
	}
}

func TestSearchIssuesWithoutFieldsReadsIDsOnly(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		idRoute(testListingJQL, ""): {{body: idPage("", 10000, 10001)}},
	})
	src, _ := newTestSource(t, fake)

	ids, err := collectIDs(t, src, testListingJQL, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"10000", "10001"}, ids)

	requests := fake.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, "id", requests[0].query.Get("fields"))
	assert.Equal(t, "5000", requests[0].query.Get("maxResults"))
}

func TestSearchIssuesFailures(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		responses   []fakeResponse
		expectedErr error
		expected    string
		yielded     int
	}{
		"warnings are an error": {
			responses:   []fakeResponse{{body: `{"issues":[{"id":"10000"}],"isLast":true,"warnings":[{"type":"RESULT_TRUNCATED","message":"my secret words"}]}`}},
			expectedErr: errSearchWarnings,
			expected:    "jira search returned warnings (1 warnings)",
		},
		"warnings on a later page": {
			responses: []fakeResponse{
				{body: idPage(pageToken(1), 10000)},
				{body: `{"issues":[],"isLast":true,"warnings":[{"type":"RESULT_TRUNCATED","message":"my secret words"},{"type":"x"}]}`},
			},
			expectedErr: errSearchWarnings,
			expected:    "(2 warnings)",
			yielded:     1,
		},
		"the same page token twice": {
			responses:   []fakeResponse{{body: idPage(pageToken(1), 10000)}, {body: idPage(pageToken(1), 10001)}},
			expectedErr: errRepeatedPageToken,
			expected:    "jira returned the same page token twice",
			yielded:     2,
		},
		"an invalid query keeps only the count": {
			responses: []fakeResponse{{status: http.StatusBadRequest, body: `{"errorMessages":["Field 'my secret words' does not exist."]}`}},
			expected:  "invalid request (1 error)",
		},
		"a body that is not a page": {
			responses: []fakeResponse{{body: `{"issues":"my secret words"}`}},
			expected:  "failed to decode the response of /search/jql",
		},
		"a gone endpoint": {
			responses: []fakeResponse{{status: http.StatusGone, body: `{"errorMessages":["This endpoint was removed."]}`}},
			expected:  "jira API returned status 410 for /search/jql",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			routes := map[string][]fakeResponse{idRoute(testListingJQL, ""): {tc.responses[0]}}
			if len(tc.responses) > 1 {
				routes[idRoute(testListingJQL, pageToken(1))] = tc.responses[1:]
			}
			src, _ := newTestSource(t, newFakeJira(routes))

			yielded := 0
			err := src.client.searchIssues(t.Context(), testListingJQL, nil, func(issues []json.RawMessage) error {
				yielded += len(issues)
				return nil
			})
			require.Error(t, err)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
			}
			assert.Contains(t, err.Error(), tc.expected)
			assert.NotContains(t, err.Error(), "my secret words")
			assert.NotContains(t, err.Error(), "PROJ")
			assert.Equal(t, tc.yielded, yielded, "nothing is yielded from a failed page")
		})
	}
}

func TestSearchIssuesStopsOnYieldError(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		idRoute(testListingJQL, ""): {{body: idPage(pageToken(1), 10000, 10001)}},
	})
	src, _ := newTestSource(t, fake)

	stop := errors.New("my stop")
	err := src.client.searchIssues(t.Context(), testListingJQL, nil, func([]json.RawMessage) error { return stop })
	require.ErrorIs(t, err, stop)
	assert.Len(t, fake.recorded(), 1)
}

// idsFrom returns the ids from first, count of them.
func idsFrom(first, count int) []int {
	ids := make([]int, 0, count)
	for i := range count {
		ids = append(ids, first+i)
	}
	return ids
}

func TestCountIssuesPagesIDs(t *testing.T) {
	t.Parallel()

	// More than one page of ids: the count follows the token and adds the pages up.
	fake := newFakeJira(map[string][]fakeResponse{
		idRoute(testListingJQL, ""):           {{body: idPage(pageToken(1), idsFrom(20001, idPageSize)...)}},
		idRoute(testListingJQL, pageToken(1)): {{body: idPage("", idsFrom(20001+idPageSize, 7)...)}},
	})
	src, _ := newTestSource(t, fake)

	total, err := src.client.countIssues(t.Context(), testListingJQL)
	require.NoError(t, err)
	assert.Equal(t, idPageSize+7, total)

	requests := fake.recorded()
	require.Len(t, requests, 2)
	for i, request := range requests {
		assert.Equal(t, "/rest/api/2/search/jql", request.path)
		assert.Equal(t, testListingJQL, request.query.Get("jql"))
		assert.Equal(t, "id", request.query.Get("fields"))
		assert.Equal(t, "5000", request.query.Get("maxResults"))
		assert.Equal(t, pageToken(i), request.query.Get("nextPageToken"))
		assert.False(t, request.query.Has("reconcileIssues"))
	}
}

func TestCountIssuesNoMatch(t *testing.T) {
	t.Parallel()

	src, _ := newTestSource(t, newFakeJira(map[string][]fakeResponse{
		idRoute(testListingJQL, ""): {{body: idPage("")}},
	}))

	total, err := src.client.countIssues(t.Context(), testListingJQL)
	require.NoError(t, err)
	assert.Zero(t, total)
}

func TestCountIssuesReconcilesWorkItems(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		http.MethodGet + " " + testAPIRoot + searchPath: {{body: idPage("", 10001)}},
	})
	src, _ := newTestSource(t, fake)

	total, err := src.client.countIssues(t.Context(), testListingJQL, "10001", "10002")
	require.NoError(t, err)
	assert.Equal(t, 1, total)

	requests := fake.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, []string{"10001", "10002"}, requests[0].query["reconcileIssues"])
}

func TestCountIssuesFailures(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		responses   []fakeResponse
		expectedErr error
		expected    string
	}{
		"warnings": {
			responses:   []fakeResponse{{body: `{"issues":[{"id":"10000"}],"isLast":true,"warnings":[{"message":"my secret words"}]}`}},
			expectedErr: errSearchWarnings,
			expected:    "(1 warnings)",
		},
		"a failing later page": {
			responses: []fakeResponse{{body: idPage(pageToken(1), 10000)}, failingResponse},
			expected:  "jira API returned status 500 for /search/jql",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			routes := map[string][]fakeResponse{idRoute(testListingJQL, ""): {tc.responses[0]}}
			if len(tc.responses) > 1 {
				routes[idRoute(testListingJQL, pageToken(1))] = tc.responses[1:]
			}
			src, _ := newTestSource(t, newFakeJira(routes), func(s *sourceSettings) { s.retry.maxAttempts = 1 })

			total, err := src.client.countIssues(t.Context(), testListingJQL)
			require.Error(t, err)
			assert.Zero(t, total)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
			}
			assert.Contains(t, err.Error(), tc.expected)
			assert.NotContains(t, err.Error(), "my secret words")
		})
	}
}

func TestFirstIssue(t *testing.T) {
	t.Parallel()

	ordered := testListingJQL + " ORDER BY created ASC"
	route := getRoute(searchPath, searchValues(ordered, "created", 1, ""))

	t.Run("the first work item", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(map[string][]fakeResponse{route: {{body: `{"issues":[{"id":"10002"}],"isLast":false,"nextPageToken":"page-token-1"}`}}})
		src, _ := newTestSource(t, fake)

		raw, err := src.client.firstIssue(t.Context(), ordered, "created")
		require.NoError(t, err)
		assert.JSONEq(t, `{"id":"10002"}`, string(raw))
		assert.Len(t, fake.recorded(), 1, "only the first page is read")
	})

	t.Run("no work item", func(t *testing.T) {
		t.Parallel()

		src, _ := newTestSource(t, newFakeJira(map[string][]fakeResponse{route: {{body: idPage("")}}}))

		raw, err := src.client.firstIssue(t.Context(), ordered, "created")
		require.NoError(t, err)
		assert.Nil(t, raw)
	})

	t.Run("warnings", func(t *testing.T) {
		t.Parallel()

		src, _ := newTestSource(t, newFakeJira(map[string][]fakeResponse{route: {{body: `{"issues":[],"isLast":true,"warnings":[{"message":"my secret words"}]}`}}}))

		_, err := src.client.firstIssue(t.Context(), ordered, "created")
		require.ErrorIs(t, err, errSearchWarnings)
		assert.NotContains(t, err.Error(), "my secret words")
	})
}
