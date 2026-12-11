// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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

func TestListingJQL(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		jql      string
		afterID  string
		expected string
	}{
		"query":              {jql: testListingJQL, expected: "(project = PROJ) ORDER BY id ASC"},
		"query after an id":  {jql: testListingJQL, afterID: "10004", expected: "(project = PROJ) AND id > 10004 ORDER BY id ASC"},
		"empty query":        {expected: "ORDER BY id ASC"},
		"blank after an id":  {jql: "  ", afterID: "10004", expected: "id > 10004 ORDER BY id ASC"},
		"or keeps its scope": {jql: "project = PROJ OR project = OPS", afterID: "1", expected: "(project = PROJ OR project = OPS) AND id > 1 ORDER BY id ASC"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, listingJQL(tc.jql, tc.afterID))
		})
	}
}

// searchQuery returns the query of a listing page.
func searchQuery(jql string, startAt int, fields string) url.Values {
	return url.Values{
		"jql":        []string{jql},
		"startAt":    []string{strconv.Itoa(startAt)},
		"maxResults": []string{strconv.Itoa(testPageSize)},
		"fields":     []string{fields},
	}
}

// searchBody returns a search response holding the work items with ids, starting at startAt in a
// result set of total items. A positive window is reported as the result window.
func searchBody(startAt, total, window int, ids ...int) string {
	issues := make([]string, 0, len(ids))
	for _, id := range ids {
		issues = append(issues, fmt.Sprintf(`{"id":"%d","key":"PROJ-%d","fields":{"summary":"my summary"}}`, id, id-10000))
	}
	windowField := ""
	if window > 0 {
		windowField = fmt.Sprintf(`,"maxResultWindow":%d`, window)
	}
	return fmt.Sprintf(`{"startAt":%d,"maxResults":%d,"total":%d,"issues":[%s],"warningMessages":[]%s}`,
		startAt, testPageSize, total, strings.Join(issues, ","), windowField)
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

func TestSearchIssuesPagesByStartAt(t *testing.T) {
	t.Parallel()

	ordered := "(project = PROJ) ORDER BY id ASC"
	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", searchQuery(ordered, 0, testFields)): {{body: searchBody(0, 5, 0, 10000, 10001)}},
		getRoute("/search", searchQuery(ordered, 2, testFields)): {{body: searchBody(2, 5, 0, 10002, 10003)}},
		getRoute("/search", searchQuery(ordered, 4, testFields)): {{body: searchBody(4, 5, 0, 10004)}},
	})
	src, _ := newTestSource(t, fake)

	ids, err := collectIDs(t, src, testListingJQL, strings.Split(testFields, ","))
	require.NoError(t, err)
	assert.Equal(t, []string{"10000", "10001", "10002", "10003", "10004"}, ids)

	requests := fake.recorded()
	require.Len(t, requests, 3)
	for i, request := range requests {
		assert.Equal(t, "/rest/api/2/search", request.path)
		assert.Equal(t, strconv.Itoa(2*i), request.query.Get("startAt"))
	}
}

func TestSearchIssuesFollowsTheCountsOfTheResponse(t *testing.T) {
	t.Parallel()

	// Jira grants one result per page instead of the two asked for: the listing follows the
	// results it got.
	ordered := "(project = PROJ) ORDER BY id ASC"
	onePage := func(startAt, id int) string {
		return fmt.Sprintf(`{"startAt":%d,"maxResults":1,"total":2,"issues":[{"id":"%d"}]}`, startAt, id)
	}
	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", searchQuery(ordered, 0, "id")): {{body: onePage(0, 10000)}},
		getRoute("/search", searchQuery(ordered, 1, "id")): {{body: onePage(1, 10001)}},
	})
	src, _ := newTestSource(t, fake)

	ids, err := collectIDs(t, src, testListingJQL, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"10000", "10001"}, ids)
}

func TestSearchIssuesCrossesTheResultWindowByID(t *testing.T) {
	t.Parallel()

	// The site serves at most 4 results of one query: after two pages of 2, the listing
	// continues with a query restricted to the ids after the last one read.
	ordered := "(project = PROJ) ORDER BY id ASC"
	afterFourth := "(project = PROJ) AND id > 10003 ORDER BY id ASC"
	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", searchQuery(ordered, 0, testFields)):     {{body: searchBody(0, 9, 4, 10000, 10001)}},
		getRoute("/search", searchQuery(ordered, 2, testFields)):     {{body: searchBody(2, 9, 4, 10002, 10003)}},
		getRoute("/search", searchQuery(afterFourth, 0, testFields)): {{body: searchBody(0, 5, 4, 10004, 10005)}},
		getRoute("/search", searchQuery(afterFourth, 2, testFields)): {{body: searchBody(2, 4, 4, 10006, 10007)}},
	})
	src, _ := newTestSource(t, fake)

	ids, err := collectIDs(t, src, testListingJQL, strings.Split(testFields, ","))
	require.NoError(t, err)
	assert.Len(t, fake.recorded(), 4)

	requests := fake.recorded()
	queries := make([]string, 0, len(requests))
	for _, request := range requests {
		queries = append(queries, request.query.Get("jql")+" @"+request.query.Get("startAt"))
	}
	assert.Equal(t, []string{ordered + " @0", ordered + " @2", afterFourth + " @0", afterFourth + " @2"}, queries)
	assert.Equal(t, []string{"10000", "10001", "10002", "10003", "10004", "10005", "10006", "10007"}, ids)
}

func TestSearchIssuesDefaultWindow(t *testing.T) {
	t.Parallel()

	// Without a reported window, the default one applies: a page ending at the window is followed
	// by a query restricted to the ids after the last one read.
	ordered := "ORDER BY id ASC"
	after := "id > 10001 ORDER BY id ASC"
	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", searchQuery(ordered, 0, "id")): {{body: searchBody(defaultResultWindow-2, 20000, 0, 10000, 10001)}},
		getRoute("/search", searchQuery(after, 0, "id")):   {{body: searchBody(0, 1, 0, 10002)}},
	})
	src, _ := newTestSource(t, fake)

	ids, err := collectIDs(t, src, "", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"10000", "10001", "10002"}, ids)
	assert.Len(t, fake.recorded(), 2)
}

func TestSearchIssuesFailures(t *testing.T) {
	t.Parallel()

	ordered := "(project = PROJ) ORDER BY id ASC"

	testCases := map[string]struct {
		response    fakeResponse
		expectedErr error
		expected    string
	}{
		"warnings are an error": {
			response:    fakeResponse{body: `{"startAt":0,"maxResults":2,"total":1,"issues":[{"id":"10000"}],"warningMessages":["The value 'my secret words' does not exist for the field 'labels'."]}`},
			expectedErr: errSearchWarnings,
			expected:    "(1 warnings)",
		},
		"id that is not a number": {
			response: fakeResponse{body: `{"startAt":0,"maxResults":2,"total":1,"issues":[{"id":"my secret words"}]}`},
			expected: "is not a number",
		},
		"id that cannot be decoded": {
			response: fakeResponse{body: `{"startAt":0,"maxResults":2,"total":1,"issues":[{"id":10000}]}`},
			expected: "failed to decode the id",
		},
		"invalid query keeps only the count": {
			response: fakeResponse{status: http.StatusBadRequest, body: `{"errorMessages":["Field 'my secret words' does not exist."]}`},
			expected: "invalid request (1 error)",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(map[string][]fakeResponse{
				getRoute("/search", searchQuery(ordered, 0, "id")): {tc.response},
			})
			src, _ := newTestSource(t, fake)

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
			assert.Zero(t, yielded, "nothing is yielded from a failed page")
		})
	}
}

func TestSearchIssuesStopsOnYieldError(t *testing.T) {
	t.Parallel()

	ordered := "(project = PROJ) ORDER BY id ASC"
	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", searchQuery(ordered, 0, "id")): {{body: searchBody(0, 5, 0, 10000, 10001)}},
	})
	src, _ := newTestSource(t, fake)

	stop := errors.New("my stop")
	err := src.client.searchIssues(t.Context(), testListingJQL, nil, func([]json.RawMessage) error { return stop })
	require.ErrorIs(t, err, stop)
	assert.Len(t, fake.recorded(), 1)
}

func TestSearchIssuesEmptyResult(t *testing.T) {
	t.Parallel()

	ordered := "(project = PROJ) ORDER BY id ASC"
	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", searchQuery(ordered, 0, "id")): {{body: searchBody(0, 0, 0)}},
	})
	src, _ := newTestSource(t, fake)

	ids, err := collectIDs(t, src, testListingJQL, nil)
	require.NoError(t, err)
	assert.Empty(t, ids)
}
