// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/mia-platform/ibdm/internal/logger"
)

// allProjectsScopeMessage is the start line of a sync or a webhook that reads every project the
// account may browse.
const allProjectsScopeMessage = "the scope is every visible project: every project the account may browse is read"

// errProjectList is wrapped in the error of a sync that could not list every visible project.
var errProjectList = errors.New("the list of the visible projects")

// logScope logs, at start, that the source reads every project the account may browse, when it
// does. Nothing is logged for configured projects.
func (s *Source) logScope(log logger.Logger) {
	if s.allProjects {
		log.Info(allProjectsScopeMessage)
	}
}

// readAllProjects returns every project the account may browse, whatever its status, sorted by
// key. The project search is paged by startAt, projectSearchBatchSize projects at a time, until
// Jira reports the last page or serves an empty one. When Jira refuses the status filter, the
// search runs again without it, which returns the live projects only: archived projects and
// those in the recycle bin are then not seen. When a page cannot be read, the projects of the
// earlier pages are returned with the error.
func (c *client) readAllProjects(ctx context.Context) ([]jiraProject, error) {
	projects, err := c.searchAllProjects(ctx, true)
	if code, ok := statusCode(err); ok && code == http.StatusBadRequest {
		log := logger.FromContext(ctx).WithName(loggerName)
		log.Warn("jira refused the status filter of the project search, only the live projects are read: archived projects and those in the recycle bin are not seen in this run")
		projects, err = c.searchAllProjects(ctx, false)
	}
	return projects, err
}

// searchAllProjects lists every project the project search returns without keys, expanded with
// projectExpand, asking for every status when withStatus is set, and returns them sorted by key. A project listed twice,
// as when a project is created while the pages are read, is kept once; a project without a key
// cannot be read further and is skipped. When a page cannot be read, the projects of the earlier
// pages are returned with the error.
func (c *client) searchAllProjects(ctx context.Context, withStatus bool) ([]jiraProject, error) {
	query := url.Values{
		queryExpand:     {projectExpand},
		queryMaxResults: {strconv.Itoa(projectSearchBatchSize)},
	}
	if withStatus {
		query[queryStatus] = slices.Clone(projectStatuses)
	}

	found := make(map[string]jiraProject)
	err := listPages(ctx, c, projectSearchPath, query, func(page []jiraProject) error {
		for _, project := range page {
			if _, seen := found[project.Key]; project.Key != "" && !seen {
				found[project.Key] = project
			}
		}
		return nil
	})

	projects := slices.SortedFunc(maps.Values(found), func(a, b jiraProject) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return projects, err
}

// readAllProjects reads every project the account may browse. A failure of the listing is
// handed to failProjectList, and the projects listed before it are returned.
func (r *syncRun) readAllProjects(ctx context.Context) []jiraProject {
	projects, err := r.source.client.readAllProjects(ctx)
	if err != nil {
		r.failProjectList(ctx, err)
	}
	return projects
}

// failProjectList handles a listing of the visible projects that failed. A Retry-After above the
// maximum wait stops the sync; a listing that ended because the sync is stopping is neither
// logged nor collected. Every other failure is logged and collected, and the projects listed
// before it are read.
func (r *syncRun) failProjectList(ctx context.Context, err error) {
	switch {
	case errors.Is(err, ErrRateLimited):
		r.stop("", projectType, fmt.Errorf("%w: %w", errProjectList, err))
		return
	case ctx.Err() != nil:
		return
	}

	r.log.Error("the visible projects cannot all be listed, only those listed are read", "type", projectType, "error", err.Error())

	r.mu.Lock()
	defer r.mu.Unlock()
	r.failedParts++
	r.errs = append(r.errs, fmt.Errorf("%w: %w", errProjectList, err))
}
