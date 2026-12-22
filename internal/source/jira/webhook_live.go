// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"sync"

	"github.com/mia-platform/ibdm/internal/logger"
)

// leftProjects remembers the projects the webhook has seen leave the live status: an event that
// archives, bins or deletes them, or a read that finds them not live. Each mark carries the
// order in which it was made, so that a check of the status made before the mark is known to be
// out of date. A mark never makes a project count as not live on its own: the status Jira
// returns decides, and a mark only voids a check that started before it.
type leftProjects struct {
	mu sync.Mutex
	// last is the order of the latest mark.
	last uint64
	// byID and byKey hold the order of the latest mark of every project, by id and by key.
	byID  map[string]uint64
	byKey map[string]uint64
}

// now returns the order of the latest mark: a mark made from then on comes after it.
func (l *leftProjects) now() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// mark records that the project with id and key left the live status. An empty id or key is not
// recorded.
func (l *leftProjects) mark(id, key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byID == nil {
		l.byID = make(map[string]uint64)
		l.byKey = make(map[string]uint64)
	}
	l.last++
	if id != "" {
		l.byID[id] = l.last
	}
	if key != "" {
		l.byKey[key] = l.last
	}
}

// markedAfter reports whether project, by id or by key, was marked after the order at.
func (l *leftProjects) markedAfter(project jiraProject, at uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.byID[string(project.ID)] > at || l.byKey[project.Key] > at
}

// liveness is the outcome of a check that found a project live. It holds until the webhook
// sees the project leave the live status.
type liveness struct {
	project jiraProject
	// at is the order of the latest mark when the check started.
	at uint64
}

// holds reports whether the project is still live as far as the webhook knows: no event or read
// has shown it leaving the live status since the check started. When it has, log tells what is
// not emitted.
func (w *webhookStream) holds(log logger.Logger, live liveness, dataType string) bool {
	if !w.left.markedAfter(live.project, live.at) {
		return true
	}
	log.Debug("the project left the live status meanwhile, the item is not emitted", "project", live.project.Key, "type", dataType)
	return false
}

// checkLive reads project with the project search the project events use, and reports whether
// it is live now: the signals and hours of a project that is not live, and the work items its
// searches no longer select, are left as they are, as a sync does. A project that is not live, or that Jira does not return, is skipped
// with a Debug line; a failed read is logged with message, the data type and extra, and reported
// as failed, since the status is then unknown.
func (w *webhookStream) checkLive(ctx context.Context, log logger.Logger, project jiraProject, message, dataType string, extra ...any) (live liveness, ok, failed bool) {
	at := w.left.now()
	current, err := w.readProject(ctx, project.Key)
	switch {
	case errors.Is(err, errProjectNotVisible):
		log.Debug("the project is not found or not visible, nothing of it is recomputed or matched", append([]any{"project", project.Key}, extra...)...)
		return liveness{}, false, false
	case err != nil:
		w.fail(ctx, log, message, project.Key, dataType, nil, err, extra...)
		return liveness{}, false, true
	}

	if status := current.status(); status != projectStatusLive {
		w.left.mark(string(current.ID), current.Key)
		log.Debug("the project is not live, nothing of it is recomputed or matched", append([]any{"project", project.Key, "status", status}, extra...)...)
		return liveness{}, false, false
	}
	return liveness{project: project, at: at}, true, false
}

// issueNotFound handles a work item Jira no longer finds, deleted or no longer visible to the
// account: it is deleted from every group of issue mappings, whatever the status of its project,
// since Jira tells it is gone. A recompute of the project, when the event names it, is asked for;
// the recompute checks that the project is live.
func (w *webhookStream) issueNotFound(ctx context.Context, log logger.Logger, id string, project *idKey) {
	log.Debug("the work item is not found or not visible, it is deleted", "issue", id, "project", projectKey(project))
	w.deleteIssue(ctx, id, project)
	if project != nil {
		w.scheduleRecompute(ctx, log, jiraProject{ID: project.ID, Key: project.Key}, recomputeRequest{signals: true, allMonths: true})
	}
}
