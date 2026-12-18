// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	// AuthMethodDefault authenticates with Application Default Credentials, found by the Google
	// Cloud client libraries in the environment, the gcloud configuration or the metadata server.
	// It is the method of a configuration without a connection.
	AuthMethodDefault = "default"
	// AuthMethodServiceAccountKey authenticates with the JSON key of a service account, given as
	// content.
	AuthMethodServiceAccountKey = "service-account-key"
	// AuthMethodExternalAccount authenticates with workload identity federation, through the
	// external account configuration file at the config-file parameter.
	AuthMethodExternalAccount = "external-account"
	// AuthMethodImpersonation authenticates as the service account at the target-service-account
	// parameter, impersonated with the JSON key of a service account when given, or else with
	// Application Default Credentials.
	AuthMethodImpersonation = "impersonation"
)

// CloudPlatformScope is the OAuth 2.0 scope of the impersonated credentials when the scopes
// parameter is empty.
const CloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

// Connection is who ibdm reads Google Cloud as, in the shape of a connection of a connection
// registry: its parameters and secrets use kebab-case names. Each authentication method takes its
// own parameters and secrets.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodDefault, AuthMethodServiceAccountKey,
	// AuthMethodExternalAccount or AuthMethodImpersonation.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// ConfigFile is the absolute path of the external account configuration file, which tells
	// where the token to exchange comes from. Only for AuthMethodExternalAccount, which requires
	// it.
	ConfigFile string `json:"config-file,omitempty"`
	// TargetServiceAccount is the email address of the service account to impersonate. Only for
	// AuthMethodImpersonation, which requires it.
	TargetServiceAccount string `json:"target-service-account,omitempty"`
	// Delegates are the email addresses of the service accounts of the delegation chain, from the
	// base identity to the target service account. Only for AuthMethodImpersonation.
	Delegates []string `json:"delegates,omitempty"`
	// Scopes are the OAuth 2.0 scopes of the impersonated credentials. When empty,
	// CloudPlatformScope is used. Only for AuthMethodImpersonation.
	Scopes []string `json:"scopes,omitempty"`
}

// ConnectionSecrets are the credentials of the connection.
type ConnectionSecrets struct {
	// ServiceAccountKey is the content of the JSON key of a service account, not its path. Required
	// by AuthMethodServiceAccountKey; with AuthMethodImpersonation, it is the optional base
	// identity.
	ServiceAccountKey secret.Ref `json:"service-account-key"`
}
