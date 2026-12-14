// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"maps"
	"sync"
	"time"
)

// timer is a pending call started by an afterFunc.
type timer interface {
	// Stop cancels the call, and reports whether it did so before the call started.
	Stop() bool
}

// afterFunc calls f in its own goroutine once d has elapsed, unless the returned timer is
// stopped first.
type afterFunc func(d time.Duration, f func()) timer

// startFunc runs work in its own goroutine with ctx. The webhook starts the work that goes on
// after a delivery is answered with inflight.Go, so that the server waits for it when it stops.
type startFunc func(ctx context.Context, work func(ctx context.Context))

// realAfterFunc is the afterFunc of the wall clock.
func realAfterFunc(d time.Duration, f func()) timer {
	return time.AfterFunc(d, f)
}

// recomputeRequest tells what a recompute of a project covers.
type recomputeRequest struct {
	// signals asks for the signals items of the project.
	signals bool
	// allMonths asks for the hours items of every open month.
	allMonths bool
	// months asks for the hours items of the months with these labels (YYYY-MM), when they are
	// still open at the time of the recompute.
	months map[string]bool
}

// merge adds what other asks for to r.
func (r *recomputeRequest) merge(other recomputeRequest) {
	r.signals = r.signals || other.signals
	r.allMonths = r.allMonths || other.allMonths
	if len(other.months) == 0 {
		return
	}
	if r.months == nil {
		r.months = make(map[string]bool, len(other.months))
	}
	maps.Copy(r.months, other.months)
}

// asksHours reports whether r asks for any hours item.
func (r recomputeRequest) asksHours() bool {
	return r.allMonths || len(r.months) > 0
}

// pendingRecompute is a recompute of one project waiting for its timer.
type pendingRecompute struct {
	project jiraProject
	request recomputeRequest
	timer   timer
}

// debouncer coalesces the recomputes of every project: the first request for a project starts
// a timer of delay, and the requests that arrive before it fires join it, so a burst of changes
// in one project costs one recompute. A due recompute is started with start, given the context
// of the request that started its timer. A stopped debouncer drops its pending timers and
// accepts no request any more.
type debouncer struct {
	delay     time.Duration
	afterFunc afterFunc
	start     startFunc
	// run recomputes a project. It is called in the goroutine started by start.
	run func(project jiraProject, request recomputeRequest)

	mu sync.Mutex
	// pending holds the recomputes waiting for their timer, by project id.
	pending map[string]*pendingRecompute
	stopped bool
}

// newDebouncer returns a debouncer that starts run with start delay after the first request
// for a project.
func newDebouncer(delay time.Duration, after afterFunc, start startFunc, run func(jiraProject, recomputeRequest)) *debouncer {
	return &debouncer{
		delay:     delay,
		afterFunc: after,
		start:     start,
		run:       run,
		pending:   make(map[string]*pendingRecompute),
	}
}

// schedule asks for a recompute of project covering request. It reports whether the request
// joined a pending recompute of the project, and does nothing once the debouncer is stopped.
// The recompute is started with the values of ctx, the context of the first request for the
// project, without its cancellation: it runs after the work that asked for it has ended.
func (d *debouncer) schedule(ctx context.Context, project jiraProject, request recomputeRequest) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return false
	}

	id := string(project.ID)
	if entry, found := d.pending[id]; found {
		// The latest event names the project as it is now.
		entry.project = project
		entry.request.merge(request)
		return true
	}

	entry := &pendingRecompute{project: project}
	entry.request.merge(request)
	startCtx := context.WithoutCancel(ctx)
	entry.timer = d.afterFunc(d.delay, func() { d.fire(startCtx, id, entry) })
	d.pending[id] = entry
	return false
}

// fire starts the recompute of entry, the pending recompute of the project with id, with ctx,
// unless it was dropped or replaced in the meantime.
func (d *debouncer) fire(ctx context.Context, id string, entry *pendingRecompute) {
	d.mu.Lock()
	if d.stopped || d.pending[id] != entry {
		d.mu.Unlock()
		return
	}
	delete(d.pending, id)
	d.mu.Unlock()

	// Once removed from pending, entry is no longer written.
	d.start(ctx, func(context.Context) { d.run(entry.project, entry.request) })
}

// cancel drops the pending recompute of the project with id, if any, and reports whether there
// was one.
func (d *debouncer) cancel(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, found := d.pending[id]
	if found {
		entry.timer.Stop()
		delete(d.pending, id)
	}
	return found
}

// cancelKey drops the pending recompute of the project with key, if any, and reports whether
// there was one.
func (d *debouncer) cancelKey(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, entry := range d.pending {
		if entry.project.Key == key {
			entry.timer.Stop()
			delete(d.pending, id)
			return true
		}
	}
	return false
}

// stop drops every pending recompute and refuses the later requests. The recomputes in progress
// end on their own, on the cancellation of their context.
func (d *debouncer) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = true
	for id, entry := range d.pending {
		entry.timer.Stop()
		delete(d.pending, id)
	}
}
