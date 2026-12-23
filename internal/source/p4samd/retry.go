// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// maxAttempts is the number of attempts of one request, the first one included.
	maxAttempts = 5
	// maxRetryAfter is the longest Retry-After to wait for.
	maxRetryAfter  = 60 * time.Second
	initialBackoff = 1 * time.Second
	maxBackoff     = 30 * time.Second
	// The backoff is spread by a random factor between minJitterFactor and minJitterFactor plus
	// jitterSpread.
	minJitterFactor = 0.7
	jitterSpread    = 0.6
)

// retryPolicy decides how long to wait before retrying a request P4SaMD, or the gateway in front
// of it, refused for a transient reason. The sleeper and the random source are replaceable so that
// tests run without waiting.
type retryPolicy struct {
	// sleep waits for the given duration, returning early with the context error when the context
	// is done.
	sleep func(ctx context.Context, wait time.Duration) error
	// random returns a number in [0, 1), used to spread the backoff.
	random func() float64
}

// newRetryPolicy returns the policy on the real clock.
func newRetryPolicy() retryPolicy {
	return retryPolicy{sleep: sleepContext, random: rand.Float64}
}

// isRetryableStatus reports whether status is a transient refusal: rate limiting, or a gateway
// that could not reach P4SaMD.
func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// parseRetryAfter reads a Retry-After header given in seconds or as an HTTP date. It returns zero,
// so that the backoff alone applies, when the header is missing, malformed or in the past.
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil {
		return max(time.Duration(seconds)*time.Second, 0)
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(date.Sub(timeSource()), 0)
	}
	return 0
}

// backoff returns the wait before the retry that follows the given attempt, counted from 1: it
// doubles at every attempt up to maxBackoff, and is spread by a random factor.
func (p retryPolicy) backoff(attempt int) time.Duration {
	wait := initialBackoff
	for i := 1; i < attempt && wait < maxBackoff; i++ {
		wait *= 2
	}
	wait = min(wait, maxBackoff)

	return time.Duration(float64(wait) * (minJitterFactor + jitterSpread*p.random()))
}

// sleepContext waits for wait, or until ctx is done, whichever comes first.
func sleepContext(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
