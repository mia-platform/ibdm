// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	// AuthMethodClientCredentials authenticates to the Console API with the access tokens of the
	// OAuth 2.0 client credentials flow, requested from the token endpoint with a client id and a
	// client secret.
	AuthMethodClientCredentials = "client-credentials"
	// AuthMethodNone sends the requests to the Console API without authentication.
	AuthMethodNone = "none"
)

// Connection is where the Console is and who ibdm reads it as, in the shape of a connection of a
// connection registry: its parameters and secrets use kebab-case names. Each authentication method
// takes its own parameters and secrets.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodClientCredentials or AuthMethodNone.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// Endpoint is the URL of the Console API, including its /api path, such as
	// https://console.example.com/api. Request paths, such as /backend/projects/, are appended to
	// it. Required.
	Endpoint string `json:"endpoint,omitempty"`
	// AuthEndpoint is the token endpoint of the client credentials flow. When empty, it is the
	// /m2m/oauth/token path below Endpoint.
	AuthEndpoint string `json:"auth-endpoint,omitempty"`
	// ClientID is the client id. Only for AuthMethodClientCredentials, which requires it.
	ClientID string `json:"client-id,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// ClientSecret is the client secret. Only for AuthMethodClientCredentials, which requires it.
	ClientSecret secret.Ref `json:"client-secret"`
}
