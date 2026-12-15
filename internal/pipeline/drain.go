// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package pipeline

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
)

// gracePeriod bounds the shutdown of a pipeline: once its intake context is cancelled, the data
// already read and the webhook work already started have this long to reach the destination. It is
// below the 30 seconds Kubernetes grants by default between the termination signal and the kill, so
// the pipeline can finish on its own before an orchestrator such as Kubernetes kills the process.
const gracePeriod = 25 * time.Second

// drainer holds the drain context, which outlives the intake context of a pipeline run: the
// mapping, the destination, the server and the closing of the source keep working on it after the
// intake context is cancelled, until the grace period ends or the run returns.
type drainer struct {
	ctx    context.Context
	cancel context.CancelCauseFunc

	gracePeriod time.Duration
	log         logger.Logger
	stopAfter   func() bool

	// mu guards the fields below, so the deadline timer never acts on a finished run.
	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
	finished bool
}

// newDrain returns the drain context of a run whose intake context is intake. It keeps the values
// of intake, and is cancelled gracePeriod after the grace period starts, with ErrShutdownDeadline
// as its cause, or when finish is called. The grace period starts when intake is cancelled.
func newDrain(intake context.Context, gracePeriod time.Duration) *drainer {
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(intake))
	d := &drainer{
		ctx:         ctx,
		cancel:      cancel,
		gracePeriod: gracePeriod,
		log:         logger.FromContext(intake).WithName(loggerName),
	}
	d.stopAfter = context.AfterFunc(intake, func() { d.startGracePeriod(reasonCancelled) })
	return d
}

const (
	// reasonCancelled is the shutdown reason when the intake context is cancelled.
	reasonCancelled = "context cancelled"
	// reasonServerFailed is the shutdown reason when the server ends on its own with an error.
	reasonServerFailed = "server failed"
)

// startGracePeriod starts the deadline timer, when it has not started yet: it runs when the intake
// context is cancelled, or when the run stops for another reason and its draining must be bounded
// as well.
func (d *drainer) startGracePeriod(reason string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.finished || !d.deadline.IsZero() {
		return
	}

	d.log.Info("shutting down", "reason", reason, "gracePeriod", d.gracePeriod.String())
	d.deadline = time.Now().Add(d.gracePeriod)
	d.timer = time.AfterFunc(d.gracePeriod, d.reachDeadline)
}

// reachDeadline runs at the end of the grace period: it cancels the drain context.
func (d *drainer) reachDeadline() {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.finished {
		return
	}

	d.log.Warn("shutdown deadline reached, stopping before draining completed")
	d.cancel(ErrShutdownDeadline)
}

// timeLeft returns the time left before the deadline, never negative, or the whole grace period
// when the grace period has not started.
func (d *drainer) timeLeft() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.deadline.IsZero() {
		return d.gracePeriod
	}
	return max(time.Until(d.deadline), 0)
}

// shuttingDown reports whether the grace period has started.
func (d *drainer) shuttingDown() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.deadline.IsZero()
}

// deadlineReached reports whether the grace period ended before the run finished.
func (d *drainer) deadlineReached() bool {
	return errors.Is(context.Cause(d.ctx), ErrShutdownDeadline)
}

// finish stops the deadline timer and cancels the drain context, which also ends the work still
// waiting on it. It is called once, when the run returns.
func (d *drainer) finish() {
	d.stopAfter()

	d.mu.Lock()
	d.finished = true
	if d.timer != nil {
		d.timer.Stop()
	}
	d.mu.Unlock()

	d.cancel(context.Canceled)
}
