// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"github.com/mia-platform/ibdm/internal/settings"
)

// NewSource returns a ready-to-use Source from cfg, which it validates first (see
// Config.Validate). The secrets of cfg must be resolved. The credential of the credentials
// connection is created here; the clients are created when a sync or the event stream starts. It
// returns ErrAzureSource if the configuration is invalid or the credential cannot be created.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, handleError(err)
	}
	return newSource(cfg.resolve(), sdkCredentialConstructors(), sdkClientConstructors())
}

// newSource returns a Source from settings, with its credential created by credentialsWith and
// its Event Hub and Blob Storage clients created by clients.
func newSource(settings sourceSettings, credentialsWith credentialConstructors, clients clientConstructors) (*Source, error) {
	azureCredentials, err := settings.credentials.newTokenCredential(credentialsWith)
	if err != nil {
		return nil, handleError(err)
	}
	settings.azureCredentials = azureCredentials
	settings.clients = clients

	return &Source{
		sourceSettings: settings,
	}, nil
}
