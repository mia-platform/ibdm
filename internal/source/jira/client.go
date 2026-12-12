// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
)

// client reads the REST API of one Jira Cloud site. At most cap(slots) requests are in flight at once,
// and the requests Jira refuses because of rate limiting are retried following retry.
type client struct {
	// apiRoot is the root URL of the REST API, without trailing slash.
	apiRoot string
	// authMethod is the way the credentials are sent, which the connection check names when
	// they are refused.
	authMethod authMethod
	httpClient *http.Client
	// slots is the semaphore bounding the requests in flight: a request holds one slot while it
	// runs and reads its body, and gives it back while it waits for a retry.
	slots    chan struct{}
	retry    retryPolicy
	pageSize int
}

// newClient returns the client configured by s, which must be valid.
func newClient(s settings) *client {
	return &client{
		apiRoot:    s.apiRoot(),
		authMethod: s.auth.method,
		httpClient: &http.Client{
			Timeout:   s.httpTimeout,
			Transport: &authTransport{auth: s.auth, base: http.DefaultTransport},
		},
		slots:    make(chan struct{}, s.maxConcurrency),
		retry:    newRetryPolicy(s.retry),
		pageSize: s.pageSize,
	}
}

// getJSON executes a GET request for path, relative to the API root, with query, and decodes the
// JSON body into target. A request refused because of rate limiting is retried, unless Jira says
// a quota is exhausted. Errors name path, never the query.
func (c *client) getJSON(ctx context.Context, path string, query url.Values, target any) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	for attempt := 1; ; attempt++ {
		hint, err := c.attempt(ctx, path, query, target)
		if err == nil {
			return nil
		}
		if !hint.retryable {
			return err
		}

		if isQuotaReason(hint.reason) {
			log.Info("jira refused the request because a rate limit quota is exhausted, stopping", "path", path, "reason", hint.reason)
			return fmt.Errorf("%w: %s was refused because a quota of the site is exhausted (%s)", ErrRateLimited, path, hint.reason)
		}
		if hint.wait > c.retry.maxWait {
			return fmt.Errorf("%w: %s asks to retry after %s, longer than the maximum wait of %s", ErrRateLimited, path, hint.wait, c.retry.maxWait)
		}
		if attempt >= c.retry.maxAttempts {
			return fmt.Errorf("giving up on %s after %d attempts: %w", path, attempt, err)
		}

		wait := max(hint.wait, c.retry.backoff(attempt))
		if code, ok := statusCode(err); ok && code == http.StatusTooManyRequests {
			log.Info("jira is rate limiting the requests, retrying", "path", path, "reason", hint.reason, "attempt", attempt, "wait", wait.String())
		} else {
			log.Debug("jira is unavailable, retrying", "path", path, "attempt", attempt, "wait", wait.String())
		}

		if err := c.retry.sleep(ctx, wait); err != nil {
			return fmt.Errorf("waiting to retry %s: %w", path, err)
		}
	}
}

// retryHint is what a refused response says about retrying it.
type retryHint struct {
	// retryable tells whether the request may be retried.
	retryable bool
	// wait is the wait Jira asks for, zero when it asks for none.
	wait time.Duration
	// reason is the rate limit reason of a 429, empty when Jira gives none.
	reason string
}

// attempt executes one GET request for path while holding a slot of the semaphore. On a
// response that may be retried it returns its status error and what the response says about
// retrying it.
func (c *client) attempt(ctx context.Context, path string, query url.Values, target any) (retryHint, error) {
	if err := c.acquire(ctx); err != nil {
		return retryHint{}, fmt.Errorf("waiting to call %s: %w", path, err)
	}
	defer c.release()

	rawURL := c.apiRoot + path
	if len(query) > 0 {
		rawURL += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return retryHint{}, fmt.Errorf("failed to create request for %s", path)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return retryHint{}, fmt.Errorf("failed to call %s: %w", path, withoutURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		wait, retryable := c.retry.retryAfter(resp)
		return retryHint{retryable: retryable, wait: wait, reason: rateLimitReason(resp)}, newStatusError(resp, path)
	}

	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return retryHint{}, fmt.Errorf("failed to decode the response of %s: %w", path, withoutURL(err))
	}

	return retryHint{}, nil
}

// acquire takes a slot of the semaphore, or returns the context error when ctx is done first.
func (c *client) acquire(ctx context.Context) error {
	select {
	case c.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release gives back a slot of the semaphore.
func (c *client) release() {
	<-c.slots
}

// withoutURL drops the request URL that the HTTP client adds to its errors, since the URL carries
// the query. The cause is kept, so a timeout still matches context.DeadlineExceeded.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
