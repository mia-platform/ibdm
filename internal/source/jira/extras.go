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
	"strconv"
	"strings"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// extraJQL is the extra key of a mapping that selects its work items.
	extraJQL = "jql"
	// extraFields is the extra key of a mapping that lists the fields it reads besides the fixed
	// ones, by id or by name.
	extraFields = "fields"

	queryValidateQuery = "validateQuery"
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
// extra, taking the configuration's value for every key it does not declare. A mapping with an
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

	fields := s.issues.fields
	if value, declared := extra[extraFields]; declared {
		list, ok := stringList(value)
		if !ok {
			return issueQuery{}, fmt.Errorf("%w: %s must be a list of field ids or names", errInvalidExtraValue, extraFields)
		}
		fields = list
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

// validateJQL asks Jira to validate jql, a resolved query, without reading any work item. A query
// Jira refuses returns its status error, which holds only the number of Jira's messages.
func (c *client) validateJQL(ctx context.Context, jql string) error {
	query := url.Values{}
	query.Set(queryJQL, jql)
	query.Set(queryMaxResults, "0")
	query.Set(queryValidateQuery, strconv.FormatBool(true))

	var page searchResponse
	if err := c.getJSON(ctx, searchPath, query, &page); err != nil {
		return err
	}
	if len(page.WarningMessages) > 0 {
		return fmt.Errorf("%w (%d warnings)", errSearchWarnings, len(page.WarningMessages))
	}
	return nil
}
