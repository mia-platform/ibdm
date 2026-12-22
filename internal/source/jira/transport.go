// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"math"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/info"
)

const (
	headerAuthorization = "Authorization"
	headerAccept        = "Accept"
	headerContentType   = "Content-Type"
	headerUserAgent     = "User-Agent"
	headerRetryAfter    = "Retry-After"
	// headerRateLimitReason names the limit that refused a request with a 429.
	headerRateLimitReason = "RateLimit-Reason"

	bearerPrefix    = "Bearer "
	mediaTypeJSON   = "application/json"
	initialBackoff  = 2 * time.Second
	maxBackoff      = 30 * time.Second
	minJitterFactor = 0.7
	jitterSpread    = 0.6

	// maxDuration is the longest representable duration.
	maxDuration = time.Duration(math.MaxInt64)

	// quotaReasonPrefix starts the rate limit reasons of an exhausted quota, which resets only at
	// the end of its window, too late to wait for: jira-quota-global-based and
	// jira-quota-tenant-based.
	quotaReasonPrefix = "jira-quota-"
	// unrecognisedReason replaces a rate limit reason that does not look like one, so that an
	// unexpected header value never reaches a log line or an error.
	unrecognisedReason = "unrecognised"
)

// rateLimitReasonPattern is the form of the rate limit reasons Jira Cloud sends, such as
// jira-burst-based.
var rateLimitReasonPattern = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// authTransport authenticates every request with the credentials of auth and asks for JSON on
// behalf of ibdm: HTTP basic with the email and the API token for authMethodAPIToken, the token
// as a bearer token for authMethodScopedToken. It is the only place where the email and the token
// are revealed.
type authTransport struct {
	auth authSettings
	base http.RoundTripper
}

// RoundTrip implements http.RoundTripper. The request is cloned, as the interface requires the
// original request to be left untouched.
func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	authenticated := req.Clone(req.Context())
	if t.auth.method == authMethodScopedToken {
		authenticated.Header.Set(headerAuthorization, bearerPrefix+t.auth.token.reveal())
	} else {
		authenticated.SetBasicAuth(t.auth.email.reveal(), t.auth.token.reveal())
	}
	authenticated.Header.Set(headerAccept, mediaTypeJSON)
	authenticated.Header.Set(headerUserAgent, userAgent())

	return t.base.RoundTrip(authenticated)
}

// userAgent returns the User-Agent header sent with every request.
func userAgent() string {
	return info.AppName + "/" + info.Version
}

// retryPolicy decides whether and how long to wait before retrying a request Jira refused
// because of rate limiting. The clock, the sleeper and the random source are replaceable so that
// tests run without waiting.
type retryPolicy struct {
	// maxAttempts is the number of attempts of one request, the first one included.
	maxAttempts int
	// maxWait is the longest Retry-After to wait for.
	maxWait time.Duration
	// now returns the current time, used to read a Retry-After given as an HTTP date.
	now func() time.Time
	// sleep waits for the given duration, returning early with the context error when the
	// context is done.
	sleep func(ctx context.Context, wait time.Duration) error
	// random returns a number in [0, 1), used to spread the backoff.
	random func() float64
}

// newRetryPolicy returns the policy configured by retry, on the real clock.
func newRetryPolicy(retry retrySettings) retryPolicy {
	return retryPolicy{
		maxAttempts: retry.maxAttempts,
		maxWait:     retry.maxWait,
		now:         time.Now,
		sleep:       sleepContext,
		random:      rand.Float64,
	}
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

// retryAfter returns the wait Jira asks for in resp when the response is retryable: every 429,
// and a 503 only when it carries a Retry-After header. A 429 without a usable Retry-After returns
// a zero wait: the backoff alone applies.
func (p retryPolicy) retryAfter(resp *http.Response) (time.Duration, bool) {
	wait, hasHeader := p.parseRetryAfter(resp.Header.Get(headerRetryAfter))

	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return wait, true
	case http.StatusServiceUnavailable:
		return wait, hasHeader
	default:
		return 0, false
	}
}

// rateLimitReason returns the reason Jira gives for refusing resp with a 429, empty when it is
// another status or gives none. A value that does not look like a reason is reported as
// unrecognisedReason.
func rateLimitReason(resp *http.Response) string {
	if resp.StatusCode != http.StatusTooManyRequests {
		return ""
	}

	reason := strings.TrimSpace(resp.Header.Get(headerRateLimitReason))
	switch {
	case reason == "":
		return ""
	case !rateLimitReasonPattern.MatchString(reason):
		return unrecognisedReason
	default:
		return reason
	}
}

// isQuotaReason reports whether reason names an exhausted quota rather than a burst limit. Any
// other reason, unknown ones included, is treated as a burst limit and retried.
func isQuotaReason(reason string) bool {
	return strings.HasPrefix(reason, quotaReasonPrefix)
}

// parseRetryAfter reads a Retry-After header, either a number of seconds or an HTTP date. A date
// in the past is a zero wait. It reports false when the header is missing or malformed.
func (p retryPolicy) parseRetryAfter(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}

	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 {
			return 0, false
		}
		if seconds > int64(maxDuration/time.Second) {
			return maxDuration, true
		}
		return time.Duration(seconds) * time.Second, true
	}

	date, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	return max(date.Sub(p.now()), 0), true
}

// backoff returns the wait before the retry that follows the given attempt, counted from 1: 2s
// doubling at every attempt up to 30s, spread by a random factor between 0.7 and 1.3.
func (p retryPolicy) backoff(attempt int) time.Duration {
	wait := initialBackoff
	for i := 1; i < attempt && wait < maxBackoff; i++ {
		wait *= 2
	}
	wait = min(wait, maxBackoff)

	factor := minJitterFactor + jitterSpread*p.random()
	return time.Duration(float64(wait) * factor)
}
