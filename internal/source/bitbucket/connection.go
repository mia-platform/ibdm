// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	// AuthMethodAccessToken authenticates to the Bitbucket Cloud REST API with a repository,
	// project or workspace access token, sent as a bearer token.
	AuthMethodAccessToken = "access-token"
	// AuthMethodAPIToken authenticates to the Bitbucket Cloud REST API with a username and a token,
	// such as an API token or an app password, sent with HTTP basic authentication.
	AuthMethodAPIToken = "api-token"
)

// Connection is where Bitbucket is and who ibdm reads it as, in the shape of a connection of a
// connection registry: its parameters and secrets use kebab-case names. Each authentication method
// takes its own parameters and secrets.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodAccessToken or AuthMethodAPIToken.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// APIURL is the root of the REST API every request path, such as /2.0/repositories, is
	// appended to. It applies to every authentication method.
	APIURL string `json:"api-url,omitempty"`
	// Username is the username sent with the API token. Only for AuthMethodAPIToken, which
	// requires it.
	Username string `json:"username,omitempty"`
}

// ConnectionSecrets are the credentials of the connection. Each authentication method takes
// exactly one of them.
type ConnectionSecrets struct {
	// AccessToken is the access token. Only for AuthMethodAccessToken, which requires it.
	AccessToken secret.Ref `json:"access-token"`
	// APIToken is the token sent with the username, such as an API token or an app password. Only
	// for AuthMethodAPIToken, which requires it.
	APIToken secret.Ref `json:"api-token"`
}
