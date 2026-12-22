// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"

	"github.com/mia-platform/ibdm/internal/logger"
)

const (
	projectPath       = "/project/"
	projectSearchPath = "/project/search"

	queryKeys   = "keys"
	queryStatus = "status"
	queryExpand = "expand"

	// projectExpand asks the project search for the parts of a project it leaves out by default,
	// so that the raw project a mapping reads is complete: the same response grows a little, and
	// no further call is made. The issue types and the insight are left out: they are lists and
	// counts Jira computes for every project.
	projectExpand = "description,lead,url"

	// rawValuesKey is the key of the Jira object as Jira returns it in the values of the project
	// and component data types.
	rawValuesKey = "raw"

	// projectSearchBatchSize is the number of keys of one project search: the most Jira takes.
	// It is also the page size the search asks for, below the largest page Jira serves.
	projectSearchBatchSize = 50

	// projectStatusLive is the status of a project people work in.
	projectStatusLive = "live"
	// projectStatusArchived is the status of an archived project, which the source emits and
	// reads nothing else of: the source never deprecates an item, it tells Jira's state.
	projectStatusArchived = "archived"
	// projectStatusDeleted is the status of a project in the recycle bin, which the source emits
	// and reads nothing else of, as an archived project.
	projectStatusDeleted = "deleted"
)

// projectStatuses are the statuses a project search asks for: every project, live, archived or
// in the recycle bin.
var projectStatuses = []string{projectStatusLive, projectStatusArchived, projectStatusDeleted}

// errProjectNotVisible is wrapped in the error of a configured project Jira does not find: it was
// deleted, or the token cannot see it.
var errProjectNotVisible = errors.New("not found or not visible")

// getProject reads the project with key. The project read returns the description and the lead
// without asking.
func (c *client) getProject(ctx context.Context, key string) (jiraProject, error) {
	var project jiraProject
	if err := c.getJSON(ctx, projectPath+url.PathEscape(key), nil, &project); err != nil {
		return jiraProject{}, err
	}
	return project, nil
}

// searchProjects returns the projects with keys, at most projectSearchBatchSize of them, by key,
// whatever their status, expanded with projectExpand.
func (c *client) searchProjects(ctx context.Context, keys []string) (map[string]jiraProject, error) {
	query := url.Values{
		queryKeys:       slices.Clone(keys),
		queryStatus:     slices.Clone(projectStatuses),
		queryExpand:     {projectExpand},
		queryMaxResults: {strconv.Itoa(projectSearchBatchSize)},
	}

	found := make(map[string]jiraProject, len(keys))
	err := listPages(ctx, c, projectSearchPath, query, func(page []jiraProject) error {
		for _, project := range page {
			found[project.Key] = project
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

// projectRead is the outcome of the read of a configured project.
type projectRead struct {
	key     string
	project jiraProject
	// err is errProjectNotVisible for a project Jira does not find.
	err error
}

// readProjects reads the projects with keys and returns the outcome of every key, in the order
// of keys. The projects are searched projectSearchBatchSize keys at a time; a key the search does
// not return is not found or not visible. When Jira refuses the status filter of the search, the
// projects are read one by one from then on, and a project Jira does not find is not found or
// not visible. A rate limit stop ends the reads: every key not read yet carries its error.
func (c *client) readProjects(ctx context.Context, keys []string) []projectRead {
	log := logger.FromContext(ctx).WithName(loggerName)

	reads := make([]projectRead, 0, len(keys))
	oneByOne := false
	for start := 0; start < len(keys); start += projectSearchBatchSize {
		batch := keys[start:min(start+projectSearchBatchSize, len(keys))]

		if !oneByOne {
			found, err := c.searchProjects(ctx, batch)
			if code, ok := statusCode(err); !ok || code != http.StatusBadRequest {
				reads = append(reads, searchedReads(log, batch, found, err)...)
				if errors.Is(err, ErrRateLimited) {
					return append(reads, failedReads(keys[start+len(batch):], err)...)
				}
				continue
			}
			log.Warn("jira refused the status filter of the project search, the projects are read one by one")
			oneByOne = true
		}

		for i, key := range batch {
			project, err := c.getProject(ctx, key)
			if code, ok := statusCode(err); ok && code == http.StatusNotFound {
				err = errProjectNotVisible
			}
			reads = append(reads, projectRead{key: key, project: project, err: err})
			if errors.Is(err, ErrRateLimited) {
				return append(reads, failedReads(keys[start+i+1:], err)...)
			}
		}
	}
	return reads
}

// searchedReads returns the outcome of every key of batch, searched with the result found or
// the error err. A project the search returns under a key that is not in batch is skipped.
func searchedReads(log logger.Logger, batch []string, found map[string]jiraProject, err error) []projectRead {
	if err != nil {
		return failedReads(batch, err)
	}

	reads := make([]projectRead, 0, len(batch))
	for _, key := range batch {
		project, ok := found[key]
		if !ok {
			reads = append(reads, projectRead{key: key, err: errProjectNotVisible})
			continue
		}
		reads = append(reads, projectRead{key: key, project: project})
		delete(found, key)
	}
	for _, key := range slices.Sorted(maps.Keys(found)) {
		log.Warn("jira returned a project under a key that is not configured, it is skipped", "project", key)
	}
	return reads
}

// failedReads returns the outcome of every key of keys failing with err.
func failedReads(keys []string, err error) []projectRead {
	reads := make([]projectRead, 0, len(keys))
	for _, key := range keys {
		reads = append(reads, projectRead{key: key, err: err})
	}
	return reads
}

// status returns the status of project: deleted when it is in the recycle bin, archived, or
// live.
func (p jiraProject) status() string {
	switch {
	case p.Deleted:
		return projectStatusDeleted
	case p.Archived:
		return projectStatusArchived
	default:
		return projectStatusLive
	}
}

// projectValues returns the values of the project data type for project: its normalized values,
// and the project as Jira returns it under rawValuesKey.
func (s *Source) projectValues(project jiraProject) map[string]any {
	var category any
	if project.ProjectCategory != nil {
		category = map[string]any{keyID: string(project.ProjectCategory.ID), keyName: project.ProjectCategory.Name}
	}

	return map[string]any{
		projectValuesKey: map[string]any{
			keyID:            string(project.ID),
			keyKey:           project.Key,
			keyName:          project.Name,
			"projectTypeKey": project.ProjectTypeKey,
			"category":       category,
			keyURL:           s.site.browseURL(project.Key),
			"status":         project.status(),
		},
		rawValuesKey: project.Raw,
	}
}

// readProjects reads the projects of the sync and returns those found: every project the
// account may browse, sorted by key, or the configured projects, in the order of the keys. A
// configured project that cannot be read is handed to failProject.
func (r *syncRun) readProjects(ctx context.Context) []jiraProject {
	if r.source.allProjects {
		return r.readAllProjects(ctx)
	}

	reads := r.source.client.readProjects(ctx, r.source.projectKeys)

	projects := make([]jiraProject, 0, len(reads))
	for _, read := range reads {
		if read.err != nil {
			r.failProject(ctx, read.key, read.err)
			continue
		}
		projects = append(projects, read.project)
	}
	return projects
}

// syncProjects reads the projects of the sync, then the requested data types of each on at most
// maxConcurrency workers, and returns once every worker has ended.
func (r *syncRun) syncProjects(ctx context.Context, reads syncReads) {
	projects := r.readProjects(ctx)
	work := make(chan jiraProject)

	var workers sync.WaitGroup
	for range min(r.source.maxConcurrency, len(projects)) {
		workers.Go(func() {
			for project := range work {
				r.syncProject(ctx, reads, project)
			}
		})
	}

feed:
	for _, project := range projects {
		select {
		case work <- project:
		case <-ctx.Done():
			break feed
		}
	}
	close(work)
	workers.Wait()
}

// syncProject emits the requested data types for project. Nothing but the project is emitted for
// a project that is not live: archived, or in the recycle bin. A failing part is handed to fail
// and the next part runs.
func (r *syncRun) syncProject(ctx context.Context, reads syncReads, project jiraProject) {
	if ctx.Err() != nil {
		return
	}

	key := project.Key
	if reads.project.enabled {
		if err := r.emit(ctx, projectType, r.source.projectValues(project), reads.project.targets); err != nil {
			r.fail(ctx, key, projectType, nil, err)
			return
		}
	}

	if status := project.status(); status != projectStatusLive {
		r.log.Debug("the project is not live, nothing else is read for it", "project", key, "status", status)
		return
	}

	r.syncContent(ctx, reads, project)
}

// syncContent reads and emits the requested data types of the content of project, a live
// project, in the fixed order of knownTypes. A failing part is handed to fail and the next part
// runs.
func (r *syncRun) syncContent(ctx context.Context, reads syncReads, project jiraProject) {
	key := project.Key
	if reads.component.enabled && ctx.Err() == nil {
		if err := r.syncComponents(ctx, project, reads.component.targets); err != nil {
			r.fail(ctx, key, componentType, nil, err)
		}
	}

	for _, group := range reads.issues {
		if ctx.Err() != nil {
			return
		}
		if err := r.syncIssues(ctx, project, group); err != nil {
			r.fail(ctx, key, issueType, group.mappings, err)
		}
	}

	if len(reads.signals) > 0 && ctx.Err() == nil {
		r.syncSignals(ctx, project, reads.signals)
	}

	if len(reads.hours) > 0 && ctx.Err() == nil {
		r.syncHours(ctx, project, reads.hours)
	}
}
