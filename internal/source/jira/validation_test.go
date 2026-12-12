// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// labelMappings returns count issue mappings, m00 onwards, each selecting its own label.
func labelMappings(count int) source.MappingExtras {
	extras := make(source.MappingExtras, count)
	for i := range count {
		extras[fmt.Sprintf("m%02d", i)] = source.Extra{"jql": fmt.Sprintf("labels = l%02d", i)}
	}
	return extras
}

// failingParseCall serves fake, except the validation call number call, counted from one,
// which it answers with response.
func failingParseCall(fake *fakeJira, call int32, response fakeResponse) http.Handler {
	var calls atomic.Int32
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != parseRequest || calls.Add(1) != call {
			fake.ServeHTTP(w, r)
			return
		}
		fake.ServeHTTP(&discardWriter{header: http.Header{}}, r)
		for key, value := range response.headers {
			w.Header().Set(key, value)
		}
		w.WriteHeader(response.status)
		_, _ = w.Write([]byte(response.body))
	})
}

// everySearch answers every search of work items with an empty last page.
var everySearch = map[string][]fakeResponse{http.MethodGet + " " + testAPIRoot + searchPath: {{body: idPage("")}}}

func TestValidationInBatchesOfFifty(t *testing.T) {
	t.Parallel()

	result := runSync(t, withRoutes(syncRoutes(), everySearch), map[string]source.MappingExtras{issueType: labelMappings(51)},
		withProjects(testProjectKey))
	require.NoError(t, result.err)

	batches := result.fake.parsedQueries(t)
	require.Len(t, batches, 2, "51 queries take two calls")
	assert.Len(t, batches[0], 50)
	assert.Equal(t, "labels = l00", batches[0][0])
	assert.Equal(t, []string{"labels = l50"}, batches[1])
	assert.Len(t, issueSearches(result.fake), 51, "every valid mapping is read")
}

func TestValidationCallFailures(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		response fakeResponse
		expected string
	}{
		"a malformed request": {
			response: fakeResponse{status: http.StatusBadRequest, body: `{"errorMessages":["The query 'labels = l50' is my secret words."],"errors":{"jql":"my secret words"}}`},
			expected: "mapping m50: the query is invalid: jira API returned status 400 for /jql/parse: invalid request (2 errors)",
		},
		"a server failure": {
			response: fakeResponse{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"]}`},
			expected: "mapping m50: the query cannot be validated: jira API returned status 500 for /jql/parse",
		},
		"an answer missing an outcome": {
			response: fakeResponse{status: http.StatusOK, body: `{"queries":[]}`},
			expected: "mapping m50: the query cannot be validated: jira did not validate every query: 0 outcomes for 1 queries",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The second call fails: only the mapping whose query it held is skipped.
			fake := newFakeJira(withRoutes(syncRoutes(), everySearch))
			result := runSyncWith(t, failingParseCall(fake, 2, tc.response), fake, map[string]source.MappingExtras{issueType: labelMappings(51)},
				withProjects(testProjectKey))

			require.ErrorIs(t, result.err, ErrJiraSource)
			require.NotErrorIs(t, result.err, ErrRateLimited)
			assert.ErrorContains(t, result.err, tc.expected)
			assert.NotContains(t, result.err.Error(), "my secret words")
			assert.NotContains(t, result.logs, "my secret words")

			invalid := entriesWithMessage(t, result.logs, "a mapping is invalid, it is skipped")
			require.Len(t, invalid, 1)
			assert.Equal(t, "m50", invalid[0]["mapping"])
			assert.Len(t, issueSearches(result.fake), 50, "the mappings of the other call are read")
		})
	}
}

func TestValidationCallFailureSkipsEveryMappingOfItsQueries(t *testing.T) {
	t.Parallel()

	// One call holds the queries of every type: a 400 skips every mapping using them, whatever
	// their data type, and nothing is read.
	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{parseRoute: {{status: http.StatusBadRequest, body: testInvalidQueryBody}}})
	result := runSync(t, routes, map[string]source.MappingExtras{
		projectType: {"projects": {}},
		issueType:   {"bugs": {"jql": "${bug}"}, "stories": {}},
		qualitySignalsType: {"quality": {"metrics": []any{
			map[string]any{"name": "bugs", "jql": "${bug}", "aggregation": "count"},
		}}},
	}, withProjects(testProjectKey))

	require.ErrorIs(t, result.err, ErrJiraSource)
	for _, expected := range []string{
		"mapping bugs: the query is invalid: jira API returned status 400 for /jql/parse: invalid request (1 error)",
		"mapping stories: the query is invalid",
		"mapping quality: metric bugs: the query is invalid",
	} {
		assert.ErrorContains(t, result.err, expected)
	}
	assert.NotContains(t, result.err.Error(), "my secret words")
	assert.Equal(t, map[string]int{projectType: 1}, countByType(result.data), "the project is still emitted")
	assert.Empty(t, issueSearches(result.fake))
	assert.Equal(t, [][]string{{"(issuetype = Bug)", defaultIssuesJQL}}, result.fake.parsedQueries(t))
}

func TestValidationStopsOnAQuota(t *testing.T) {
	t.Parallel()

	quota := fakeResponse{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "1", "RateLimit-Reason": "jira-quota-tenant-based"}}
	fake := newFakeJira(withRoutes(syncRoutes(), everySearch))
	result := runSyncWith(t, failingParseCall(fake, 2, quota), fake, map[string]source.MappingExtras{issueType: labelMappings(51)},
		withProjects(testProjectKey))

	require.ErrorIs(t, result.err, ErrRateLimited)
	assert.ErrorContains(t, result.err, "validating the queries")
	assert.Empty(t, result.data)
	assert.Empty(t, issueSearches(result.fake), "nothing is read once the sync stops")
}

func TestValidationLeaksNoString(t *testing.T) {
	t.Parallel()

	const secretDefinition = `labels = "LEAK-jql"`
	secretQuery := "(" + secretDefinition + ")"

	testCases := map[string]map[string][]fakeResponse{
		"an outcome with errors and warnings": {
			queryOutcomeRoute(secretQuery): {{body: `{"errors":["The value 'LEAK-jql' does not exist."],"warnings":["LEAK-warning"],"structure":{"where":"LEAK-structure"}}`}},
		},
		"a refused call": {
			parseRoute: {{status: http.StatusBadRequest, body: `{"errorMessages":["The value 'LEAK-jql' does not exist."],"errors":{"jql":"LEAK-400"}}`}},
		},
		"a failing call": {
			parseRoute: {{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"],"stack":"LEAK-500"}`}},
		},
	}

	for name, overrides := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := runSync(t, withRoutes(syncRoutes(), overrides), map[string]source.MappingExtras{issueType: {"secret": {"jql": "${secret}"}}},
				withProjects(testProjectKey), func(s *settings) { s.definitions["secret"] = secretDefinition })

			require.ErrorIs(t, result.err, ErrJiraSource)
			assert.ErrorContains(t, result.err, "mapping secret: the query")
			assertNoMarker(t, result.err.Error())
			assertNoMarker(t, result.logs)
			require.Len(t, result.fake.parsedQueries(t), 1)
			assert.Contains(t, result.fake.parsedQueries(t)[0][0], leakMarker, "the marked query is sent to be validated")
		})
	}
}

func TestValidationOfAQueryNeverValidated(t *testing.T) {
	t.Parallel()

	run := &syncRun{validated: map[string]error{"issuetype = Bug": nil}}
	require.NoError(t, run.validation("issuetype = Bug"))

	err := run.validation("issuetype = Story")
	require.ErrorIs(t, err, errNotValidated)
	assert.EqualError(t, queryValidationError(err), "the query cannot be validated: the query was not validated")
}

func TestQueryValidationError(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		err      error
		expected string
	}{
		"errors":         {err: parsedQuery{Errors: []json.RawMessage{[]byte(`"x"`)}}.err(), expected: "the query is invalid: "},
		"warnings":       {err: parsedQuery{Warnings: []json.RawMessage{[]byte(`"x"`)}}.err(), expected: "the query is invalid: "},
		"a refused call": {err: &statusError{StatusCode: http.StatusBadRequest, Path: jqlParsePath}, expected: "the query is invalid: "},
		"a failed call":  {err: &statusError{StatusCode: http.StatusBadGateway, Path: jqlParsePath}, expected: "the query cannot be validated: "},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := queryValidationError(tc.err)
			require.ErrorIs(t, err, tc.err)
			assert.True(t, strings.HasPrefix(err.Error(), tc.expected), err.Error())
		})
	}
}
