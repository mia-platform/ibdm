// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	searchPath = "/search"

	queryJQL        = "jql"
	queryStartAt    = "startAt"
	queryMaxResults = "maxResults"
	queryFields     = "fields"

	// idField is the field asked for when a listing needs no other field, so that Jira never
	// falls back to its default field set.
	idField = "id"

	// defaultResultWindow is how many results of one query Jira serves by default before
	// refusing to page further, used when the response does not report its own window.
	defaultResultWindow = 10000

	// idOrder sorts the results of a listing by id, which lets the listing continue past the
	// result window with a condition on the last id read.
	idOrder = "ORDER BY id ASC"
)

// pageInfo is the paging part of a Jira response paged by startAt and maxResults. Some
// endpoints report the end with isLast, the others only with total.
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

// searchResponse is a page of a work item search.
type searchResponse struct {
	pageInfo

	Issues          []json.RawMessage `json:"issues"`
	WarningMessages []string          `json:"warningMessages"`
	MaxResultWindow int               `json:"maxResultWindow"`
}

// issueID is the id of a work item in a search result.
type issueID struct {
	ID string `json:"id"`
}

// searchIssues lists the work items matching jql, which must not hold an ORDER BY clause,
// asking for fields, and calls yield with every page of results, in id order. The listing pages
// with startAt while the next page stays within the result window of the site, then continues
// with a new query restricted to the ids after the last one read, so it can cross any number
// of results. A response with warnings is an error: Jira ignored part of the query. Errors never
// contain the query.
func (c *client) searchIssues(ctx context.Context, jql string, fields []string, yield func([]json.RawMessage) error) error {
	if len(fields) == 0 {
		fields = []string{idField}
	}

	window := defaultResultWindow
	afterID := ""
	startAt := 0
	for {
		query := url.Values{}
		query.Set(queryJQL, listingJQL(jql, afterID))
		query.Set(queryStartAt, strconv.Itoa(startAt))
		query.Set(queryMaxResults, strconv.Itoa(c.pageSize))
		query.Set(queryFields, strings.Join(fields, ","))

		var page searchResponse
		if err := c.getJSON(ctx, searchPath, query, &page); err != nil {
			return err
		}
		if len(page.WarningMessages) > 0 {
			return fmt.Errorf("%w (%d warnings)", errSearchWarnings, len(page.WarningMessages))
		}
		if page.MaxResultWindow > 0 {
			window = page.MaxResultWindow
		}

		next, more := page.next(len(page.Issues))
		if len(page.Issues) == 0 {
			return nil
		}

		lastID, err := lastIssueID(page.Issues)
		if err != nil {
			return err
		}
		if err := yield(page.Issues); err != nil {
			return err
		}

		switch {
		case !more:
			return nil
		case next+c.pageSize > window:
			// The next page would cross the result window: continue after the last id read.
			afterID = lastID
			startAt = 0
		default:
			startAt = next
		}
	}
}

// listingJQL returns jql sorted by id and, when afterID is set, restricted to the ids after it.
func listingJQL(jql, afterID string) string {
	var conditions []string
	if strings.TrimSpace(jql) != "" {
		conditions = append(conditions, "("+jql+")")
	}
	if afterID != "" {
		conditions = append(conditions, "id > "+afterID)
	}

	if len(conditions) == 0 {
		return idOrder
	}
	return strings.Join(conditions, " AND ") + " " + idOrder
}

// lastIssueID returns the id of the last work item of a page. The id must be a number, as it is
// written into the next query.
func lastIssueID(issues []json.RawMessage) (string, error) {
	var last issueID
	if err := json.Unmarshal(issues[len(issues)-1], &last); err != nil {
		return "", fmt.Errorf("failed to decode the id of a work item: %w", err)
	}
	if _, err := strconv.ParseUint(last.ID, 10, 64); err != nil {
		return "", errors.New("the id of a work item is not a number")
	}
	return last.ID, nil
}
