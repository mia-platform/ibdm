// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	loggerName = "ibdm:source:nexus"

	dockerImageType = "dockerimage"
)

var (
	// ErrNexusSource wraps errors emitted by the Nexus source implementation.
	ErrNexusSource = errors.New("nexus source")

	// timeSource is a replaceable function for obtaining the current time.
	// Tests override this to produce deterministic timestamps.
	timeSource = time.Now
)

var _ source.SyncableSource = &Source{}
var _ source.WebhookSource = &Source{}

// Source implements source.SyncableSource and source.WebhookSource for Nexus Repository Manager.
type Source struct {
	api     apiSettings
	webhook webhookSettings
	client  *client

	syncLock sync.Mutex
}

// NewSource constructs a [Source] from cfg, which it validates first (see [Config.Validate]).
// The secrets of cfg must be resolved. It returns [ErrNexusSource] if the configuration is
// invalid.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNexusSource, err)
	}
	src, err := newSource(cfg.resolve())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNexusSource, err)
	}
	return src, nil
}

// newSource constructs a Source from validated settings.
func newSource(cfg sourceSettings) (*Source, error) {
	c, err := newClient(cfg.API)
	if err != nil {
		return nil, err
	}

	return &Source{
		api:     cfg.API,
		webhook: cfg.Webhook,
		client:  c,
	}, nil
}
