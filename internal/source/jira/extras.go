// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// extraJQL is the extra key of a mapping that selects its work items.
	extraJQL = "jql"
	// extraFields is the extra key of a mapping that lists the fields it reads besides the fixed
	// ones and those of the configuration, by id or by name.
	extraFields = "fields"

	jqlParsePath     = "/jql/parse"
	queryValidation  = "validation"
	validationStrict = "strict"
	// maxParsedQueries is the largest number of queries validated in one call.
	maxParsedQueries = 50
)

// extraKeys lists, for every data type, the extra keys its mappings may declare. A key absent
// from a mapping takes the value of the configuration.
var extraKeys = map[string][]string{
	projectType:         nil,
	componentType:       nil,
	issueType:           {extraJQL, extraFields},
	qualitySignalsType:  signalsExtraKeys,
	securitySignalsType: signalsExtraKeys,
	issueAggregateType:  signalsExtraKeys,
	worklogTotalType:    {extraCategories},
}

// signalsExtraKeys lists the extra keys of the signals data types.
var signalsExtraKeys = []string{extraScope, extraMetrics, extraMaxGroups}

var (
	// errUnknownExtraKey is wrapped in the error of a mapping declaring an extra key its data
	// type does not read.
	errUnknownExtraKey = errors.New("unknown extra key")
	// errInvalidExtraValue is wrapped in the error of a mapping declaring an extra key with a
	// value of the wrong type.
	errInvalidExtraValue = errors.New("invalid extra value")
	// errInvalidQuery is wrapped in the error of a query Jira refuses when validating it.
	errInvalidQuery = errors.New("jira refused the query")
	// errQueryWarnings is wrapped in the error of a query Jira validates with warnings: it would
	// ignore part of the query.
	errQueryWarnings = errors.New("jira validated the query with warnings")
	// errParseMismatch is returned when Jira does not answer for every query it was asked to
	// validate.
	errParseMismatch = errors.New("jira did not validate every query")
	// errNotValidated is the outcome of a query that was never validated.
	errNotValidated = errors.New("the query was not validated")
)

// checkExtraKeys returns an error naming every key of extra that dataType does not read.
func checkExtraKeys(dataType string, extra source.Extra) error {
	var unknown []string
	for _, key := range slices.Sorted(maps.Keys(extra)) {
		if !slices.Contains(extraKeys[dataType], key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("%w: %s", errUnknownExtraKey, strings.Join(unknown, ", "))
	}
	return nil
}

// issueQuery is the read of work items a mapping asks for: the query, with its placeholders
// resolved, and the fields to read besides the fixed ones.
type issueQuery struct {
	jql       string
	selection fieldSelection
}

// key returns the canonical form of the query: the mappings whose queries have the same key
// share one read.
func (q issueQuery) key() string {
	ids := make([]string, 0, len(q.selection.fields))
	for _, field := range q.selection.fields {
		ids = append(ids, field.id)
	}
	encoded, _ := json.Marshal(struct {
		JQL    string   `json:"jql"`
		Fields []string `json:"fields"`
	}{JQL: q.jql, Fields: ids})
	return string(encoded)
}

// resolveIssueQuery resolves the read of work items of a mapping of the issue data type from its
// extra, taking the configuration's query when it declares none. The fields it reads are those
// of the configuration together with those it declares, each once. A mapping with an
// unknown key, a query with an undefined placeholder or an ORDER BY clause, or a field the source
// does not read is invalid. The errors never contain the query.
func (s *Source) resolveIssueQuery(ctx context.Context, extra source.Extra) (issueQuery, error) {
	if err := checkExtraKeys(issueType, extra); err != nil {
		return issueQuery{}, err
	}

	jql := s.issues.jql
	if value, declared := extra[extraJQL]; declared {
		text, ok := value.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return issueQuery{}, fmt.Errorf("%w: %s must be a non-empty string", errInvalidExtraValue, extraJQL)
		}
		jql = text
	}

	fields := slices.Clone(s.issues.fields)
	if value, declared := extra[extraFields]; declared {
		list, ok := stringList(value)
		if !ok {
			return issueQuery{}, fmt.Errorf("%w: %s must be a list of field ids or names", errInvalidExtraValue, extraFields)
		}
		fields = append(fields, list...)
	}

	resolved, err := resolveQuery(jql, s.definitions)
	if err != nil {
		return issueQuery{}, err
	}

	selection, err := s.fields.selectFields(ctx, fields)
	if err != nil {
		return issueQuery{}, err
	}

	return issueQuery{jql: resolved, selection: selection}, nil
}

// stringList returns value as a list of non-empty strings, and false when it is not one.
func stringList(value any) ([]string, bool) {
	switch typed := value.(type) {
	case []string:
		return typed, !slices.Contains(typed, "")
	case []any:
		list := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok || text == "" {
				return nil, false
			}
			list = append(list, text)
		}
		return list, true
	default:
		return nil, false
	}
}

// parsedQuery is the outcome of the validation of one query. The errors and warnings are kept
// only to be counted: they quote the query.
type parsedQuery struct {
	Errors   []json.RawMessage `json:"errors"`
	Warnings []json.RawMessage `json:"warnings"`
}

// err returns the error of an invalid query, nil for a valid one. A query with warnings is
// refused too: Jira would ignore part of it. The error holds only the number of messages.
func (q parsedQuery) err() error {
	switch {
	case len(q.Errors) > 0:
		return fmt.Errorf("%w (%d errors)", errInvalidQuery, len(q.Errors))
	case len(q.Warnings) > 0:
		return fmt.Errorf("%w (%d warnings)", errQueryWarnings, len(q.Warnings))
	default:
		return nil
	}
}

// parseJQL asks Jira to validate queries, at most maxParsedQueries resolved queries, in one call
// without reading any work item, and returns the outcome of every query, in order: nil for a
// valid query, the error of an invalid one. A call that fails returns its error alone. Errors
// never contain a query or Jira's messages about it.
func (c *client) parseJQL(ctx context.Context, queries []string) ([]error, error) {
	query := url.Values{}
	query.Set(queryValidation, validationStrict)

	var response struct {
		Queries []parsedQuery `json:"queries"`
	}
	payload := struct {
		Queries []string `json:"queries"`
	}{Queries: queries}
	if err := c.postJSON(ctx, jqlParsePath, query, payload, &response); err != nil {
		return nil, err
	}
	if len(response.Queries) != len(queries) {
		return nil, fmt.Errorf("%w: %d outcomes for %d queries", errParseMismatch, len(response.Queries), len(queries))
	}

	outcomes := make([]error, 0, len(queries))
	for _, parsed := range response.Queries {
		outcomes = append(outcomes, parsed.err())
	}
	return outcomes, nil
}
