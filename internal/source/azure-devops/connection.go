// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// AuthMethodPAT authenticates to the Azure DevOps REST API with a personal access token, sent with
// HTTP basic authentication and an empty user name.
const AuthMethodPAT = "pat"

// Connection is where Azure DevOps is and who ibdm reads it as, in the shape of a connection of a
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
	// OrganizationURL is the URL of the organization, such as https://dev.azure.com/my-org, or of
	// the collection of an Azure DevOps Server. Request paths, such as /_apis/teams, are appended
	// to it. Required to sync.
	OrganizationURL string `json:"organization-url,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// PersonalToken is the personal access token. Required to sync.
	PersonalToken secret.Ref `json:"personal-token"`
}
