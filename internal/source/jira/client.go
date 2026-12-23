// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
func newClient(s sourceSettings) *client {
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
	return c.doJSON(ctx, apiRequest{method: http.MethodGet, path: path, query: query}, target)
}

// postJSON executes a POST request for path, relative to the API root, with query and payload
// encoded as JSON, and decodes the JSON body of the response into target. Retries and errors are
// those of getJSON: errors never contain the payload.
func (c *client) postJSON(ctx context.Context, path string, query url.Values, payload, target any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to encode the request of %s: %w", path, err)
	}
	return c.doJSON(ctx, apiRequest{method: http.MethodPost, path: path, query: query, body: body}, target)
}

// apiRequest is a request for the REST API.
type apiRequest struct {
	method string
	// path is relative to the API root.
	path  string
	query url.Values
	// body is the JSON body, nil for a request without one.
	body []byte
}

// doJSON executes request and decodes the JSON body of the response into target, retrying a
// request refused because of rate limiting unless Jira says a quota is exhausted.
func (c *client) doJSON(ctx context.Context, request apiRequest, target any) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	path := request.path

	for attempt := 1; ; attempt++ {
		hint, err := c.attempt(ctx, request, target)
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

// attempt executes request once while holding a slot of the semaphore. On a response that may
// be retried it returns its status error and what the response says about retrying it.
func (c *client) attempt(ctx context.Context, request apiRequest, target any) (retryHint, error) {
	path := request.path
	if err := c.acquire(ctx); err != nil {
		return retryHint{}, fmt.Errorf("waiting to call %s: %w", path, err)
	}
	defer c.release()

	rawURL := c.apiRoot + path
	if len(request.query) > 0 {
		rawURL += "?" + request.query.Encode()
	}

	var body io.Reader
	if request.body != nil {
		body = bytes.NewReader(request.body)
	}
	req, err := http.NewRequestWithContext(ctx, request.method, rawURL, body)
	if err != nil {
		return retryHint{}, fmt.Errorf("failed to create request for %s", path)
	}
	if request.body != nil {
		req.Header.Set(headerContentType, mediaTypeJSON)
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
		return retryHint{}, fmt.Errorf("%w of %s: %w", errUndecodableResponse, path, withoutURL(err))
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
