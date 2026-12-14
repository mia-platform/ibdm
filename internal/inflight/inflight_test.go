// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package inflight

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
)

// testTimeout bounds every wait of a test that does not run in a synctest bubble.
const testTimeout = 5 * time.Second

// syncBuffer is a bytes.Buffer safe for concurrent use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type ctxKey struct{}

func TestGoWithoutGroup(t *testing.T) {
	t.Parallel()

	ctx := context.WithValue(t.Context(), ctxKey{}, "my-value")
	received := make(chan any, 1)
	Go(ctx, func(ctx context.Context) {
		received <- ctx.Value(ctxKey{})
	})

	select {
	case value := <-received:
		require.Equal(t, "my-value", value)
	case <-time.After(testTimeout):
		t.Fatal("the work did not run")
	}
}

func TestGoWithGroup(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		group := new(Group)
		ctx := WithGroup(context.WithValue(t.Context(), ctxKey{}, "my-value"), group)

		release := make(chan struct{})
		var received any
		Go(ctx, func(ctx context.Context) {
			<-release
			received = ctx.Value(ctxKey{})
		})

		waitReturned := make(chan error, 1)
		go func() { waitReturned <- group.Wait(t.Context()) }()

		synctest.Wait()
		select {
		case <-waitReturned:
			t.Fatal("Wait returned while the work was running")
		default:
		}

		close(release)
		require.NoError(t, <-waitReturned)
		require.Equal(t, "my-value", received)
	})
}

func TestWaitWithoutWork(t *testing.T) {
	t.Parallel()

	var group Group
	require.NoError(t, group.Wait(t.Context()))
	require.NoError(t, group.Wait(t.Context()), "Wait may be called again")
}

func TestWaitReturnsAfterTheWorkEnds(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var group Group
		ended := false
		group.Go(t.Context(), func(context.Context) {
			time.Sleep(time.Second)
			ended = true
		})

		require.NoError(t, group.Wait(t.Context()))
		require.True(t, ended)
	})
}

func TestWaitTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var group Group
		release := make(chan struct{})
		ended := make(chan struct{})
		group.Go(t.Context(), func(context.Context) {
			<-release
			close(ended)
		})

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		require.ErrorIs(t, group.Wait(ctx), context.DeadlineExceeded)
		require.Equal(t, time.Second, time.Since(start))

		// The work is not cancelled by the timeout and still ends on its own.
		close(release)
		<-ended
		require.NoError(t, group.Wait(t.Context()))
	})
}

func TestWaitCanceled(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var group Group
		release := make(chan struct{})
		group.Go(t.Context(), func(context.Context) { <-release })

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.ErrorIs(t, group.Wait(ctx), context.Canceled)

		close(release)
		require.NoError(t, group.Wait(t.Context()))
	})
}

func TestGoAfterWaitDoesNotStartTheWork(t *testing.T) {
	t.Parallel()

	tests := map[string]func(ctx context.Context, group *Group, work func(context.Context)){
		"group method": func(ctx context.Context, group *Group, work func(context.Context)) {
			group.Go(ctx, work)
		},
		"package function": func(ctx context.Context, group *Group, work func(context.Context)) {
			Go(WithGroup(ctx, group), work)
		},
	}

	for name, startWork := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				buffer := new(syncBuffer)
				ctx := logger.WithContext(t.Context(), logger.NewLogger(buffer))

				var group Group
				require.NoError(t, group.Wait(ctx))

				started := false
				startWork(ctx, &group, func(context.Context) { started = true })
				synctest.Wait()

				require.False(t, started)
				require.Contains(t, buffer.String(), "background work not started")
				require.Contains(t, buffer.String(), `"@level":"warn"`)
				require.NoError(t, group.Wait(ctx))
			})
		})
	}
}

// TestGoConcurrentWithWait runs Go and Wait at the same time: run with the race detector, it shows
// that no work is added to the group once Wait has begun, and that every started work is waited for.
func TestGoConcurrentWithWait(t *testing.T) {
	t.Parallel()

	const workers = 50

	var group Group
	var mu sync.Mutex
	running := 0

	var starters sync.WaitGroup
	for range workers {
		starters.Go(func() {
			group.Go(t.Context(), func(context.Context) {
				mu.Lock()
				running++
				mu.Unlock()
				time.Sleep(time.Millisecond)
				mu.Lock()
				running--
				mu.Unlock()
			})
		})
	}

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	require.NoError(t, group.Wait(ctx))

	mu.Lock()
	require.Zero(t, running, "Wait returned while work was running")
	mu.Unlock()
	starters.Wait()
}
