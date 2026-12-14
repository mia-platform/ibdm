// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build unix

package main

import (
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
)

// TestNotifyShutdown sends one SIGTERM to the test process: notifyShutdown catches it. The test is
// not parallel, and sends a single signal, because after it the default action is restored.
func TestNotifyShutdown(t *testing.T) { //nolint:paralleltest // signals are process wide
	ctx, received := notifyShutdown(logger.WithContext(t.Context(), logger.NewLogger(io.Discard)))

	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))
	select {
	case <-ctx.Done():
	case <-time.After(testTimeout):
		require.FailNow(t, "the context was not cancelled by SIGTERM")
	}
	assert.Equal(t, syscall.SIGTERM, received())
}
