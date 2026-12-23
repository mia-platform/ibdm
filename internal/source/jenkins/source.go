// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jenkins

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

const loggerName = "ibdm:source:jenkins"

var (
	// ErrJenkinsSource wraps all errors originating from the Jenkins source.
	ErrJenkinsSource = errors.New("jenkins source")

	// timeSource is a replaceable function for obtaining the current time.
	// Tests override this to produce deterministic timestamps.
	timeSource = time.Now
)

var _ source.SyncableSource = &Source{}

// Source implements source.SyncableSource for a self-hosted Jenkins controller.
type Source struct {
	client *client
	// controller identifies the controller in the values of every emitted data type.
	controller controllerRef

	syncLock sync.Mutex
}

// NewSource constructs a Source from cfg, which it validates first (see Config.Validate). The
// secrets of cfg must be resolved. It returns ErrJenkinsSource if the configuration is invalid.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, handleErr(err)
	}

	src, err := newSource(cfg.resolve())
	if err != nil {
		return nil, handleErr(err)
	}
	return src, nil
}

// newSource constructs a Source from validated settings.
func newSource(cfg sourceSettings) (*Source, error) {
	controller, err := newControllerRef(cfg.URL)
	if err != nil {
		return nil, err
	}

	return &Source{
		controller: controller,
		client: &client{
			baseURL:  cfg.URL,
			username: cfg.Username,
			apiToken: cfg.APIToken,
			httpClient: &http.Client{
				Timeout: cfg.HTTPTimeout,
			},
		},
	}, nil
}

// handleErr wraps non-nil errors with ErrJenkinsSource. A context cancellation is a normal
// shutdown and returns nil. A deadline error is returned: the HTTP client reports its own timeout
// as one, and a slow controller is a failure. A joined error is returned when any of its members
// is a real failure, so a cancellation never masks the other failures.
func handleErr(err error) error {
	if err == nil || isCanceled(err) {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrJenkinsSource, err)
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
