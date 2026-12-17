// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jenkins

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// AuthMethodAPIToken authenticates to the controller with a username and one of its API tokens,
// sent with HTTP basic authentication.
const AuthMethodAPIToken = "api-token"

// Connection is where the controller is and who ibdm reads it as, in the shape of a connection
// of a connection registry: its parameters and secrets use kebab-case names.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method; AuthMethodAPIToken is the only one.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// URL is the root URL of the controller, the prefix of every API request.
	URL string `json:"url,omitempty"`
	// Username is the user that owns the API token.
	Username string `json:"username,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// APIToken is an API token of the user.
	APIToken secret.Ref `json:"api-token"`
}
