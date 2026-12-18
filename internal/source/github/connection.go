// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// AuthMethodPAT authenticates to the GitHub REST API with a personal access token, sent as a
// bearer token.
const AuthMethodPAT = "pat"

// Connection is where GitHub is and who ibdm reads it as, in the shape of a connection of a
// connection registry: its parameters and secrets use kebab-case names.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method; AuthMethodPAT is the only one.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// BaseURL is the web root of GitHub, such as https://github.com or the root URL of a GitHub
	// Enterprise Server. The API root is derived from it unless APIURL is set.
	BaseURL string `json:"base-url,omitempty"`
	// APIURL is the root of the REST API. When set, it is used as it is instead of the API root
	// derived from BaseURL.
	APIURL string `json:"api-url,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// Token is the personal access token.
	Token secret.Ref `json:"token"`
}
