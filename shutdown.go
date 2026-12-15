// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/pipeline"
)

// shutdownSignals are the signals that stop ibdm gracefully: SIGTERM is what an orchestrator such
// as Kubernetes sends, os.Interrupt is Ctrl-C in a terminal.
var shutdownSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// signalExitBase is added to the number of the signal that interrupted a sync to build its exit
// status, following the convention of the shells.
const signalExitBase = 128

// notifyShutdown returns a copy of ctx that is cancelled by the first shutdown signal, and a
// function returning that signal, or nil before it arrives. After the first signal the default
// behaviour of the shutdown signals is restored, so a second one ends the process at once.
func notifyShutdown(ctx context.Context) (context.Context, func() os.Signal) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, shutdownSignals...)
	return watchShutdown(ctx, signals, func() { signal.Reset(shutdownSignals...) })
}

// watchShutdown cancels the returned context on the first signal read from signals, after
// storing it and calling reset.
func watchShutdown(ctx context.Context, signals <-chan os.Signal, reset func()) (context.Context, func() os.Signal) {
	ctx, cancel := context.WithCancel(ctx)

	var received atomic.Pointer[os.Signal]
	go func() {
		defer cancel()

		select {
		case sig := <-signals:
			received.Store(&sig)
			reset()
			logger.FromContext(ctx).Info("signal received", "signal", sig.String())
		case <-ctx.Done():
		}
	}()

	return ctx, func() os.Signal {
		if sig := received.Load(); sig != nil {
			return *sig
		}
		return nil
	}
}

// exitCode returns the exit status of ibdm for the error of the command and the shutdown signal
// received, if any: 0 on success, 128 plus the signal number for a sync interrupted by a signal,
// and 1 for every other failure.
func exitCode(err error, sig os.Signal) int {
	if err == nil {
		return 0
	}

	if number, ok := sig.(syscall.Signal); ok && errors.Is(err, pipeline.ErrInterrupted) {
		return signalExitBase + int(number)
	}
	return 1
}
