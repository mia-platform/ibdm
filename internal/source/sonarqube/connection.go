// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sonarqube

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// AuthMethodToken authenticates to the SonarQube Web API with a token sent as a bearer token.
const AuthMethodToken = "token"

// Connection is where SonarQube is and who ibdm reads it as, in the shape of a connection of a
// connection registry: its parameters and secrets use kebab-case names.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method; AuthMethodToken is the only one.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// URL is the root of the SonarQube server every Web API request goes to, such as
	// https://sonarqube.example.com, with its context path if any.
	URL string `json:"url,omitempty"`
	// PublicURL is the address a person opens SonarQube at, used for the links on the items. When
	// empty, the links use the server URL a webhook delivery carries, and URL in a sync.
	PublicURL string `json:"public-url,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// Token is a global analysis token, or a user token allowed to browse the analysed projects.
	Token secret.Ref `json:"token"`
}
