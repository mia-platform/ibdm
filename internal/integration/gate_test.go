// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// gate holds the requests of a fake until the test opens it, so a test can act while ibdm waits
// for an answer without sleeping. The test cleanup opens it, so no request stays held.
type gate struct {
	arrived     chan struct{}
	arriveOnce  sync.Once
	release     chan struct{}
	releaseOnce sync.Once
}

// newGate returns a closed gate.
func newGate(t *testing.T) *gate {
	t.Helper()

	g := &gate{arrived: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(g.open)
	return g
}

// hold blocks the request r until the gate is opened, and reports whether it was: false means the
// client went away first.
func (g *gate) hold(r *http.Request) bool {
	g.arriveOnce.Do(func() { close(g.arrived) })

	select {
	case <-g.release:
		return true
	case <-r.Context().Done():
		return false
	}
}

// open lets every held and later request through.
func (g *gate) open() {
	g.releaseOnce.Do(func() { close(g.release) })
}

// waitArrived waits up to timeout for a first request to be held.
func (g *gate) waitArrived(t *testing.T, timeout time.Duration) {
	t.Helper()

	select {
	case <-g.arrived:
	case <-time.After(timeout):
		require.FailNow(t, "no request reached the gate", "within %s", timeout)
	}
}
