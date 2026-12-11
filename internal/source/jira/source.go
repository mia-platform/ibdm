// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"fmt"
)

const loggerName = "ibdm:source:jira"

// Source reads one Jira Data Center site.
type Source struct {
	client *client
	// site identifies the site in the values of every emitted data type.
	site siteRef
	// server holds what the connection check read about the site.
	server serverDetails
	// fields is the field list of the site read by the connection check, which decides the
	// fields the source reads.
	fields *fieldCatalogue
}

// newSource returns a Source configured by s. It returns an error wrapping ErrJiraSource and
// ErrInvalidSettings when s is invalid.
func newSource(s settings) (*Source, error) {
	if err := s.validate(); err != nil {
		return nil, handleErr(err)
	}

	site, err := newSiteRef(s.baseURL)
	if err != nil {
		return nil, handleErr(err)
	}

	return &Source{
		client: newClient(s),
		site:   site,
	}, nil
}

// CheckConnection verifies that the site is a supported Jira Data Center and that the token can
// read it. It must run before the source reads anything, and returns an error wrapping
// ErrJiraSource when the source cannot work with the site.
func (s *Source) CheckConnection(ctx context.Context) error {
	details, fields, err := s.client.checkConnection(ctx)
	if err != nil {
		return handleErr(err)
	}

	s.server = details
	s.fields = fields
	return nil
}

// handleErr wraps non-nil errors with ErrJiraSource. A context cancellation is a normal shutdown
// and returns nil. A deadline error is returned: the HTTP client reports its own timeout as one,
// and a slow site is a failure. A joined error is returned when any of its members is a real
// failure, so a cancellation never masks the other failures.
func handleErr(err error) error {
	if err == nil || isCanceled(err) {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrJiraSource, err)
}

// isCanceled reports whether err is a context cancellation and nothing else: an error wrapping
// several errors is a cancellation only when every wrapped error is one.
func isCanceled(err error) bool {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		members := joined.Unwrap()
		for _, member := range members {
			if !isCanceled(member) {
				return false
			}
		}
		return len(members) > 0
	}

	return errors.Is(err, context.Canceled)
}
