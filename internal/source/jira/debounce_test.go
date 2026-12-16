// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingRecomputes records the recomputes a debouncer runs.
type recordingRecomputes struct {
	mu   sync.Mutex
	runs []recomputeRun
}

// recomputeRun is one recompute run by a debouncer.
type recomputeRun struct {
	project jiraProject
	request recomputeRequest
}

func (r *recordingRecomputes) run(_ context.Context, project jiraProject, request recomputeRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs = append(r.runs, recomputeRun{project: project, request: request})
}

func (r *recordingRecomputes) recorded() []recomputeRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recomputeRun(nil), r.runs...)
}

// startInline runs work in the calling goroutine, the goroutine of the timer.
func startInline(ctx context.Context, work func(context.Context)) {
	work(ctx)
}

var (
	testProject      = jiraProject{ID: testProjectID, Key: testProjectKey}
	testOtherProject = jiraProject{ID: testOtherProjectID, Key: testOtherKey}
)

func TestDebouncerCoalescesPerProject(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	recomputes := &recordingRecomputes{}
	d := newDebouncer(time.Minute, clock.afterFunc, startInline, recomputes.run)

	assert.Equal(t, recomputeScheduled, d.schedule(t.Context(), testProject, recomputeRequest{months: map[string]bool{"2026-01": true}}))
	clock.advance(30 * time.Second)
	assert.Equal(t, recomputeJoined, d.schedule(t.Context(), jiraProject{ID: testProjectID, Key: "RENAMED"}, recomputeRequest{signals: true}))
	assert.Equal(t, recomputeJoined, d.schedule(t.Context(), testProject, recomputeRequest{months: map[string]bool{"2025-12": true}}))
	assert.Equal(t, recomputeScheduled, d.schedule(t.Context(), testOtherProject, recomputeRequest{allMonths: true}))
	assert.Equal(t, 2, clock.started())

	clock.advance(29 * time.Second)
	clock.settle()
	assert.Empty(t, recomputes.recorded(), "no recompute before the delay of the first request")

	clock.advance(time.Second)
	clock.settle()
	runs := recomputes.recorded()
	require.Len(t, runs, 1)
	assert.Equal(t, testProject, runs[0].project, "the latest event names the project")
	assert.Equal(t, recomputeRequest{signals: true, months: map[string]bool{"2025-12": true, "2026-01": true}}, runs[0].request)

	clock.advance(30 * time.Second)
	clock.settle()
	runs = recomputes.recorded()
	require.Len(t, runs, 2)
	assert.Equal(t, recomputeRun{project: testOtherProject, request: recomputeRequest{allMonths: true}}, runs[1])
}

func TestDebouncerCancel(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	recomputes := &recordingRecomputes{}
	d := newDebouncer(time.Minute, clock.afterFunc, startInline, recomputes.run)

	d.schedule(t.Context(), testProject, recomputeRequest{signals: true})
	assert.True(t, d.cancel(testProjectID), "the pending recompute is dropped")
	assert.False(t, d.cancel(testProjectID), "nothing is pending any more")
	assert.False(t, d.cancel(testOtherProjectID), "nothing was pending")
	clock.advance(time.Minute)
	clock.settle()
	assert.Empty(t, recomputes.recorded())

	assert.Equal(t, recomputeScheduled, d.schedule(t.Context(), testProject, recomputeRequest{allMonths: true}), "a request after a cancel starts a new timer")
	clock.advance(time.Minute)
	clock.settle()
	assert.Equal(t, []recomputeRun{{project: testProject, request: recomputeRequest{allMonths: true}}}, recomputes.recorded())
}

func TestDebouncerCancelKey(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	recomputes := &recordingRecomputes{}
	d := newDebouncer(time.Minute, clock.afterFunc, startInline, recomputes.run)

	d.schedule(t.Context(), testProject, recomputeRequest{signals: true})
	d.schedule(t.Context(), testOtherProject, recomputeRequest{signals: true})
	assert.True(t, d.cancelKey(testProjectKey), "the pending recompute is found by key")
	assert.False(t, d.cancelKey(testProjectKey), "nothing is pending any more")
	assert.False(t, d.cancelKey("NOPE"), "nothing was pending")
	clock.advance(time.Minute)
	clock.settle()
	assert.Equal(t, []recomputeRun{{project: testOtherProject, request: recomputeRequest{signals: true}}}, recomputes.recorded(),
		"the other project keeps its recompute")
}

func TestDebouncerIgnoresAReplacedTimer(t *testing.T) {
	t.Parallel()

	recomputes := &recordingRecomputes{}
	var fires []func()
	after := func(_ time.Duration, f func()) timer {
		fires = append(fires, f)
		return &fakeTimer{clock: &fakeClock{}, fired: true}
	}
	d := newDebouncer(time.Minute, after, startInline, recomputes.run)

	d.schedule(t.Context(), testProject, recomputeRequest{signals: true})
	d.cancel(testProjectID)
	d.schedule(t.Context(), testProject, recomputeRequest{allMonths: true})
	require.Len(t, fires, 2)

	// The first timer could not be stopped in time: its call must not run the new request early.
	fires[0]()
	assert.Empty(t, recomputes.recorded())
	fires[1]()
	assert.Equal(t, []recomputeRun{{project: testProject, request: recomputeRequest{allMonths: true}}}, recomputes.recorded())
}

func TestDebouncerStop(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	recomputes := &recordingRecomputes{}
	d := newDebouncer(time.Minute, clock.afterFunc, startInline, recomputes.run)

	d.schedule(t.Context(), testProject, recomputeRequest{signals: true})
	d.schedule(t.Context(), testOtherProject, recomputeRequest{signals: true})
	assert.Equal(t, 2, d.stop(), "the pending recomputes of both projects are dropped")
	assert.Empty(t, d.pending)
	assert.Equal(t, recomputeDropped, d.schedule(t.Context(), testProject, recomputeRequest{signals: true}))
	assert.Empty(t, d.pending, "a stopped debouncer accepts no request")

	clock.advance(time.Hour)
	clock.settle()
	assert.Empty(t, recomputes.recorded())
}

func TestDebouncerStartsWithTheContextOfTheFirstRequest(t *testing.T) {
	t.Parallel()

	type key struct{}
	clock := &fakeClock{}
	recomputes := &recordingRecomputes{}
	started := make(chan context.Context, 1)
	start := func(ctx context.Context, work func(context.Context)) {
		started <- ctx
		work(ctx)
	}
	ran := make(chan context.Context, 1)
	d := newDebouncer(time.Minute, clock.afterFunc, start, func(ctx context.Context, project jiraProject, request recomputeRequest) {
		ran <- ctx
		recomputes.run(ctx, project, request)
	})

	first, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "first"))
	d.schedule(first, testProject, recomputeRequest{signals: true})
	d.schedule(context.WithValue(t.Context(), key{}, "second"), testProject, recomputeRequest{allMonths: true})
	cancel()
	clock.advance(time.Minute)
	clock.settle()

	require.Len(t, started, 1)
	ctx := <-started
	assert.Equal(t, "first", ctx.Value(key{}), "the recompute keeps the values of the request that started its timer")
	require.ErrorIs(t, ctx.Err(), context.Canceled, "the recompute keeps the cancellation of the request that started its timer")
	require.Len(t, ran, 1)
	assert.Equal(t, ctx, <-ran, "the recompute runs on the context it is started with")
	assert.Equal(t, []recomputeRun{{project: testProject, request: recomputeRequest{signals: true, allMonths: true}}}, recomputes.recorded())
}

func TestDebouncerWallClock(t *testing.T) {
	t.Parallel()

	done := make(chan recomputeRun, 1)
	d := newDebouncer(time.Millisecond, realAfterFunc, startInline, func(_ context.Context, project jiraProject, request recomputeRequest) {
		done <- recomputeRun{project: project, request: request}
	})
	d.schedule(t.Context(), testProject, recomputeRequest{signals: true})

	select {
	case run := <-done:
		assert.Equal(t, testProject, run.project)
	case <-time.After(promptly):
		t.Fatal("the recompute did not run")
	}
}

func TestRecomputeRequestMerge(t *testing.T) {
	t.Parallel()

	var request recomputeRequest
	assert.False(t, request.asksHours())

	request.merge(recomputeRequest{signals: true})
	assert.Equal(t, recomputeRequest{signals: true}, request)
	assert.False(t, request.asksHours())

	request.merge(recomputeRequest{months: map[string]bool{"2026-01": true}})
	assert.True(t, request.asksHours())
	request.merge(recomputeRequest{allMonths: true})
	assert.Equal(t, recomputeRequest{signals: true, allMonths: true, months: map[string]bool{"2026-01": true}}, request)
}
