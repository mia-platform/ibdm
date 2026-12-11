// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"net/url"
)

const (
	projectPath = "/project/"

	// projectStatusLive is the status of a project people work in.
	projectStatusLive = "live"
	// projectStatusArchived is the status of an archived project, which the source emits and
	// reads nothing else of: the source never deprecates an item, it tells Jira's state.
	projectStatusArchived = "archived"
)

// errProjectNotVisible is wrapped in the error of a configured project Jira does not find: it was
// deleted, or the token cannot see it.
var errProjectNotVisible = errors.New("not found or not visible")

// getProject reads the project with key.
func (c *client) getProject(ctx context.Context, key string) (jiraProject, error) {
	var project jiraProject
	if err := c.getJSON(ctx, projectPath+url.PathEscape(key), nil, &project); err != nil {
		return jiraProject{}, err
	}
	return project, nil
}

// projectValues returns the values of the project data type for project.
func (s *Source) projectValues(project jiraProject) map[string]any {
	var category any
	if project.ProjectCategory != nil {
		category = map[string]any{keyID: string(project.ProjectCategory.ID), keyName: project.ProjectCategory.Name}
	}

	status := projectStatusLive
	if project.Archived {
		status = projectStatusArchived
	}

	return map[string]any{
		projectValuesKey: map[string]any{
			keyID:            string(project.ID),
			keyKey:           project.Key,
			keyName:          project.Name,
			"projectTypeKey": project.ProjectTypeKey,
			"category":       category,
			keyURL:           s.site.browseURL(project.Key),
			"status":         status,
		},
	}
}

// syncProject reads the project with key and emits the requested data types for it. An archived
// project is emitted and nothing else is read for it. A failing part is handed to fail and the
// next part runs.
func (r *syncRun) syncProject(ctx context.Context, reads syncReads, key string) {
	if ctx.Err() != nil {
		return
	}

	project, err := r.source.client.getProject(ctx, key)
	if err != nil {
		r.failProject(ctx, key, err)
		return
	}

	if reads.project.enabled {
		if err := r.emit(ctx, projectType, r.source.projectValues(project), reads.project.targets); err != nil {
			r.fail(ctx, key, projectType, nil, err)
			return
		}
	}

	if project.Archived {
		r.log.Debug("the project is archived, nothing else is read for it", "project", key)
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
