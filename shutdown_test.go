// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/pipeline"
)

// testTimeout bounds the waits of these tests.
const testTimeout = 5 * time.Second

// lockedBuffer is a strings.Builder safe for concurrent use.
type lockedBuffer struct {
	mu      sync.Mutex
	builder strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.builder.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.builder.String()
}

func TestExitCode(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		err      error
		sig      os.Signal
		expected int
	}{
		"success":                                {expected: 0},
		"success after a signal":                 {sig: syscall.SIGTERM, expected: 0},
		"failure":                                {err: errors.New("failure"), expected: 1},
		"failure after a signal":                 {err: errors.New("failure"), sig: syscall.SIGTERM, expected: 1},
		"sync interrupted by SIGTERM":            {err: pipeline.ErrInterrupted, sig: syscall.SIGTERM, expected: 143},
		"sync interrupted by SIGINT":             {err: pipeline.ErrInterrupted, sig: os.Interrupt, expected: 130},
		"sync interrupted with a source error":   {err: fmt.Errorf("%w: %w", pipeline.ErrInterrupted, errors.New("failure")), sig: syscall.SIGTERM, expected: 143},
		"sync interrupted without a signal":      {err: pipeline.ErrInterrupted, expected: 1},
		"shutdown deadline reached":              {err: pipeline.ErrShutdownDeadline, sig: syscall.SIGTERM, expected: 1},
		"signal that is not a system signal":     {err: pipeline.ErrInterrupted, sig: fakeSignal{}, expected: 1},
		"interrupted and shutdown deadline both": {err: errors.Join(pipeline.ErrInterrupted, pipeline.ErrShutdownDeadline), sig: syscall.SIGTERM, expected: 143},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, test.expected, exitCode(test.err, test.sig))
		})
	}
}

// fakeSignal is an os.Signal that is not a syscall.Signal.
type fakeSignal struct{}

func (fakeSignal) String() string { return "fake" }
func (fakeSignal) Signal()        {}

func TestWatchShutdown(t *testing.T) {
	t.Parallel()

	buffer := new(lockedBuffer)
	log := logger.NewLogger(buffer)
	signals := make(chan os.Signal, 1)
	var resets int
	resetDone := make(chan struct{})

	ctx, received := watchShutdown(logger.WithContext(t.Context(), log), signals, func() {
		resets++
		close(resetDone)
	})
	assert.Nil(t, received(), "no signal yet")
	require.NoError(t, ctx.Err())

	signals <- syscall.SIGTERM
	select {
	case <-ctx.Done():
	case <-time.After(testTimeout):
		require.FailNow(t, "the context was not cancelled by the signal")
	}

	<-resetDone
	assert.Equal(t, 1, resets, "the default behaviour is restored after the first signal")
	assert.Equal(t, syscall.SIGTERM, received())
	assert.Contains(t, buffer.String(), `"signal received"`)
	assert.Contains(t, buffer.String(), syscall.SIGTERM.String())
}

func TestWatchShutdownEndsWithItsContext(t *testing.T) {
	t.Parallel()

	parent, cancel := context.WithCancel(t.Context())
	ctx, received := watchShutdown(parent, make(chan os.Signal), func() {
		assert.Fail(t, "reset without a signal")
	})
	cancel()

	select {
	case <-ctx.Done():
	case <-time.After(testTimeout):
		require.FailNow(t, "the context did not follow its parent")
	}
	assert.Nil(t, received())
}
