// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	okBody       = `{"name":"my-field"}`
	tooManyBody  = `{"errorMessages":["Too many requests"]}`
	testJQLParam = "jql"
)

// testQuery returns a query carrying testJQL, to prove it never reaches an error or a log line.
func testQuery() url.Values {
	return url.Values{testJQLParam: []string{testJQL}}
}

type namedValue struct {
	Name string `json:"name"`
}

func TestGetJSONSendsAuthenticatedRequest(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/field", nil): {{body: okBody}},
	})
	src, _ := newTestSource(t, fake)

	var out namedValue
	require.NoError(t, src.client.getJSON(t.Context(), "/field", nil, &out))
	assert.Equal(t, "my-field", out.Name)

	requests := fake.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, http.MethodGet, requests[0].method)
	assert.Equal(t, "/rest/api/2/field", requests[0].path)
	email, token, ok := (&http.Request{Header: requests[0].header}).BasicAuth()
	require.True(t, ok, "the credentials are sent with HTTP basic")
	assert.Equal(t, testEmail, email)
	assert.Equal(t, testToken, token)
	assert.Equal(t, "application/json", requests[0].header.Get("Accept"))
	assert.NotEmpty(t, requests[0].header.Get("User-Agent"))
}

func TestGetJSONWithWrongTokenIsRefused(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/field", nil): {{body: okBody}},
	})
	src, _ := newTestSource(t, fake, func(s *sourceSettings) { s.auth.token = newCredential("my-other-token") })

	var out namedValue
	err := src.client.getJSON(t.Context(), "/field", nil, &out)
	code, ok := statusCode(err)
	require.True(t, ok)
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.NotContains(t, err.Error(), "my-other-token")
	assert.Empty(t, fake.recorded(), "the fake records only authenticated requests")
}

func TestGetJSONRetries(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		responses     []fakeResponse
		maxAttempts   int
		expectedWaits []time.Duration
		expectedCalls int
	}{
		"429 with retry after in seconds then success": {
			responses: []fakeResponse{
				{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "5"}, body: tooManyBody},
				{body: okBody},
			},
			expectedWaits: []time.Duration{5 * time.Second},
			expectedCalls: 2,
		},
		"429 with retry after as http date then success": {
			responses: []fakeResponse{
				{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": testFixedTime.Add(3 * time.Second).Format(http.TimeFormat)}},
				{body: okBody},
			},
			expectedWaits: []time.Duration{3 * time.Second},
			expectedCalls: 2,
		},
		"429 with retry after shorter than the backoff waits for the backoff": {
			responses: []fakeResponse{
				{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "1"}},
				{body: okBody},
			},
			expectedWaits: []time.Duration{2 * time.Second},
			expectedCalls: 2,
		},
		"429 without retry after retried with backoff": {
			responses: []fakeResponse{
				{status: http.StatusTooManyRequests, body: tooManyBody},
				{status: http.StatusTooManyRequests, body: tooManyBody},
				{status: http.StatusTooManyRequests, body: tooManyBody},
				{body: okBody},
			},
			expectedWaits: []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second},
			expectedCalls: 4,
		},
		"503 with retry after then success": {
			responses: []fakeResponse{
				{status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "10"}},
				{body: okBody},
			},
			expectedWaits: []time.Duration{10 * time.Second},
			expectedCalls: 2,
		},
		"single attempt allowed is never retried": {
			responses:     []fakeResponse{{status: http.StatusTooManyRequests}, {body: okBody}},
			maxAttempts:   1,
			expectedCalls: 1,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(map[string][]fakeResponse{getRoute("/field", nil): tc.responses})
			src, sleeper := newTestSource(t, fake, func(s *sourceSettings) {
				if tc.maxAttempts > 0 {
					s.retry.maxAttempts = tc.maxAttempts
				}
			})

			var out namedValue
			err := src.client.getJSON(t.Context(), "/field", nil, &out)
			if tc.maxAttempts == 1 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, "my-field", out.Name)
			}
			assert.Equal(t, tc.expectedWaits, sleeper.recordedWaits())
			assert.Len(t, fake.recorded(), tc.expectedCalls)
		})
	}
}

func TestGetJSONAttemptsExhausted(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", testQuery()): {{status: http.StatusTooManyRequests, body: tooManyBody}},
	})
	src, sleeper := newTestSource(t, fake, func(s *sourceSettings) { s.retry.maxAttempts = 3 })

	var out namedValue
	err := src.client.getJSON(t.Context(), "/search", testQuery(), &out)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrRateLimited)
	code, ok := statusCode(err)
	require.True(t, ok)
	assert.Equal(t, http.StatusTooManyRequests, code)
	assert.Contains(t, err.Error(), "after 3 attempts")
	assert.NotContains(t, err.Error(), "my secret words")
	assert.Len(t, fake.recorded(), 3)
	assert.Equal(t, []time.Duration{2 * time.Second, 4 * time.Second}, sleeper.recordedWaits())
}

func TestGetJSONRetryAfterAboveMaximumWait(t *testing.T) {
	t.Parallel()

	testCases := map[string]fakeResponse{
		"429": {status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "120"}},
		"503": {status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "120"}},
		"429 with a far http date": {
			status:  http.StatusTooManyRequests,
			headers: map[string]string{"Retry-After": testFixedTime.Add(time.Hour).Format(http.TimeFormat)},
		},
	}

	for name, response := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(map[string][]fakeResponse{
				getRoute("/search", testQuery()): {response, {body: okBody}},
			})
			src, sleeper := newTestSource(t, fake)

			var out namedValue
			err := src.client.getJSON(t.Context(), "/search", testQuery(), &out)
			require.ErrorIs(t, err, ErrRateLimited)
			assert.Contains(t, err.Error(), "/search")
			assert.NotContains(t, err.Error(), "my secret words")
			assert.Len(t, fake.recorded(), 1, "no further request is sent")
			assert.Empty(t, sleeper.recordedWaits())
			require.ErrorIs(t, handleErr(err), ErrJiraSource)
		})
	}
}

func TestGetJSONNotRetried(t *testing.T) {
	t.Parallel()

	testCases := map[string]fakeResponse{
		"503 without retry after":   {status: http.StatusServiceUnavailable},
		"500 with retry after":      {status: http.StatusInternalServerError, headers: map[string]string{"Retry-After": "1"}},
		"404":                       {status: http.StatusNotFound},
		"401 from the site":         {status: http.StatusUnauthorized},
		"403 with a jira message":   {status: http.StatusForbidden, body: `{"errorMessages":["no permission"]}`},
		"400 with jira error count": {status: http.StatusBadRequest, body: `{"errorMessages":["bad"]}`},
	}

	for name, response := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(map[string][]fakeResponse{
				getRoute("/field", nil): {response, {body: okBody}},
			})
			src, sleeper := newTestSource(t, fake)

			var out namedValue
			err := src.client.getJSON(t.Context(), "/field", nil, &out)
			code, ok := statusCode(err)
			require.True(t, ok)
			assert.Equal(t, response.status, code)
			assert.Len(t, fake.recorded(), 1)
			assert.Empty(t, sleeper.recordedWaits())
		})
	}
}

func TestGetJSONCancelledDuringWait(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/field", nil): {{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "50"}}},
	})
	src, _ := newTestSource(t, fake)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	waiting := make(chan struct{})
	src.client.retry.sleep = func(ctx context.Context, wait time.Duration) error {
		close(waiting)
		return sleepContext(ctx, wait)
	}
	go func() {
		<-waiting
		cancel()
	}()

	start := time.Now()
	var out namedValue
	err := src.client.getJSON(ctx, "/field", nil, &out)
	assert.Less(t, time.Since(start), 10*time.Second, "the wait returns promptly")
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, isCanceled(err))
	require.NoError(t, handleErr(err), "a cancellation is a normal shutdown")
	assert.Len(t, fake.recorded(), 1)
}

func TestGetJSONCancelledBeforeASlotIsFree(t *testing.T) {
	t.Parallel()

	src, _ := newTestSource(t, newFakeJira(nil), func(s *sourceSettings) { s.maxConcurrency = 1 })
	src.client.slots <- struct{}{}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var out namedValue
	err := src.client.getJSON(ctx, "/field", nil, &out)
	require.ErrorIs(t, err, context.Canceled)
	assert.NoError(t, handleErr(err))
}

func TestGetJSONLogsRateLimiting(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/search", testQuery()): {
			{status: http.StatusTooManyRequests, body: tooManyBody},
			{status: http.StatusServiceUnavailable, headers: map[string]string{"Retry-After": "1"}},
			{body: okBody},
		},
	})
	src, _ := newTestSource(t, fake)
	ctx, logs := contextWithLogger(t)

	var out namedValue
	require.NoError(t, src.client.getJSON(ctx, "/search", testQuery(), &out))

	output := logs.String()
	assert.Contains(t, output, `"@level":"info"`)
	assert.Contains(t, output, "rate limiting")
	assert.Contains(t, output, `"path":"/search"`)
	assert.Contains(t, output, "unavailable")
	assert.NotContains(t, output, "my secret words")
	assert.NotContains(t, output, testJQLParam+"=")
	assert.NotContains(t, output, testToken)
}

func TestGetJSONPeakConcurrency(t *testing.T) {
	t.Parallel()

	const maxConcurrency = 2
	const requests = 6

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/field", nil): {{body: okBody}},
	})
	fake.hold = make(chan struct{})
	src, _ := newTestSource(t, fake, func(s *sourceSettings) { s.maxConcurrency = maxConcurrency })

	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for range requests {
		wg.Go(func() {
			var out namedValue
			errs <- src.client.getJSON(t.Context(), "/field", nil, &out)
		})
	}

	require.Eventually(t, func() bool { return fake.currentInFlight() == maxConcurrency }, 5*time.Second, time.Millisecond)
	close(fake.hold)
	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, maxConcurrency, fake.peakInFlight())
	assert.Len(t, fake.recorded(), requests)
}

func TestGetJSONReleasesTheSlotWhileWaiting(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/serverInfo", nil): {
			{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "1"}},
			{body: `{"name":"my-server"}`},
		},
		getRoute("/field", nil): {{body: okBody}},
	})
	src, _ := newTestSource(t, fake, func(s *sourceSettings) { s.maxConcurrency = 1 })

	// While the first request waits to retry, a second request must get the only slot.
	var otherErr error
	src.client.retry.sleep = func(ctx context.Context, _ time.Duration) error {
		otherCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var out namedValue
		otherErr = src.client.getJSON(otherCtx, "/field", nil, &out)
		return nil
	}

	var out namedValue
	require.NoError(t, src.client.getJSON(t.Context(), "/serverInfo", nil, &out))
	require.NoError(t, otherErr)
	assert.Equal(t, "my-server", out.Name)
	assert.Equal(t, []string{"/rest/api/2/serverInfo", "/rest/api/2/field", "/rest/api/2/serverInfo"}, fake.paths())
}

func TestGetJSONStatusErrors(t *testing.T) {
	t.Parallel()

	longMessage := strings.Repeat("é", 2*maxErrorMessageSize)

	testCases := map[string]struct {
		response        fakeResponse
		expectedMessage string
		expectedInError []string
		notInError      []string
	}{
		"400 keeps only the error count": {
			response:        fakeResponse{status: http.StatusBadRequest, body: `{"errorMessages":["Error in the JQL Query: my secret words"],"errors":{"jql":"my secret words"}}`},
			expectedMessage: "invalid request (2 errors)",
			notInError:      []string{"my secret words", "JQL Query"},
		},
		"400 with one error": {
			response:        fakeResponse{status: http.StatusBadRequest, body: `{"errorMessages":["my secret words"]}`},
			expectedMessage: "invalid request (1 error)",
			notInError:      []string{"my secret words"},
		},
		"400 without jira messages": {
			response:        fakeResponse{status: http.StatusBadRequest, body: `my secret words`},
			expectedMessage: "",
			notInError:      []string{"my secret words"},
		},
		"400 with an empty error collection": {
			response:        fakeResponse{status: http.StatusBadRequest, body: `{"errorMessages":[]}`},
			expectedMessage: "invalid request",
		},
		"403 keeps the jira messages": {
			response:        fakeResponse{status: http.StatusForbidden, body: `{"errorMessages":["first",""],"errors":{"b":"second","a":"third","c":""}}`},
			expectedMessage: "first; a: third; b: second",
			expectedInError: []string{"permission denied", "/search", "status 403"},
		},
		"401 is an authentication failure": {
			response:        fakeResponse{status: http.StatusUnauthorized, body: `{"errorMessages":["expired"]}`},
			expectedMessage: "expired",
			expectedInError: []string{"authentication failed"},
		},
		"500 with an html page leaves the body out": {
			response:        fakeResponse{status: http.StatusInternalServerError, body: `<html>my secret words</html>`},
			expectedMessage: "",
			notInError:      []string{"my secret words", "html"},
		},
		"long message is bounded": {
			response:        fakeResponse{status: http.StatusNotFound, body: `{"errorMessages":["` + longMessage + `"]}`},
			expectedMessage: longMessage[:maxErrorMessageSize],
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(map[string][]fakeResponse{
				getRoute("/search", testQuery()): {tc.response},
			})
			src, _ := newTestSource(t, fake)

			var out namedValue
			err := src.client.getJSON(t.Context(), "/search", testQuery(), &out)
			var statusErr *statusError
			require.ErrorAs(t, err, &statusErr)
			assert.Equal(t, tc.response.status, statusErr.StatusCode)
			assert.Equal(t, "/search", statusErr.Path)
			assert.Equal(t, tc.expectedMessage, statusErr.Message)
			assert.LessOrEqual(t, len(statusErr.Message), maxErrorMessageSize)
			for _, expected := range tc.expectedInError {
				assert.Contains(t, err.Error(), expected)
			}
			for _, unexpected := range append(tc.notInError, testJQLParam+"=", testToken) {
				assert.NotContains(t, err.Error(), unexpected)
			}
		})
	}
}

func TestGetJSONTransportErrorsLeaveTheQueryOut(t *testing.T) {
	t.Parallel()

	t.Run("unreachable site", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.NotFoundHandler())
		server.Close()

		src, err := newSource(newSettings(server.URL, testAuth(), testProjectKey))
		require.NoError(t, err)

		var out namedValue
		err = src.client.getJSON(t.Context(), "/search", testQuery(), &out)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "/search")
		assert.NotContains(t, err.Error(), "my secret words")
		assert.NotContains(t, err.Error(), testJQLParam+"=")
		assert.NotContains(t, err.Error(), server.URL)
	})

	t.Run("client timeout is a failure", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(map[string][]fakeResponse{
			getRoute("/search", testQuery()): {{body: okBody}},
		})
		fake.hold = make(chan struct{})
		t.Cleanup(func() { close(fake.hold) })
		src, _ := newTestSource(t, fake, func(s *sourceSettings) { s.httpTimeout = 50 * time.Millisecond })

		var out namedValue
		err := src.client.getJSON(t.Context(), "/search", testQuery(), &out)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NotContains(t, err.Error(), "my secret words")
		assert.NotContains(t, err.Error(), testJQLParam+"=")
		require.ErrorIs(t, handleErr(err), ErrJiraSource, "a timeout is not a cancellation")
	})
}

func TestGetJSONDecodeError(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/field", nil): {{body: `{not json`}},
	})
	src, _ := newTestSource(t, fake)

	var out namedValue
	err := src.client.getJSON(t.Context(), "/field", nil, &out)
	require.ErrorContains(t, err, "failed to decode the response of /field")
}

func TestGetJSONInvalidRequest(t *testing.T) {
	t.Parallel()

	c := newClient(newSettings("https://jira.example.com", testAuth()))
	c.apiRoot = "https://jira.example.com\x7f"

	var out json.RawMessage
	err := c.getJSON(t.Context(), "/field", testQuery(), &out)
	require.ErrorContains(t, err, "failed to create request for /field")
	assert.NotContains(t, err.Error(), "my secret words")
}

func TestTruncateUTF8(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "short", truncateUTF8("short", 10))
	assert.Equal(t, "ab", truncateUTF8("abé", 3), "a multi-byte character is never cut")
	assert.Equal(t, "abé", truncateUTF8("abé!", 4))
	assert.Empty(t, truncateUTF8("é", 1))
}
