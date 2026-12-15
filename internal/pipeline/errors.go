// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package pipeline

import (
	"context"
	"errors"
)

var (
	// ErrInterrupted reports a sync whose walk of the source was cut short because its context was
	// cancelled, for example by a termination signal. The data read before the cancellation is still
	// sent to the destination.
	ErrInterrupted = errors.New("interrupted")
	// ErrShutdownDeadline reports a pipeline that stopped at the end of its grace period, before the
	// data already read, or the work already started, reached the destination.
	ErrShutdownDeadline = errors.New("shutdown deadline reached")
)

// unsupportedSourceError signals that the configured source does not implement the required capability.
type unsupportedSourceError struct {
	Message string
}

func (e *unsupportedSourceError) Error() string {
	return e.Message
}

func (e *unsupportedSourceError) Unwrap() error {
	return errors.ErrUnsupported
}

// isCanceled reports whether err is a context cancellation and nothing else: an error wrapping
// several errors is a cancellation only when every wrapped error is one.
func isCanceled(err error) bool {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		members := joined.Unwrap()
		for _, member := range members {
			if !isCanceled(member) {
				return false
			}
		}
		return len(members) > 0
	}

	return errors.Is(err, context.Canceled)
}
