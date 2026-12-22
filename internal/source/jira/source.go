// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

const loggerName = "ibdm:source:jira"

// timeSource returns the current time. Tests replace it to get deterministic timestamps.
var timeSource = time.Now

var (
	_ source.SyncableSource = &Source{}
	_ source.WebhookSource  = &Source{}
)

// Source reads one Jira Cloud site.
type Source struct {
	client *client
	// site identifies the site in the values of every emitted data type.
	site siteRef
	// server holds what the connection check read about the site.
	server serverDetails
	// fields is the field list of the site read by the connection check, which decides the
	// fields the source reads.
	fields *fieldCatalogue

	// projectKeys lists the keys of the projects the source reads, sorted and without
	// duplicates. It is empty when allProjects is set.
	projectKeys []string
	// allProjects makes the source read every project the account may browse: the scope is
	// then decided by the permissions of the account in Jira.
	allProjects bool
	// definitions maps the name of a JQL fragment to the fragment.
	definitions map[string]string
	// issues is the default work item selection of the issue data type.
	issues issueSettings
	// priorities lists the priority names every metric grouped by priority reports, without
	// duplicates.
	priorities []string
	// slaDays maps a priority name to its service level threshold in days.
	slaDays map[string]int
	// maxConcurrency is the number of projects a sync reads at once.
	maxConcurrency int
	// hours configures the worklogTotal data type.
	hours hoursSettings
	// webhook configures the webhook.
	webhook webhookSettings
	// afterFunc starts the timers of the webhook recomputes. Tests replace it with a fake clock.
	afterFunc afterFunc
	// background starts the webhook work that goes on after a delivery is answered: the
	// handling of the delivery and the recomputes. It is inflight.Go, so that the server waits
	// for that work when it stops; tests replace it to wait for the work themselves.
	background startFunc

	// syncLock keeps a second sync from starting while one runs.
	syncLock sync.Mutex
}

// NewSource validates cfg with the rules common to every mode and returns the Source it
// describes. Its secrets must be resolved. It returns an error wrapping ErrJiraSource and
// settings.ErrMissingSetting or settings.ErrInvalidSetting when cfg is not valid; the error names
// the field, never its value. The webhook secret is not required here: GetWebhook requires it, so
// a sync runs without it.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, handleErr(err)
	}
	return newSource(cfg.resolve())
}

// newSource returns a Source configured by s. It returns an error wrapping ErrJiraSource and
// ErrInvalidSettings when s is invalid.
func newSource(s sourceSettings) (*Source, error) {
	if err := s.validate(); err != nil {
		return nil, handleErr(err)
	}

	site, err := newSiteRef(s.siteURL)
	if err != nil {
		return nil, handleErr(err)
	}

	projectKeys := slices.Clone(s.projectKeys)
	slices.Sort(projectKeys)

	return &Source{
		client:         newClient(s),
		site:           site,
		projectKeys:    slices.Compact(projectKeys),
		allProjects:    s.allProjects,
		definitions:    maps.Clone(s.definitions),
		issues:         issueSettings{jql: s.issues.jql, fields: slices.Clone(s.issues.fields)},
		priorities:     uniqueInOrder(s.priorities),
		slaDays:        maps.Clone(s.slaDays),
		maxConcurrency: s.maxConcurrency,
		hours: hoursSettings{
			enabled:    s.hours.enabled,
			timeZone:   s.hours.timeZone,
			closeDay:   s.hours.closeDay,
			categories: maps.Clone(s.hours.categories),
		},
		webhook:    s.webhook,
		afterFunc:  realAfterFunc,
		background: inflight.Go,
	}, nil
}

// uniqueInOrder returns the distinct values of list, in the order of their first occurrence.
func uniqueInOrder(list []string) []string {
	out := make([]string, 0, len(list))
	for _, value := range list {
		if !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	return out
}

// inProjects reports whether key names a project the source reads: any project when every
// visible project is read, one of the configured projects otherwise.
func (s *Source) inProjects(key string) bool {
	if s.allProjects {
		return true
	}
	_, found := slices.BinarySearch(s.projectKeys, key)
	return found
}

// CheckConnection verifies that the site is Jira Cloud and that the credentials can read it. It must run before the source reads anything, and returns an error wrapping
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
