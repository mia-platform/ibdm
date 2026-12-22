// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	// placeholderStart opens a placeholder in a query.
	placeholderStart = "${"
)

// placeholderPattern matches a placeholder, ${name}, capturing its name.
var placeholderPattern = regexp.MustCompile(`\$\{([^}]*)\}`)

// orderByPattern matches an ORDER BY clause. The source appends its own order to the reads that
// need one (the oldest and the latest work item), so a query must not choose its own.
var orderByPattern = regexp.MustCompile(`(?i)\border\s+by\b`)

var (
	// errUndefinedPlaceholder is wrapped in the error of a query naming a definition the
	// configuration does not hold.
	errUndefinedPlaceholder = errors.New("undefined placeholder")
	// errMalformedPlaceholder is wrapped in the error of a query holding a placeholder that is
	// not closed or whose name is not made of letters and digits.
	errMalformedPlaceholder = errors.New("malformed placeholder")
	// errOrderBy is wrapped in the error of a query holding an ORDER BY clause.
	errOrderBy = errors.New("the query must not hold an ORDER BY clause")
)

// resolvePlaceholders replaces every ${name} in jql with the definition of that name, in
// parentheses so that the definition keeps its meaning inside the query. The errors name the
// undefined placeholders, never the query.
func resolvePlaceholders(jql string, definitions map[string]string) (string, error) {
	var undefined []string
	malformed := false
	resolved := placeholderPattern.ReplaceAllStringFunc(jql, func(placeholder string) string {
		name := placeholderPattern.FindStringSubmatch(placeholder)[1]
		if !definitionNamePattern.MatchString(name) {
			malformed = true
			return placeholder
		}
		definition, ok := definitions[name]
		if !ok {
			undefined = append(undefined, name)
			return placeholder
		}
		return "(" + definition + ")"
	})

	switch {
	case malformed:
		return "", errMalformedPlaceholder
	case len(undefined) > 0:
		slices.Sort(undefined)
		return "", fmt.Errorf("%w: %s", errUndefinedPlaceholder, strings.Join(slices.Compact(undefined), ", "))
	case strings.Contains(resolved, placeholderStart):
		return "", errMalformedPlaceholder
	}

	return resolved, nil
}

// resolveQuery resolves the placeholders of jql and checks that the result can be composed into
// a listing: it must not choose its own order.
func resolveQuery(jql string, definitions map[string]string) (string, error) {
	resolved, err := resolvePlaceholders(jql, definitions)
	if err != nil {
		return "", err
	}
	if orderByPattern.MatchString(resolved) {
		return "", errOrderBy
	}
	return resolved, nil
}

// projectQuery restricts fragment, a resolved query, to the project with projectID. An empty
// fragment selects every work item of the project.
func projectQuery(projectID, fragment string) string {
	if strings.TrimSpace(fragment) == "" {
		return "project = " + projectID
	}
	return "project = " + projectID + " AND (" + fragment + ")"
}
