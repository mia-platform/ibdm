// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

var (
	// ErrBitbucketSource wraps all errors originating from the Bitbucket implementation.
	ErrBitbucketSource = errors.New("bitbucket source")
)

var _ source.SyncableSource = &Source{}
var _ source.WebhookSource = &Source{}

// Source implements source.SyncableSource and source.WebhookSource for Bitbucket.
type Source struct {
	workspace string
	webhook   webhookSettings
	client    *client

	syncLock sync.Mutex
}

// NewSource constructs a Source from cfg, which it validates first (see Config.Validate). The
// secrets of cfg must be resolved. It returns ErrBitbucketSource if the configuration is invalid.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBitbucketSource, err)
	}
	return newSource(cfg.resolve()), nil
}

// newSource constructs a Source from validated settings.
func newSource(cfg sourceSettings) *Source {
	return &Source{
		workspace: cfg.API.Workspace,
		webhook:   cfg.Webhook,
		client: &client{
			baseURL:     cfg.API.URL,
			accessToken: cfg.API.AccessToken,
			apiUsername: cfg.API.APIUsername,
			apiToken:    cfg.API.APIToken,
			httpClient: &http.Client{
				Timeout: cfg.API.HTTPTimeout,
			},
		},
	}
}
