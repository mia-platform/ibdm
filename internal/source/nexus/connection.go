// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// AuthMethodUserToken authenticates to the Nexus REST API with a user token, its name and
// passcode sent as basic authentication.
const AuthMethodUserToken = "user-token"

// Connection is where Nexus Repository Manager is and who ibdm reads it as, in the shape of a
// connection of a connection registry: its parameters and secrets use kebab-case names.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method; AuthMethodUserToken is the only one.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// URL is the root of the Nexus instance, such as https://nexus.example.com, with its context
	// path when Nexus is served under one, such as https://nexus.example.com/nexus. Requests go to
	// the service/rest path under it.
	URL string `json:"url,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// TokenName is the name code of the user token.
	TokenName secret.Ref `json:"token-name"`
	// TokenPasscode is the passcode of the user token.
	TokenPasscode secret.Ref `json:"token-passcode"`
}
