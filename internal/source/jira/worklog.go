// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

const (
	// queryStartedAfter and queryStartedBefore bound the start time of the worklogs read, in Unix
	// milliseconds.
	queryStartedAfter  = "startedAfter"
	queryStartedBefore = "startedBefore"
)

// listWorklogs reads the worklogs of the work item with id that started between after and
// before, as Jira filters them, following the pages Jira serves with its default page size.
// Every worklog returned has a start time. Jira returns only the worklogs the account may see.
func (c *client) listWorklogs(ctx context.Context, id string, after, before time.Time) ([]jiraWorklog, error) {
	query := url.Values{
		queryStartedAfter:  {strconv.FormatInt(after.UnixMilli(), 10)},
		queryStartedBefore: {strconv.FormatInt(before.UnixMilli(), 10)},
	}

	var worklogs []jiraWorklog
	newPage := func() startAtPage[jiraWorklog] { return &worklogPage{} }
	err := listPagesOf(ctx, c, issuePath+url.PathEscape(id)+worklogPath, query, newPage, func(page []jiraWorklog) error {
		for _, worklog := range page {
			if worklog.Started == nil {
				return errWorklogWithoutStart
			}
		}
		worklogs = append(worklogs, page...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return worklogs, nil
}

// results returns the worklogs of the page.
func (p *worklogPage) results() []jiraWorklog {
	return p.Worklogs
}

// following returns the startAt of the page of worklogs that follows. Jira documents the total of
// a worklog page as the number of worklogs on that page, so it is not trusted as the number of
// all of them: the listing goes on while a page is full, holding maxResults worklogs, or while
// the total reports worklogs past the page, and ends on a page that is neither, or on isLast. An
// empty page is the last one, and an error when the total reports worklogs from where it
// starts: a total computed without them would be too low.
func (p *worklogPage) following() (int, bool, error) {
	count := len(p.Worklogs)
	if count == 0 {
		if p.Total > p.StartAt {
			return 0, false, fmt.Errorf("%w (an empty page at %d of %d)", errIncompleteWorklogs, p.StartAt, p.Total)
		}
		return 0, false, nil
	}

	next := p.StartAt + count
	if p.IsLast != nil {
		return next, !*p.IsLast, nil
	}
	return next, next < p.Total || (p.MaxResults > 0 && count >= p.MaxResults), nil
}
