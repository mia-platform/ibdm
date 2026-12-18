// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// AuthMethodPAT authenticates to the GitLab REST API with a personal, project or group access
// token, sent in the PRIVATE-TOKEN header.
const AuthMethodPAT = "pat"

// Connection is where GitLab is and who ibdm reads it as, in the shape of a connection of a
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
	// BaseURL is the URL of the GitLab instance, such as https://gitlab.com. Requests go to the
	// /api/v4 path on its scheme and host.
	BaseURL string `json:"base-url,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// Token is the access token.
	Token secret.Ref `json:"token"`
}
