// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// AuthMethodAPIToken authenticates to Sysdig Secure with an API token, sent as a bearer token.
const AuthMethodAPIToken = "api-token"

// Connection is where Sysdig Secure is and who ibdm reads it as, in the shape of a connection of
// a connection registry: its parameters and secrets use kebab-case names.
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
	// URL is the URL of the Sysdig Secure instance, the prefix of the SysQL API path.
	URL string `json:"url,omitempty"`
	// VulnerabilityURL is the URL the Vulnerability API is called on in run mode, the prefix of
	// its path. When empty, URL is used.
	VulnerabilityURL string `json:"vulnerability-url,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// APIToken is the API token sent to the SysQL API.
	APIToken secret.Ref `json:"api-token"`
	// VulnerabilityToken is the token sent to the Vulnerability API in run mode. When empty,
	// APIToken is used.
	VulnerabilityToken secret.Ref `json:"vulnerability-token"`
}
