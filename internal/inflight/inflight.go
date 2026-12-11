// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package inflight

import (
	"context"
	"sync"

	"github.com/mia-platform/ibdm/internal/logger"
)

const loggerName = "ibdm:inflight"

// Group tracks work started after a webhook response, so a shutdown can wait for it.
// The zero value is ready to use. A Group must not be copied after first use.
type Group struct {
	// mu guards closed and every call to wg.Go, so no work is added once Wait has begun.
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// Go runs work in a new goroutine with ctx, tracked by g. Once Wait has begun, work is not started:
// the refusal is logged at warn level with the logger found in ctx.
func (g *Group) Go(ctx context.Context, work func(ctx context.Context)) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		logger.FromContext(ctx).WithName(loggerName).Warn("shutting down, background work not started")
		return
	}
	g.wg.Go(func() { work(ctx) })
}

// Wait stops g from starting new work and waits for the work already running to return. It
// returns ctx.Err() when ctx is done first; the running work is not cancelled by that. Wait may be
// called more than once.
func (g *Group) Wait(ctx context.Context) error {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()

	done := make(chan struct{})
	go func() {
		// When ctx ends first this goroutine stays until the tracked work returns.
		g.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type groupKey struct{}

// WithGroup returns a copy of ctx carrying g, used by [Go].
func WithGroup(ctx context.Context, g *Group) context.Context {
	return context.WithValue(ctx, groupKey{}, g)
}

// Go runs work in a new goroutine with ctx. When ctx carries a [Group], the work is tracked by it
// and follows the rules of [Group.Go]; otherwise it runs in a plain, untracked goroutine.
func Go(ctx context.Context, work func(ctx context.Context)) {
	if g, ok := ctx.Value(groupKey{}).(*Group); ok && g != nil {
		g.Go(ctx, work)
		return
	}
	go work(ctx)
}
