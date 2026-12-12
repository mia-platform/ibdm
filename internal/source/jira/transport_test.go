// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/info"
)

// roundTripperFunc adapts a function to http.RoundTripper.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestAuthTransport(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		auth                  authSettings
		expectedAuthorization string
	}{
		"api token with http basic": {
			auth:                  testAuth(),
			expectedAuthorization: "Basic " + base64.StdEncoding.EncodeToString([]byte(testEmail+":"+testToken)),
		},
		"scoped token as a bearer token": {
			auth:                  newScopedTokenAuth(testCloudID, newCredential(testToken)),
			expectedAuthorization: "Bearer " + testToken,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var sent *http.Request
			transport := &authTransport{
				auth: tc.auth,
				base: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					sent = req
					return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
				}),
			}

			original := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.atlassian.net/rest/api/2/field", nil)
			resp, err := transport.RoundTrip(original)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			require.NotNil(t, sent)
			assert.Equal(t, tc.expectedAuthorization, sent.Header.Get("Authorization"))
			assert.Equal(t, "application/json", sent.Header.Get("Accept"))
			assert.Equal(t, info.AppName+"/"+info.Version, sent.Header.Get("User-Agent"))
			assert.Empty(t, original.Header.Get("Authorization"), "the original request is left untouched")
			assert.NotContains(t, sent.URL.String(), testToken, "the credentials never go in the URL")
			assert.NotContains(t, sent.URL.String(), testEmail, "the credentials never go in the URL")
		})
	}
}

func TestRequestsThroughTheGateway(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{getRoute("/field", nil): {{body: `{"name":"my-field"}`}}})
	var paths []string
	gateway := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		http.StripPrefix(testGatewayPrefix, fake).ServeHTTP(w, r)
	})
	src, _ := newTestSource(t, gateway, withScopedToken)

	var out struct {
		Name string `json:"name"`
	}
	require.NoError(t, src.client.getJSON(t.Context(), "/field", nil, &out))
	assert.Equal(t, "my-field", out.Name)
	assert.Equal(t, []string{"/ex/jira/" + testCloudID + "/rest/api/2/field"}, paths)

	requests := fake.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, "Bearer "+testToken, requests[0].header.Get("Authorization"))
	_, _, basic := (&http.Request{Header: requests[0].header}).BasicAuth()
	assert.False(t, basic, "no email is sent with a scoped token")
	assert.Equal(t, siteRef{key: "example.atlassian.net", url: testCloudSiteURL}, src.site, "the site is still the site URL")
}

func TestRateLimitReason(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		status   int
		reason   string
		expected string
	}{
		"burst":                 {status: http.StatusTooManyRequests, reason: "jira-burst-based", expected: "jira-burst-based"},
		"tenant quota":          {status: http.StatusTooManyRequests, reason: "jira-quota-tenant-based", expected: "jira-quota-tenant-based"},
		"with spaces":           {status: http.StatusTooManyRequests, reason: " jira-quota-global-based ", expected: "jira-quota-global-based"},
		"missing":               {status: http.StatusTooManyRequests},
		"unexpected characters": {status: http.StatusTooManyRequests, reason: "my secret words", expected: unrecognisedReason},
		"too long":              {status: http.StatusTooManyRequests, reason: strings.Repeat("a", 65), expected: unrecognisedReason},
		"not a 429":             {status: http.StatusServiceUnavailable, reason: "jira-quota-tenant-based"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resp := &http.Response{StatusCode: tc.status, Header: http.Header{}}
			if tc.reason != "" {
				resp.Header.Set("RateLimit-Reason", tc.reason)
			}
			assert.Equal(t, tc.expected, rateLimitReason(resp))
		})
	}
}

func TestIsQuotaReason(t *testing.T) {
	t.Parallel()

	assert.True(t, isQuotaReason("jira-quota-tenant-based"))
	assert.True(t, isQuotaReason("jira-quota-global-based"))
	assert.False(t, isQuotaReason("jira-burst-based"))
	assert.False(t, isQuotaReason("jira-per-issue-on-write"))
	assert.False(t, isQuotaReason("jira-cost-based"), "an unknown reason is treated as a burst")
	assert.False(t, isQuotaReason(unrecognisedReason))
	assert.False(t, isQuotaReason(""))
}

func testRetryPolicy() retryPolicy {
	return retryPolicy{
		maxAttempts: defaultRetryMaxAttempts,
		maxWait:     defaultRetryMaxWait,
		now:         func() time.Time { return testFixedTime },
		random:      func() float64 { return 0.5 },
	}
}

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		value      string
		expected   time.Duration
		expectedOK bool
	}{
		"missing":               {value: ""},
		"blank":                 {value: "  "},
		"seconds":               {value: "5", expected: 5 * time.Second, expectedOK: true},
		"seconds with spaces":   {value: " 7 ", expected: 7 * time.Second, expectedOK: true},
		"zero seconds":          {value: "0", expected: 0, expectedOK: true},
		"negative seconds":      {value: "-1"},
		"huge seconds":          {value: "99999999999999999", expected: maxDuration, expectedOK: true},
		"fractional seconds":    {value: "1.5"},
		"malformed":             {value: "soon"},
		"http date in future":   {value: testFixedTime.Add(3 * time.Second).Format(http.TimeFormat), expected: 3 * time.Second, expectedOK: true},
		"http date in the past": {value: testFixedTime.Add(-time.Hour).Format(http.TimeFormat), expected: 0, expectedOK: true},
		"rfc 850 date":          {value: testFixedTime.Add(time.Minute).Format(time.RFC850), expected: time.Minute, expectedOK: true},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wait, ok := testRetryPolicy().parseRetryAfter(tc.value)
			assert.Equal(t, tc.expectedOK, ok)
			assert.Equal(t, tc.expected, wait)
		})
	}
}

func TestRetryAfterByStatus(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		status            int
		retryAfter        string
		expectedWait      time.Duration
		expectedRetryable bool
	}{
		"429 with retry after":         {status: http.StatusTooManyRequests, retryAfter: "4", expectedWait: 4 * time.Second, expectedRetryable: true},
		"429 without retry after":      {status: http.StatusTooManyRequests, expectedRetryable: true},
		"429 with malformed header":    {status: http.StatusTooManyRequests, retryAfter: "soon", expectedRetryable: true},
		"503 with retry after":         {status: http.StatusServiceUnavailable, retryAfter: "4", expectedWait: 4 * time.Second, expectedRetryable: true},
		"503 without retry after":      {status: http.StatusServiceUnavailable},
		"503 with malformed header":    {status: http.StatusServiceUnavailable, retryAfter: "soon"},
		"500 with retry after":         {status: http.StatusInternalServerError, retryAfter: "4"},
		"502 without retry after":      {status: http.StatusBadGateway},
		"401 is not retried":           {status: http.StatusUnauthorized},
		"404 with retry after ignored": {status: http.StatusNotFound, retryAfter: "4"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resp := &http.Response{StatusCode: tc.status, Header: http.Header{}}
			if tc.retryAfter != "" {
				resp.Header.Set("Retry-After", tc.retryAfter)
			}

			wait, retryable := testRetryPolicy().retryAfter(resp)
			assert.Equal(t, tc.expectedRetryable, retryable)
			if tc.expectedRetryable {
				assert.Equal(t, tc.expectedWait, wait)
			}
		})
	}
}

func TestBackoff(t *testing.T) {
	t.Parallel()

	t.Run("doubles up to the maximum", func(t *testing.T) {
		t.Parallel()

		policy := testRetryPolicy()
		expected := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second, 30 * time.Second}
		for i, want := range expected {
			assert.Equal(t, want, policy.backoff(i+1), "attempt %d", i+1)
		}
		assert.Equal(t, 30*time.Second, policy.backoff(1000))
	})

	t.Run("jitter stays between 0.7 and 1.3", func(t *testing.T) {
		t.Parallel()

		policy := testRetryPolicy()
		policy.random = func() float64 { return 0 }
		assert.Equal(t, 1400*time.Millisecond, policy.backoff(1))
		assert.Equal(t, 21*time.Second, policy.backoff(10))

		policy.random = func() float64 { return 0.9999999999 }
		assert.InDelta(t, float64(2600*time.Millisecond), float64(policy.backoff(1)), float64(time.Millisecond))
		assert.InDelta(t, float64(39*time.Second), float64(policy.backoff(10)), float64(time.Millisecond))
	})
}

func TestNewRetryPolicy(t *testing.T) {
	t.Parallel()

	policy := newRetryPolicy(retrySettings{maxAttempts: 3, maxWait: time.Minute})
	assert.Equal(t, 3, policy.maxAttempts)
	assert.Equal(t, time.Minute, policy.maxWait)
	for range 100 {
		wait := policy.backoff(1)
		assert.GreaterOrEqual(t, wait, 1400*time.Millisecond)
		assert.LessOrEqual(t, wait, 2600*time.Millisecond)
	}
	assert.WithinDuration(t, time.Now(), policy.now(), time.Minute)
	require.NoError(t, policy.sleep(t.Context(), 0))
}

func TestSleepContext(t *testing.T) {
	t.Parallel()

	t.Run("waits for the duration", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, sleepContext(t.Context(), time.Millisecond))
	})

	t.Run("returns when the context is done", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		start := time.Now()
		err := sleepContext(ctx, time.Hour)
		require.ErrorIs(t, err, context.Canceled)
		assert.Less(t, time.Since(start), 5*time.Second)
	})
}
