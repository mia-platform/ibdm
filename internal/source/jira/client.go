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

// client reads the REST API of one Jira site. At most cap(slots) requests are in flight at once,
// and the requests Jira refuses because of rate limiting are retried following retry.
type client struct {
	// apiRoot is the root URL of the REST API, without trailing slash.
	apiRoot    string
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
		apiRoot: apiRoot(s.baseURL),
		httpClient: &http.Client{
			Timeout:   s.httpTimeout,
			Transport: &authTransport{token: s.token, base: http.DefaultTransport},
		},
		slots:    make(chan struct{}, s.maxConcurrency),
		retry:    newRetryPolicy(s.retry),
		pageSize: s.pageSize,
	}
}

// getJSON executes a GET request for path, relative to the API root, with query, and decodes the
// JSON body into target. A request refused because of rate limiting is retried. Errors name path,
// never the query.
func (c *client) getJSON(ctx context.Context, path string, query url.Values, target any) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	for attempt := 1; ; attempt++ {
		wait, retryable, err := c.attempt(ctx, path, query, target)
		if err == nil {
			return nil
		}
		if !retryable {
			return err
		}

		if wait > c.retry.maxWait {
			return fmt.Errorf("%w: %s asks to retry after %s, longer than the maximum wait of %s", ErrRateLimited, path, wait, c.retry.maxWait)
		}
		if attempt >= c.retry.maxAttempts {
			return fmt.Errorf("giving up on %s after %d attempts: %w", path, attempt, err)
		}

		wait = max(wait, c.retry.backoff(attempt))
		if code, ok := statusCode(err); ok && code == http.StatusTooManyRequests {
			log.Info("jira is rate limiting the requests, retrying", "path", path, "attempt", attempt, "wait", wait.String())
		} else {
			log.Debug("jira is unavailable, retrying", "path", path, "attempt", attempt, "wait", wait.String())
		}

		if err := c.retry.sleep(ctx, wait); err != nil {
			return fmt.Errorf("waiting to retry %s: %w", path, err)
		}
	}
}

// attempt executes one GET request for path while holding a slot of the semaphore. On a
// response that may be retried it returns its status error, true and the wait Jira asks for.
func (c *client) attempt(ctx context.Context, path string, query url.Values, target any) (time.Duration, bool, error) {
	if err := c.acquire(ctx); err != nil {
		return 0, false, fmt.Errorf("waiting to call %s: %w", path, err)
	}
	defer c.release()

	rawURL := c.apiRoot + path
	if len(query) > 0 {
		rawURL += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, false, fmt.Errorf("failed to create request for %s", path)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, false, fmt.Errorf("failed to call %s: %w", path, withoutURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		wait, retryable := c.retry.retryAfter(resp)
		return wait, retryable, newStatusError(resp, path)
	}

	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return 0, false, fmt.Errorf("failed to decode the response of %s: %w", path, withoutURL(err))
	}

	return 0, false, nil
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
