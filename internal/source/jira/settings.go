// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
)

const (
	// defaultHTTPTimeout bounds every request, from connection to the end of the body.
	defaultHTTPTimeout = 30 * time.Second
	// defaultPageSize is the number of results asked for in every page of a listing.
	defaultPageSize = 100
	// defaultMaxConcurrency is the number of requests that may be in flight at once.
	defaultMaxConcurrency = 4
	// defaultRetryMaxAttempts is the number of attempts of a request Jira asks to retry,
	// the first one included.
	defaultRetryMaxAttempts = 5
	// defaultRetryMaxWait is the longest Retry-After the client waits for.
	defaultRetryMaxWait = 60 * time.Second

	// apiRootPath is the path of the REST API under the base URL.
	apiRootPath = "/rest/api/2"

	// redactedText replaces the value of a credential wherever it is printed.
	redactedText = "[redacted]"
)

// settings holds the resolved configuration of the source.
type settings struct {
	// baseURL is the URL of the Jira site, as people reach it in a browser.
	baseURL string
	// token is the personal access token sent as a bearer token.
	token credential
	// httpTimeout bounds every request.
	httpTimeout time.Duration
	// pageSize is the number of results asked for in every page of a listing.
	pageSize int
	// maxConcurrency is the number of requests that may be in flight at once.
	maxConcurrency int
	// retry configures the retries of the requests Jira refuses because of rate limiting.
	retry retrySettings
}

// retrySettings configures the retries of the requests Jira refuses because of rate limiting.
type retrySettings struct {
	// maxAttempts is the number of attempts of one request, the first one included.
	maxAttempts int
	// maxWait is the longest Retry-After the client waits for: a longer one stops the work
	// with ErrRateLimited.
	maxWait time.Duration
}

// newSettings returns the settings for the site at baseURL read with token, with the default
// limits.
func newSettings(baseURL string, token credential) settings {
	return settings{
		baseURL:        baseURL,
		token:          token,
		httpTimeout:    defaultHTTPTimeout,
		pageSize:       defaultPageSize,
		maxConcurrency: defaultMaxConcurrency,
		retry: retrySettings{
			maxAttempts: defaultRetryMaxAttempts,
			maxWait:     defaultRetryMaxWait,
		},
	}
}

// validate reports the first invalid value of s. The errors never contain the base URL or the
// token: the URL could carry credentials.
func (s settings) validate() error {
	if err := validateBaseURL(s.baseURL); err != nil {
		return err
	}

	switch {
	case s.token.isEmpty():
		return fmt.Errorf("%w: the personal access token is empty", ErrInvalidSettings)
	case s.httpTimeout <= 0:
		return fmt.Errorf("%w: the HTTP timeout must be positive", ErrInvalidSettings)
	case s.pageSize < 1:
		return fmt.Errorf("%w: the page size must be at least 1", ErrInvalidSettings)
	case s.maxConcurrency < 1:
		return fmt.Errorf("%w: the maximum concurrency must be at least 1", ErrInvalidSettings)
	case s.retry.maxAttempts < 1:
		return fmt.Errorf("%w: the maximum number of attempts must be at least 1", ErrInvalidSettings)
	case s.retry.maxWait < 0:
		return fmt.Errorf("%w: the maximum retry wait must not be negative", ErrInvalidSettings)
	}

	return nil
}

// validateBaseURL checks that rawURL is an absolute http or https URL without credentials, query
// or fragment.
func validateBaseURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: the base URL is not a valid URL", ErrInvalidSettings)
	}

	switch {
	case parsed.User != nil:
		return fmt.Errorf("%w: the base URL must not carry credentials", ErrInvalidSettings)
	case !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https"):
		return fmt.Errorf("%w: the base URL must use http or https", ErrInvalidSettings)
	case parsed.Host == "":
		return fmt.Errorf("%w: the base URL has no host", ErrInvalidSettings)
	case parsed.RawQuery != "" || parsed.ForceQuery:
		return fmt.Errorf("%w: the base URL must not have a query", ErrInvalidSettings)
	case parsed.Fragment != "":
		return fmt.Errorf("%w: the base URL must not have a fragment", ErrInvalidSettings)
	}

	return nil
}

// apiRoot returns the root URL of the REST API of the site at baseURL.
func apiRoot(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + apiRootPath
}

// credential holds a secret value. It prints as [redacted] under every fmt verb and in JSON, so
// the value cannot reach a log line or an error by accident; only reveal returns it. The value is
// kept behind a pointer so that printing a struct holding a credential in an unexported field,
// which fmt does without calling its methods, shows an address instead of the value.
type credential struct {
	value *string
}

// newCredential returns a credential holding value.
func newCredential(value string) credential {
	return credential{value: &value}
}

// reveal returns the secret value.
func (c credential) reveal() string {
	if c.value == nil {
		return ""
	}
	return *c.value
}

// isEmpty reports whether the credential holds no value.
func (c credential) isEmpty() bool {
	return c.reveal() == ""
}

// String implements fmt.Stringer.
func (credential) String() string {
	return redactedText
}

// GoString implements fmt.GoStringer.
func (credential) GoString() string {
	return redactedText
}

// Format implements fmt.Formatter, so that every verb prints the redacted text.
func (credential) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, redactedText)
}

// MarshalJSON implements json.Marshaler.
func (credential) MarshalJSON() ([]byte, error) {
	return []byte(`"` + redactedText + `"`), nil
}
