// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
)

// errQueriesNotValidated is wrapped in the error of a webhook start whose queries Jira did not
// judge: the validation call failed, or its answer cannot be used.
var errQueriesNotValidated = errors.New("the queries of the mappings cannot be validated")

// pendingQuery is a query to validate, with the data type of the first mapping holding it.
type pendingQuery struct {
	jql      string
	dataType string
}

// queries returns the distinct queries of the reads, in the order their mappings were resolved.
func (p syncReads) queries() []pendingQuery {
	var queries []pendingQuery
	seen := make(map[string]bool)
	add := func(jql, dataType string) {
		if jql == "" || seen[jql] {
			return
		}
		seen[jql] = true
		queries = append(queries, pendingQuery{jql: jql, dataType: dataType})
	}

	for _, group := range p.issues {
		add(group.query.jql, issueType)
	}
	for _, group := range p.signals {
		for _, metric := range group.spec.Metrics {
			add(metric.JQL, group.dataType)
		}
	}
	for _, group := range p.hours {
		for _, name := range slices.Sorted(maps.Keys(group.spec.Categories)) {
			add(group.spec.Categories[name], worklogTotalType)
		}
	}
	return queries
}

// validateQueries asks Jira to validate queries, at most maxParsedQueries in one call, and
// records the outcome of each. A call that fails gives its error to every query it held. It
// returns true when the run must stop instead: a rate limit stop stops it, and so does a
// cancellation; with requireValidation set, so does a call that fails without Jira judging its
// queries.
func (r *syncRun) validateQueries(ctx context.Context, queries []pendingQuery) bool {
	for batch := range slices.Chunk(queries, maxParsedQueries) {
		texts := make([]string, 0, len(batch))
		for _, query := range batch {
			texts = append(texts, query.jql)
		}

		outcomes, err := r.source.client.parseJQL(ctx, texts)
		switch {
		case errors.Is(err, ErrRateLimited):
			r.stop("", batch[0].dataType, fmt.Errorf("validating the queries: %w", err))
			return true
		case ctx.Err() != nil:
			return true
		case err != nil && r.requireValidation && !judgedByJira(err):
			r.mu.Lock()
			r.stopErr = validationFailure(err)
			r.mu.Unlock()
			return true
		}

		for i, query := range batch {
			if err != nil {
				r.validated[query.jql] = err
				continue
			}
			r.validated[query.jql] = outcomes[i]
		}
	}
	return false
}

// judgedByJira reports whether err, the error of a validation call, is Jira's verdict on the
// queries of the call: Jira refuses an invalid query with a 400.
func judgedByJira(err error) bool {
	code, ok := statusCode(err)
	return ok && code == http.StatusBadRequest
}

// validationFailure describes err, the error of a validation call Jira did not judge the queries
// of, by its cause alone: the call and the answer may hold the queries, so neither is quoted.
func validationFailure(err error) error {
	var cause string
	if code, ok := statusCode(err); ok {
		cause = fmt.Sprintf("jira answered with status %d", code)
	} else {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			cause = "jira did not answer in time"
		case errors.Is(err, errParseMismatch):
			cause = "jira did not answer for every query"
		case errors.Is(err, errUndecodableResponse):
			cause = "the answer of jira cannot be decoded"
		default:
			cause = "the call to jira failed"
		}
	}
	return fmt.Errorf("%w: %s", errQueriesNotValidated, cause)
}

// validation returns the outcome of the validation of jql, a query of a mapping. A query that was
// not validated cannot be read.
func (r *syncRun) validation(jql string) error {
	if err, done := r.validated[jql]; done {
		return err
	}
	return errNotValidated
}

// queryValidationError describes a failed validation of a query: Jira refuses an invalid query
// in the outcome of the query, or the whole call with a 400; any other failure leaves the query
// unchecked.
func queryValidationError(err error) error {
	if errors.Is(err, errInvalidQuery) || errors.Is(err, errQueryWarnings) {
		return fmt.Errorf("the query is invalid: %w", err)
	}
	if code, ok := statusCode(err); ok && code == http.StatusBadRequest {
		return fmt.Errorf("the query is invalid: %w", err)
	}
	return fmt.Errorf("the query cannot be validated: %w", err)
}

// validIssues returns the groups of groups whose query Jira validated. The mappings of the
// others are invalid.
func (r *syncRun) validIssues(groups []issueGroup) []issueGroup {
	valid := make([]issueGroup, 0, len(groups))
	for _, group := range groups {
		if group.query.jql != "" {
			if err := r.validation(group.query.jql); err != nil {
				for _, name := range group.mappings {
					r.invalidMapping(issueType, name, queryValidationError(err))
				}
				continue
			}
		}
		valid = append(valid, group)
	}
	return valid
}

// validSignals returns the groups of groups whose every metric query Jira validated. The
// mappings of the others are invalid, named after their first metric whose query failed.
func (r *syncRun) validSignals(groups []signalsGroup) []signalsGroup {
	valid := make([]signalsGroup, 0, len(groups))
	for _, group := range groups {
		metric, err := r.metricsValidation(group.spec)
		if err == nil {
			valid = append(valid, group)
			continue
		}
		for _, name := range group.mappings {
			r.invalidMapping(group.dataType, name, fmt.Errorf("metric %s: %w", metric, queryValidationError(err)))
		}
	}
	return valid
}

// metricsValidation returns the name of the first metric of spec whose query failed its
// validation, with its error, or nil when every query is valid.
func (r *syncRun) metricsValidation(spec signalsSpec) (string, error) {
	for _, metric := range spec.Metrics {
		if err := r.validation(metric.JQL); err != nil {
			return metric.Name, err
		}
	}
	return "", nil
}

// validHours returns the groups of groups whose every category query Jira validated. The
// mappings of the others are invalid, named after their first category, by name, whose query
// failed.
func (r *syncRun) validHours(groups []hoursGroup) []hoursGroup {
	valid := make([]hoursGroup, 0, len(groups))
	for _, group := range groups {
		category, err := r.categoriesValidation(group.spec)
		if err == nil {
			valid = append(valid, group)
			continue
		}
		for _, name := range group.mappings {
			r.invalidMapping(worklogTotalType, name, fmt.Errorf("category %s: %w", category, queryValidationError(err)))
		}
	}
	return valid
}

// categoriesValidation returns the name of the first category of spec, by name, whose query
// failed its validation, with its error, or nil when every query is valid.
func (r *syncRun) categoriesValidation(spec hoursSpec) (string, error) {
	for _, name := range slices.Sorted(maps.Keys(spec.Categories)) {
		if err := r.validation(spec.Categories[name]); err != nil {
			return name, err
		}
	}
	return "", nil
}
