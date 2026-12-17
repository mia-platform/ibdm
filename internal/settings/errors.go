// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"errors"
	"slices"
	"strings"
)

var (
	// ErrInvalidConfiguration is the error every invalid configuration document matches: a schema
	// violation, a field the Go types do not know, a secret that cannot be read or a rule of the
	// component that rejects the values.
	ErrInvalidConfiguration = errors.New("invalid configuration")
	// ErrMissingSetting reports a setting that is required and not set.
	ErrMissingSetting = errors.New("missing setting")
	// ErrInvalidSetting reports a setting whose value is not accepted.
	ErrInvalidSetting = errors.New("invalid setting")
)

// rootPathLabel is how FieldError.Error names the document itself, whose JSON Pointer is empty.
const rootPathLabel = "(document)"

// FieldError is one problem found in a configuration document: the JSON Pointer of the value
// (RFC 6901, e.g. "/source/webhook/secret"; empty for the document itself) and what is wrong with
// it. The message never contains a value of the document.
type FieldError struct {
	// Path is the JSON Pointer of the value the problem is about.
	Path string
	// Message says what is wrong with the value.
	Message string
}

// Error returns the path and the message, separated by a colon.
func (e FieldError) Error() string {
	return pathLabel(e.Path) + ": " + e.Message
}

// InvalidConfigurationError lists the problems found in a configuration document. It matches
// ErrInvalidConfiguration with errors.Is.
type InvalidConfigurationError struct {
	// Errors are sorted by path, then by message.
	Errors []FieldError
}

// NewInvalidConfiguration returns an *InvalidConfigurationError holding fieldErrors, sorted by
// path and then by message.
func NewInvalidConfiguration(fieldErrors []FieldError) error {
	sorted := slices.Clone(fieldErrors)
	sortFieldErrors(sorted)
	return &InvalidConfigurationError{Errors: sorted}
}

// Error lists every problem on one line.
func (e *InvalidConfigurationError) Error() string {
	parts := make([]string, 0, len(e.Errors))
	for _, fieldErr := range e.Errors {
		parts = append(parts, fieldErr.Error())
	}
	return ErrInvalidConfiguration.Error() + ": " + strings.Join(parts, "; ")
}

// Is reports whether target is ErrInvalidConfiguration.
func (e *InvalidConfigurationError) Is(target error) bool {
	return target == ErrInvalidConfiguration
}

// FieldErrors returns every FieldError found in the tree of err, following both single and joined
// wrapped errors, in the order they appear.
func FieldErrors(err error) []FieldError {
	var found []FieldError
	collectFieldErrors(err, &found)
	return found
}

// collectFieldErrors appends to found the FieldErrors of the tree of err.
func collectFieldErrors(err error, found *[]FieldError) {
	switch typed := err.(type) { //nolint:errorlint // the tree is walked one node at a time
	case nil:
		return
	case FieldError:
		*found = append(*found, typed)
	case *InvalidConfigurationError:
		*found = append(*found, typed.Errors...)
	case interface{ Unwrap() []error }:
		for _, wrapped := range typed.Unwrap() {
			collectFieldErrors(wrapped, found)
		}
	case interface{ Unwrap() error }:
		collectFieldErrors(typed.Unwrap(), found)
	}
}

// sortFieldErrors orders fieldErrors by path and then by message.
func sortFieldErrors(fieldErrors []FieldError) {
	slices.SortFunc(fieldErrors, func(a, b FieldError) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Message, b.Message)
	})
}
