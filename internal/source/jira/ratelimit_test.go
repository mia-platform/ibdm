// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rateLimited returns a 429 answer with the rate limit reason and a short Retry-After.
func rateLimited(reason string) fakeResponse {
	headers := map[string]string{"Retry-After": "1", "X-RateLimit-Limit": "my-limit-header"}
	if reason != "" {
		headers["RateLimit-Reason"] = reason
	}
	return fakeResponse{status: http.StatusTooManyRequests, headers: headers, body: tooManyBody}
}

func TestGetJSONStopsOnAnExhaustedQuota(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"jira-quota-tenant-based", "jira-quota-global-based"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(map[string][]fakeResponse{
				getRoute("/search", testQuery()): {rateLimited(reason), {body: okBody}},
			})
			src, sleeper := newTestSource(t, fake)
			ctx, logs := contextWithLogger(t)

			var out namedValue
			err := src.client.getJSON(ctx, "/search", testQuery(), &out)
			require.ErrorIs(t, err, ErrRateLimited)
			require.ErrorIs(t, handleErr(err), ErrJiraSource)
			assert.Contains(t, err.Error(), "/search")
			assert.Contains(t, err.Error(), reason)
			assert.NotContains(t, err.Error(), "my secret words")
			assert.Len(t, fake.recorded(), 1, "no further request is sent")
			assert.Empty(t, sleeper.recordedWaits(), "the quota is never waited for")

			output := logs.String()
			assert.Contains(t, output, `"@level":"info"`)
			assert.Contains(t, output, `"reason":"`+reason+`"`)
			assert.NotContains(t, output, "my-limit-header", "no other header value is logged")
			assert.NotContains(t, output, "my secret words")
			assert.NotContains(t, output, testToken)
			assert.NotContains(t, output, testEmail)
		})
	}
}

func TestGetJSONRetriesBurstAndUnknownReasons(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		reason       string
		loggedReason string
	}{
		"burst":                 {reason: "jira-burst-based", loggedReason: "jira-burst-based"},
		"unknown reason":        {reason: "jira-cost-based", loggedReason: "jira-cost-based"},
		"no reason":             {},
		"unrecognisable reason": {reason: "my secret words", loggedReason: unrecognisedReason},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(map[string][]fakeResponse{
				getRoute("/field", nil): {rateLimited(tc.reason), {body: okBody}},
			})
			src, sleeper := newTestSource(t, fake)
			ctx, logs := contextWithLogger(t)

			var out namedValue
			require.NoError(t, src.client.getJSON(ctx, "/field", nil, &out))
			assert.Equal(t, "my-field", out.Name)
			assert.Len(t, fake.recorded(), 2)
			assert.Equal(t, []time.Duration{2 * time.Second}, sleeper.recordedWaits())

			output := logs.String()
			assert.Contains(t, output, "rate limiting")
			assert.Contains(t, output, `"reason":"`+tc.loggedReason+`"`)
			assert.NotContains(t, output, "my secret words")
			assert.NotContains(t, output, "my-limit-header", "no other header value is logged")
		})
	}
}

func TestGetJSONQuotaThroughTheGateway(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/field", nil): {rateLimited("jira-quota-tenant-based"), {body: okBody}},
	})
	src, _ := newTestSource(t, http.StripPrefix(testGatewayPrefix, fake), withScopedToken)

	var out namedValue
	err := src.client.getJSON(t.Context(), "/field", nil, &out)
	require.ErrorIs(t, err, ErrRateLimited)
	assert.Len(t, fake.recorded(), 1)
}
