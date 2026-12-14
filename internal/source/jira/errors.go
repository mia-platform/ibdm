// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// maxErrorMessageSize bounds the Jira error text kept in a statusError.
	maxErrorMessageSize = 1024

	// maxErrorBodySize bounds how many bytes of an error response are read to find the Jira
	// error messages in it.
	maxErrorBodySize = 64 * 1024

	// errorMessageSeparator joins the messages of one error response.
	errorMessageSeparator = "; "
)

var (
	// ErrJiraSource wraps all errors originating from the Jira source.
	ErrJiraSource = errors.New("jira source")

	// ErrRateLimited is wrapped in the error of a request that Jira refused because a rate limit
	// quota of the site is exhausted, or asked to retry after a wait longer than the configured
	// maximum: the work stops instead of waiting.
	ErrRateLimited = errors.New("rate limited by jira")

	// ErrInvalidSettings is wrapped in the error of a source built from invalid settings.
	ErrInvalidSettings = errors.New("invalid settings")

	// ErrUnsupportedServer is wrapped in the error of a connection check that found a site that
	// is not Jira Cloud.
	ErrUnsupportedServer = errors.New("unsupported jira server")

	// errUndecodableResponse is wrapped in the error of a successful response whose body cannot
	// be decoded.
	errUndecodableResponse = errors.New("failed to decode the response")

	// errSearchWarnings is wrapped in the error of a search whose response carries warnings:
	// Jira ignored part of the query, so the results would be incomplete or wrong.
	errSearchWarnings = errors.New("jira search returned warnings")
)

// statusError reports a non-2xx response of the Jira API. Path is the API path of the request,
// never its query. Message holds Jira's own error messages, bounded to maxErrorMessageSize bytes;
// for a 400 it holds only their number, because Jira echoes the query in them.
type statusError struct {
	StatusCode int
	Path       string
	Message    string
}

// Error implements the error interface.
func (e *statusError) Error() string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "jira API returned status %d for %s", e.StatusCode, e.Path)
	switch e.StatusCode {
	case http.StatusUnauthorized:
		builder.WriteString(" (authentication failed)")
	case http.StatusForbidden:
		builder.WriteString(" (permission denied)")
	}
	if e.Message != "" {
		builder.WriteString(": ")
		builder.WriteString(e.Message)
	}
	return builder.String()
}

// jiraErrorBody is the error collection Jira returns with a non-2xx response.
type jiraErrorBody struct {
	ErrorMessages []string          `json:"errorMessages"`
	Errors        map[string]string `json:"errors"`
}

// newStatusError builds the error of resp, a non-2xx response to the request for path. Only the
// Jira error collection is read from the body: any other body is left out of the error.
func newStatusError(resp *http.Response, path string) *statusError {
	statusErr := &statusError{StatusCode: resp.StatusCode, Path: path}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
	if err != nil {
		return statusErr
	}

	var body jiraErrorBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return statusErr
	}

	messages := make([]string, 0, len(body.ErrorMessages)+len(body.Errors))
	for _, message := range body.ErrorMessages {
		if message != "" {
			messages = append(messages, message)
		}
	}
	for _, field := range slices.Sorted(maps.Keys(body.Errors)) {
		if body.Errors[field] != "" {
			messages = append(messages, field+": "+body.Errors[field])
		}
	}

	if resp.StatusCode == http.StatusBadRequest {
		statusErr.Message = invalidRequestMessage(len(messages))
		return statusErr
	}

	statusErr.Message = truncateUTF8(strings.Join(messages, errorMessageSeparator), maxErrorMessageSize)
	return statusErr
}

// invalidRequestMessage describes a 400 by the number of its error messages alone.
func invalidRequestMessage(count int) string {
	switch count {
	case 0:
		return "invalid request"
	case 1:
		return "invalid request (1 error)"
	default:
		return fmt.Sprintf("invalid request (%d errors)", count)
	}
}

// truncateUTF8 returns at most limit bytes of text, never cutting a multi-byte character.
func truncateUTF8(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// statusCode returns the HTTP status of the Jira response carried by err, and whether err carries
// one.
func statusCode(err error) (int, bool) {
	var statusErr *statusError
	if !errors.As(err, &statusErr) {
		return 0, false
	}
	return statusErr.StatusCode, true
}
