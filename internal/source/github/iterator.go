// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// relNextRegex matches the URL in a Link header with rel="next".
var relNextRegex = regexp.MustCompile(`(?i)<([^>]*)>\s*;\s*rel="next"`)

// iterator provides page-by-page access to a paginated GitHub API resource.
type iterator interface {
	// next returns the next page of items. Returns ErrIteratorDone when all
	// pages have been consumed. The caller never receives an empty slice —
	// the iterator converts empty pages to ErrIteratorDone internally.
	next(ctx context.Context) ([]map[string]any, error)
}

// pageIterator implements the iterator interface using page-number-based
// pagination with the Link header stop condition.
type pageIterator struct {
	client     *client
	path       string
	apiVersion string
	currPage   int
	done       bool
}

// maxErrorBodySize limits how many bytes we read from error response bodies
// to avoid unbounded memory allocation on unexpectedly large payloads.
const maxErrorBodySize = 1024

func (it *pageIterator) next(ctx context.Context) ([]map[string]any, error) {
	if it.done {
		return nil, ErrIteratorDone
	}

	it.currPage++

	resp, err := it.client.doRequest(ctx, it.path, it.apiVersion, it.currPage)
	if err != nil {
		it.done = true
		return nil, err
	}
	defer resp.Body.Close()

	if isRateLimitExhausted(resp) {
		it.done = true
		return nil, newRateLimitError(resp)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		it.done = true
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	var items []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		it.done = true
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	if len(items) == 0 {
		it.done = true
		return nil, ErrIteratorDone
	}

	linkHeader := resp.Header.Get("Link")
	if !hasRelNext(linkHeader) {
		it.done = true
	}

	return items, nil
}

// hasRelNext reports whether the Link header contains a rel="next" entry.
func hasRelNext(linkHeader string) bool {
	if linkHeader == "" {
		return false
	}
	return relNextRegex.MatchString(linkHeader)
}

// ErrIteratorDone signals that all pages have been consumed.
var ErrIteratorDone = errors.New("iterator done")

// ErrRateLimitExhausted is wrapped in the error of a request GitHub refused because the rate limit
// of the token is exhausted: no request can succeed before the reset time the error carries.
var ErrRateLimitExhausted = errors.New("rate limit exhausted")

// rateLimitError is the error of a request refused because the rate limit is exhausted. It
// matches ErrRateLimitExhausted.
type rateLimitError struct {
	// resetsAt is when the rate limit resets, in RFC 3339 form when GitHub sent a Unix time.
	resetsAt string
	// body is the start of the answer GitHub sent.
	body string
}

func (e *rateLimitError) Error() string {
	return fmt.Sprintf("%s (resets at %s): %s", ErrRateLimitExhausted, e.resetsAt, e.body)
}

func (e *rateLimitError) Unwrap() error {
	return ErrRateLimitExhausted
}

// isRateLimitExhausted reports whether resp is a refusal because the rate limit of the token is
// exhausted: a 403 or 429 with no remaining requests. A refusal while requests remain is a
// secondary rate limit, an ordinary failure.
func isRateLimitExhausted(resp *http.Response) bool {
	return (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) &&
		resp.Header.Get("X-Ratelimit-Remaining") == "0"
}

// newRateLimitError builds the error of resp, a request refused because the rate limit is
// exhausted.
func newRateLimitError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
	return &rateLimitError{
		resetsAt: formatRateLimitReset(resp.Header.Get("X-Ratelimit-Reset")),
		body:     string(body),
	}
}

// formatRateLimitReset returns the X-Ratelimit-Reset header, a number of seconds since the Unix
// epoch, as an RFC 3339 time in UTC. A header that is not a number is returned as it is, and a
// missing one as "unknown".
func formatRateLimitReset(reset string) string {
	if reset == "" {
		return "unknown"
	}
	seconds, err := strconv.ParseInt(reset, 10, 64)
	if err != nil {
		return reset
	}
	return time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}

// rateLimitResetsAt returns the reset time carried by err when it is an exhausted rate limit.
func rateLimitResetsAt(err error) (string, bool) {
	var rateLimit *rateLimitError
	if !errors.As(err, &rateLimit) {
		return "", false
	}
	return rateLimit.resetsAt, true
}

// wrappedPageIterator implements the iterator interface for GitHub API
// endpoints that return a JSON object wrapping the items array under a
// named key (e.g., {"workflow_runs": [...], "total_count": N}).
type wrappedPageIterator struct {
	client      *client
	path        string
	apiVersion  string
	responseKey string
	currPage    int
	done        bool
}

func (it *wrappedPageIterator) next(ctx context.Context) ([]map[string]any, error) {
	if it.done {
		return nil, ErrIteratorDone
	}

	it.currPage++

	resp, err := it.client.doRequest(ctx, it.path, it.apiVersion, it.currPage)
	if err != nil {
		it.done = true
		return nil, err
	}
	defer resp.Body.Close()

	if isRateLimitExhausted(resp) {
		it.done = true
		return nil, newRateLimitError(resp)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		it.done = true
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	var wrapper map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		it.done = true
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	raw, ok := wrapper[it.responseKey]
	if !ok {
		it.done = true
		return nil, fmt.Errorf("response missing key %q", it.responseKey)
	}

	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		it.done = true
		return nil, fmt.Errorf("failed to decode %q: %w", it.responseKey, err)
	}

	if len(items) == 0 {
		it.done = true
		return nil, ErrIteratorDone
	}

	linkHeader := resp.Header.Get("Link")
	if !hasRelNext(linkHeader) {
		it.done = true
	}

	return items, nil
}
