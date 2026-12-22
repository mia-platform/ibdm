// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"slices"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	eventProjectCreated = "project_created"
	eventProjectUpdated = "project_updated"
	// eventProjectDeleted is sent when a project is deleted for good, out of the recycle bin.
	eventProjectDeleted = "project_deleted"
	// eventProjectArchived is sent when a project is archived.
	eventProjectArchived = "project_archived"
	// eventProjectRestoredArchived is sent when an archived project is restored.
	eventProjectRestoredArchived = "project_restored_archived"
	// eventProjectSoftDeleted is sent when a project is moved to the recycle bin.
	eventProjectSoftDeleted = "project_soft_deleted"
	// eventProjectRestoredDeleted is sent when a project is restored from the recycle bin.
	eventProjectRestoredDeleted = "project_restored_deleted"
)

// projectLeavingEvents lists the project events after which the project is no longer live.
var projectLeavingEvents = []string{eventProjectArchived, eventProjectSoftDeleted}

// projectChanged handles a project event that does not delete the project for good: created,
// updated, archived, moved to the recycle bin, or restored from either. It reads the project
// again, as a sync reads it, and emits it with its status: live, archived, or deleted when it is
// in the recycle bin. Nothing else is emitted or deleted for the project. A project that is not
// live loses its pending recompute, and one in progress emits nothing more: the searches no
// longer select its work items, and a sync leaves its signals and hours as they were.
func (w *webhookStream) projectChanged(ctx context.Context, payload webhookPayload) {
	log := eventLog(ctx, payload.WebhookEvent)
	if payload.Project == nil || payload.Project.Key == "" {
		log.Warn("the event names no project, it is ignored")
		return
	}
	key := payload.Project.Key
	if !w.inScope(log, key) {
		return
	}
	if slices.Contains(projectLeavingEvents, payload.WebhookEvent) {
		w.left.mark(string(payload.Project.ID), key)
		w.dropRecompute(log, key, string(payload.Project.ID))
	}
	if !w.reads.project.enabled {
		log.Debug("the project data type is not requested, nothing is read", "project", key)
		return
	}

	project, err := w.readProject(ctx, key)
	if err != nil {
		w.fail(ctx, log, "the project cannot be read, it is not emitted", key, projectType, nil, err)
		return
	}
	if project.status() != projectStatusLive {
		w.left.mark(string(project.ID), key)
		w.dropRecompute(log, key, string(project.ID))
	}
	w.emit(ctx, projectType, source.DataOperationUpsert, w.source.projectValues(project), w.reads.project.targets)
}

// readProject reads the project with key with the project search asking for every status, or
// alone when Jira refuses the status filter. A project Jira does not return is
// errProjectNotVisible.
func (w *webhookStream) readProject(ctx context.Context, key string) (jiraProject, error) {
	// readProjects returns one outcome for every key it is given.
	read := w.source.client.readProjects(ctx, []string{key})[0]
	return read.project, read.err
}

// dropRecompute drops the pending recompute of the project with id and key, if any. With an
// empty id, the pending recompute is found by key.
func (w *webhookStream) dropRecompute(log logger.Logger, key, id string) {
	dropped := false
	if id != "" {
		dropped = w.recomputes.cancel(id)
	} else {
		dropped = w.recomputes.cancelKey(key)
	}
	if dropped {
		log.Debug("the project is not live, its pending recompute is dropped", "project", key)
	}
}

// projectDeleted emits the deletes of the project of a project_deleted event, of its signals
// and aggregate items of project scope and of its hours items of the open months, and drops its
// pending recompute. Its components, work items, items of component scope and hours of frozen
// months stay.
func (w *webhookStream) projectDeleted(ctx context.Context, payload webhookPayload) {
	log := eventLog(ctx, payload.WebhookEvent)
	if payload.Project == nil || payload.Project.Key == "" || payload.Project.ID == "" {
		log.Warn("the event names no project, it is ignored")
		return
	}
	project := jiraProject{ID: payload.Project.ID, Key: payload.Project.Key}
	if !w.inScope(log, project.Key) {
		return
	}
	w.left.mark(string(project.ID), project.Key)
	w.recomputes.cancel(string(project.ID))

	if w.reads.project.enabled {
		w.emit(ctx, projectType, source.DataOperationDelete, map[string]any{projectValuesKey: projectRef(project)}, w.reads.project.targets)
	}
	for _, group := range w.reads.signals {
		if group.spec.Scope != scopeProject {
			continue
		}
		w.emit(ctx, group.dataType, source.DataOperationDelete, map[string]any{projectValuesKey: projectRef(project)}, group.targets)
	}
	if len(w.reads.hours) == 0 {
		return
	}
	window, err := w.source.hoursWindowAt(timeSource())
	if err != nil {
		w.fail(ctx, log, "the open months are unknown, the hours items are not deleted", project.Key, worklogTotalType, nil, err)
		return
	}
	for _, month := range window.months {
		for _, group := range w.reads.hours {
			values := map[string]any{projectValuesKey: projectRef(project), monthValuesKey: month.label()}
			w.emit(ctx, worklogTotalType, source.DataOperationDelete, values, group.targets)
		}
	}
}
