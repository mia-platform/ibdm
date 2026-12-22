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
	"strconv"
	"strings"
)

const (
	searchPath = "/search/jql"

	queryJQL             = "jql"
	queryMaxResults      = "maxResults"
	queryFields          = "fields"
	queryNextPageToken   = "nextPageToken"
	queryReconcileIssues = "reconcileIssues"
	queryStartAt         = "startAt"

	// idField is the field asked for when a search needs no other field, so that Jira never
	// falls back to a default field set.
	idField = "id"

	// idPageSize is the page size of a search asking for ids only: the largest page Jira serves,
	// and only to such searches.
	idPageSize = 5000
)

var (
	// errRepeatedPageToken is returned by a search whose response hands back the page token of the
	// page just read: following it would never end.
	errRepeatedPageToken = errors.New("jira returned the same page token twice")

	// errStalledListing is returned by a listing paged by startAt whose response does not move
	// past the page just read: following it would never end.
	errStalledListing = errors.New("jira returned a page that does not advance the listing")
)

// pageInfo is the paging part of a Jira response paged by startAt and maxResults, as the
// listings other than the work item search are. Some endpoints report the end with isLast, the
// others only with total.
type pageInfo struct {
	StartAt    int   `json:"startAt"`
	MaxResults int   `json:"maxResults"`
	Total      int   `json:"total"`
	IsLast     *bool `json:"isLast"`
}

// next returns the startAt of the page that follows a page described by p and holding count
// results, and false when that page was the last one. The page size Jira applied is read from
// the count of results, never assumed.
func (p pageInfo) next(count int) (int, bool) {
	if count == 0 {
		return 0, false
	}

	next := p.StartAt + count
	if p.IsLast != nil {
		return next, !*p.IsLast
	}
	return next, next < p.Total
}

// startAtPage is a decoded page of a listing paged by startAt: its results, and where the page
// that follows starts.
type startAtPage[T any] interface {
	results() []T
	// following returns the startAt of the page that follows, and false when this page is the
	// last one. It returns an error when the page contradicts what the listing reported.
	following() (int, bool, error)
}

// valuesPage is a page of a listing paged by startAt that holds its results in values.
type valuesPage[T any] struct {
	pageInfo

	Values []T `json:"values"`
}

// results returns the results of the page.
func (p *valuesPage[T]) results() []T {
	return p.Values
}

// following returns the startAt of the page that follows, read from isLast or total.
func (p *valuesPage[T]) following() (int, bool, error) {
	next, more := p.next(len(p.Values))
	return next, more, nil
}

// listPages reads the listing at path, relative to the API root, with query, paged by startAt,
// and calls yield with every page of results until Jira reports the last page. The page size is
// the one query asks for, or Jira's default. Errors name path, never the query.
func listPages[T any](ctx context.Context, c *client, path string, query url.Values, yield func([]T) error) error {
	return listPagesOf(ctx, c, path, query, func() startAtPage[T] { return &valuesPage[T]{} }, yield)
}

// listPagesOf is listPages for a listing whose pages newPage decodes: it reads every page into a
// new value of newPage and follows the pages until that value reports the last one. A page that
// does not move past the one asked for is an error. Errors name path, never the query.
func listPagesOf[T any](ctx context.Context, c *client, path string, query url.Values, newPage func() startAtPage[T], yield func([]T) error) error {
	startAt := 0
	for {
		pageQuery := maps.Clone(query)
		if pageQuery == nil {
			pageQuery = url.Values{}
		}
		pageQuery.Set(queryStartAt, strconv.Itoa(startAt))

		page := newPage()
		if err := c.getJSON(ctx, path, pageQuery, page); err != nil {
			return err
		}
		if results := page.results(); len(results) > 0 {
			if err := yield(results); err != nil {
				return err
			}
		}

		next, more, err := page.following()
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
		if next <= startAt {
			return fmt.Errorf("%w: %s", errStalledListing, path)
		}
		startAt = next
	}
}

// searchResponse is a page of a work item search. The search reports no total: the last page has
// isLast set, or no next page token.
type searchResponse struct {
	Issues        []json.RawMessage `json:"issues"`
	IsLast        bool              `json:"isLast"`
	NextPageToken string            `json:"nextPageToken"`
	// Warnings are kept only to be counted: they may quote the query.
	Warnings []json.RawMessage `json:"warnings"`
}

// warningsError returns the error of a search response with warnings, nil when it has none. The
// error holds only their number.
func (r searchResponse) warningsError() error {
	if len(r.Warnings) == 0 {
		return nil
	}
	return fmt.Errorf("%w (%d warnings)", errSearchWarnings, len(r.Warnings))
}

// issueID is the id of a work item in a search result.
type issueID struct {
	ID string `json:"id"`
}

// issueSearch is a work item search.
type issueSearch struct {
	jql    string
	fields []string
	// maxResults is the page size asked for. Jira may serve fewer work items per page.
	maxResults int
	// reconcile lists the ids of work items the search must see in their latest state, even
	// before the search index catches up with them.
	reconcile []string
}

// values returns the query of the page of s with token, the first page when token is empty.
func (s issueSearch) values(token string) url.Values {
	query := url.Values{}
	query.Set(queryJQL, s.jql)
	query.Set(queryFields, strings.Join(s.fields, ","))
	query.Set(queryMaxResults, strconv.Itoa(s.maxResults))
	for _, id := range s.reconcile {
		query.Add(queryReconcileIssues, id)
	}
	if token != "" {
		query.Set(queryNextPageToken, token)
	}
	return query
}

// search runs s and calls yield with every page of work items, following the next page token
// until Jira reports the last page. A response with warnings is an error: Jira may have
// truncated the results. Errors never contain the query.
func (c *client) search(ctx context.Context, s issueSearch, yield func([]json.RawMessage) error) error {
	token := ""
	for {
		var page searchResponse
		if err := c.getJSON(ctx, searchPath, s.values(token), &page); err != nil {
			return err
		}
		if err := page.warningsError(); err != nil {
			return err
		}

		if len(page.Issues) > 0 {
			if err := yield(page.Issues); err != nil {
				return err
			}
		}

		if page.IsLast || page.NextPageToken == "" {
			return nil
		}
		if page.NextPageToken == token {
			return errRepeatedPageToken
		}
		token = page.NextPageToken
	}
}

// searchIssues lists the work items matching jql, asking for fields, and calls yield with every
// page of results, in the order Jira returns them. A listing asking for fields uses the
// configured page size; one asking for no field reads ids only, with the largest page Jira
// serves. A response with warnings is an error. Errors never contain the query.
func (c *client) searchIssues(ctx context.Context, jql string, fields []string, yield func([]json.RawMessage) error) error {
	s := issueSearch{jql: jql, fields: fields, maxResults: c.pageSize}
	if len(fields) == 0 {
		s.fields = []string{idField}
		s.maxResults = idPageSize
	}
	return c.search(ctx, s, yield)
}

// countIssues returns the number of work items matching jql, reading their ids only: Jira reports
// no total, so a count of n work items takes n/idPageSize pages, rounded up. The work items with
// the ids in reconcile are counted in their latest state. A response with warnings is an error:
// the count would be wrong. Errors never contain the query.
func (c *client) countIssues(ctx context.Context, jql string, reconcile ...string) (int, error) {
	s := issueSearch{jql: jql, fields: []string{idField}, maxResults: idPageSize, reconcile: reconcile}

	total := 0
	err := c.search(ctx, s, func(page []json.RawMessage) error {
		total += len(page)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// firstIssue returns the first work item matching jql, which holds its order, with field, or
// nil when none matches. Errors never contain the query.
func (c *client) firstIssue(ctx context.Context, jql, field string) (json.RawMessage, error) {
	s := issueSearch{jql: jql, fields: []string{field}, maxResults: 1}

	var page searchResponse
	if err := c.getJSON(ctx, searchPath, s.values(""), &page); err != nil {
		return nil, err
	}
	if err := page.warningsError(); err != nil {
		return nil, err
	}
	if len(page.Issues) == 0 {
		return nil, nil
	}
	return page.Issues[0], nil
}
