// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	// AuthMethodAPIToken authenticates with the email of an account and one of its API tokens,
	// sent with HTTP basic authentication to the site URL.
	AuthMethodAPIToken = "api-token"
	// AuthMethodScopedToken authenticates with a scoped API token, typically of a service
	// account, sent as a bearer token to the Atlassian API gateway, which reaches the site by its
	// cloud id.
	AuthMethodScopedToken = "scoped-token"
)

// Connection is the Jira Cloud site and the credentials ibdm reads it with, in the shape of a
// connection of a connection registry: its parameters and secrets use kebab-case names.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodAPIToken or AuthMethodScopedToken.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// BaseURL is the site URL, such as https://my-site.atlassian.net, with every method. It
	// identifies the site, builds the links shown to people, and is the API root of
	// AuthMethodAPIToken.
	BaseURL string `json:"base-url,omitempty"`
	// CloudID is the cloud id of the site, a UUID. Required by AuthMethodScopedToken, not allowed
	// by AuthMethodAPIToken.
	CloudID string `json:"cloud-id,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// Email is the email of the account the API token belongs to. Required by
	// AuthMethodAPIToken, not allowed by AuthMethodScopedToken. It is personal data, so it is
	// held as a secret and never printed.
	Email secret.Ref `json:"email"`
	// Token is the API token, or the scoped API token.
	Token secret.Ref `json:"token"`
}
