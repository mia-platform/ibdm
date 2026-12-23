// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
				withProjects(testProjectKey), func(s *sourceSettings) { s.definitions["secret"] = secretDefinition })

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

// stallingParse serves fake, except the validation calls, which it never answers: each waits
// until its client gives up. The body is read first: the server notices a closed connection only
// once the body is consumed.
func stallingParse(fake *fakeJira) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != parseRequest {
			fake.ServeHTTP(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	})
}

// secretQueryDefinition is a definition the source must never pass on: it is the query of the
// secret mapping of webhookValidationTypes.
const secretQueryDefinition = `labels = "LEAK-jql"`

// withSecretDefinition defines secret as secretQueryDefinition.
func withSecretDefinition(s *sourceSettings) {
	s.definitions["secret"] = secretQueryDefinition
}

// webhookValidationTypes requests two issue mappings, one holding the secret query, and a
// quality signals mapping.
func webhookValidationTypes() map[string]source.MappingExtras {
	return map[string]source.MappingExtras{
		issueType:          {"issues": {}, "secret": {"jql": "${secret}"}},
		qualitySignalsType: {"quality": qualityMapping},
	}
}

func TestWebhookStartFailsWhenTheQueriesCannotBeValidated(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		handler  func(*fakeJira) http.Handler
		timeout  time.Duration
		expected string
	}{
		"a bad gateway": {
			handler: func(fake *fakeJira) http.Handler {
				return failingParseCall(fake, 1, fakeResponse{status: http.StatusBadGateway, body: `{"errorMessages":["LEAK-502"],"errors":{"jql":"LEAK-jql"}}`})
			},
			expected: "jira answered with status 502",
		},
		"a service unavailable without retry": {
			handler: func(fake *fakeJira) http.Handler {
				return failingParseCall(fake, 1, fakeResponse{status: http.StatusServiceUnavailable, body: `LEAK-503`})
			},
			expected: "jira answered with status 503",
		},
		"a timeout": {
			handler:  stallingParse,
			timeout:  200 * time.Millisecond,
			expected: "jira did not answer in time",
		},
		"a malformed answer": {
			handler: func(fake *fakeJira) http.Handler {
				return failingParseCall(fake, 1, fakeResponse{status: http.StatusOK, body: `{"queries":[{"query":"LEAK-jql"`})
			},
			expected: "the answer of jira cannot be decoded",
		},
		"a short answer": {
			handler: func(fake *fakeJira) http.Handler {
				return failingParseCall(fake, 1, fakeResponse{status: http.StatusOK, body: `{"queries":[{"query":"LEAK-jql","errors":[]}]}`})
			},
			expected: "jira did not answer for every query",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(webhookRoutes())
			options := []func(*sourceSettings){withProjects(testProjectKey, testOtherKey), withWebhookSecret, withSecretDefinition}
			if tc.timeout > 0 {
				options = append(options, func(s *sourceSettings) { s.httpTimeout = tc.timeout })
			}
			src, _ := newTestSource(t, tc.handler(fake), options...)
			ctx, logs := contextWithLogger(t)
			results := make(chan source.Data, 10)

			webhook, err := src.GetWebhook(ctx, webhookValidationTypes(), results)
			require.ErrorIs(t, err, ErrJiraSource)
			require.ErrorIs(t, err, errQueriesNotValidated)
			require.NotErrorIs(t, err, ErrRateLimited)
			assert.EqualError(t, err, "jira source: the queries of the mappings cannot be validated: "+tc.expected)
			assert.Nil(t, webhook.Handler, "no webhook is served")
			assert.Empty(t, webhook.Path)

			assertNoMarker(t, err.Error())
			assertNoMarker(t, logs.String())
			assert.NotContains(t, err.Error(), testSignalsJQL)
			assert.Empty(t, entriesWithMessage(t, logs.String(), "a mapping is invalid, it is skipped"), "no mapping is skipped")
			assert.Empty(t, issueSearches(fake), "nothing is read")
			assert.Empty(t, results)
		})
	}
}

func TestWebhookStartSkipsTheMappingsOfQueriesJiraRefuses(t *testing.T) {
	t.Parallel()

	secretQuery := "(" + secretQueryDefinition + ")"
	testCases := map[string]struct {
		routes   map[string][]fakeResponse
		skipped  []string
		expected []sent
	}{
		"an outcome with errors": {
			routes:   map[string][]fakeResponse{queryOutcomeRoute(secretQuery): {{body: `{"errors":["The value 'LEAK-jql' does not exist."]}`}}},
			skipped:  []string{"secret"},
			expected: []sent{{issueType, source.DataOperationUpsert, []string{"issues"}}},
		},
		"an outcome with warnings": {
			routes:   map[string][]fakeResponse{queryOutcomeRoute(secretQuery): {{body: `{"warnings":["LEAK-warning"]}`}}},
			skipped:  []string{"secret"},
			expected: []sent{{issueType, source.DataOperationUpsert, []string{"issues"}}},
		},
		"a refused call": {
			routes:  map[string][]fakeResponse{parseRoute: {{status: http.StatusBadRequest, body: `{"errorMessages":["The value 'LEAK-jql' does not exist."]}`}}},
			skipped: []string{"issues", "quality", "secret"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(tc.routes), webhookValidationTypes(), withSecretDefinition)
			var skipped []string
			for _, entry := range entriesWithMessage(t, h.logs.String(), "a mapping is invalid, it is skipped") {
				name, _ := entry["mapping"].(string)
				skipped = append(skipped, name)
			}
			assert.ElementsMatch(t, tc.skipped, skipped)

			h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
			assert.Equal(t, tc.expected, emissionsOf(h.emitted()))
			assertNoMarker(t, h.logs.String())
		})
	}
}

func TestSyncSkipsTheMappingsOfAFailedValidationCall(t *testing.T) {
	t.Parallel()

	// A sync validates again on its next run: a failed call skips the mappings of its queries,
	// and the sync goes on.
	routes := withRoutes(syncRoutes(), map[string][]fakeResponse{
		parseRoute: {{status: http.StatusBadGateway, body: `{"errorMessages":["Bad gateway"],"stack":"LEAK-502"}`}},
	})
	result := runSync(t, routes, map[string]source.MappingExtras{
		projectType: {"projects": {}},
		issueType:   {"issues": {}, "secret": {"jql": "${secret}"}},
	}, withProjects(testProjectKey), withSecretDefinition)

	require.ErrorIs(t, result.err, ErrJiraSource)
	require.NotErrorIs(t, result.err, errQueriesNotValidated)
	for _, expected := range []string{
		"mapping issues: the query cannot be validated: jira API returned status 502 for /jql/parse: Bad gateway",
		"mapping secret: the query cannot be validated",
	} {
		assert.ErrorContains(t, result.err, expected)
	}
	assert.Equal(t, map[string]int{projectType: 1}, countByType(result.data), "the project is still emitted")
	assert.Empty(t, issueSearches(result.fake))
	assertNoMarker(t, result.err.Error())
	assertNoMarker(t, result.logs)
}

func TestValidationFailureNamesItsCause(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		err      error
		expected string
	}{
		"an error status":    {err: &statusError{StatusCode: http.StatusInternalServerError, Path: jqlParsePath, Message: "LEAK-500"}, expected: "jira answered with status 500"},
		"a timeout":          {err: fmt.Errorf("failed to call %s: %w", jqlParsePath, context.DeadlineExceeded), expected: "jira did not answer in time"},
		"a short answer":     {err: fmt.Errorf("%w: 0 outcomes for 1 queries", errParseMismatch), expected: "jira did not answer for every query"},
		"a malformed answer": {err: fmt.Errorf("%w of %s: LEAK-json", errUndecodableResponse, jqlParsePath), expected: "the answer of jira cannot be decoded"},
		"a transport error":  {err: fmt.Errorf("failed to call %s: LEAK-connection refused", jqlParsePath), expected: "the call to jira failed"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.False(t, judgedByJira(tc.err))
			err := validationFailure(tc.err)
			require.ErrorIs(t, err, errQueriesNotValidated)
			assert.EqualError(t, err, "the queries of the mappings cannot be validated: "+tc.expected)
		})
	}

	assert.True(t, judgedByJira(&statusError{StatusCode: http.StatusBadRequest, Path: jqlParsePath}))
}
