// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// Authentication methods of the credentials connection.
const (
	// AuthMethodDefault authenticates with the default credential chain of the Azure SDK, which
	// looks for credentials in the AZURE_* environment variables, a workload identity, a managed
	// identity and the developer tools. It is the method of a configuration without a credentials
	// connection.
	AuthMethodDefault = "default"
	// AuthMethodClientSecret authenticates as a service principal with a client secret.
	AuthMethodClientSecret = "client-secret"
	// AuthMethodClientCertificate authenticates as a service principal with a certificate.
	AuthMethodClientCertificate = "client-certificate"
	// AuthMethodWorkloadIdentity authenticates with a Microsoft Entra Workload ID federated token,
	// read from the file at the token-file parameter.
	AuthMethodWorkloadIdentity = "workload-identity"
	// AuthMethodManagedIdentity authenticates with the managed identity of the host: the
	// system-assigned identity, or the user-assigned identity at the client-id or resource-id
	// parameter.
	AuthMethodManagedIdentity = "managed-identity"
)

// Authentication methods of the Event Hub and checkpoint store connections.
const (
	// AuthMethodConnectionString connects with the connection-string secret.
	AuthMethodConnectionString = "connection-string"
	// AuthMethodAzureIdentity connects with the identity of the credentials connection.
	AuthMethodAzureIdentity = "azure-identity"
)

// Connections are the connections the Azure source uses, in the shape of the connections of a
// connection registry: their parameters and secrets use kebab-case names.
type Connections struct {
	// Credentials is the identity ibdm reads Azure as, for the Resource Graph and Resources APIs,
	// and for the Event Hub and the checkpoint store of the azure-identity method. Without a
	// credentials connection in the document, the method is AuthMethodDefault.
	Credentials CredentialsConnection `json:"credentials"`
	// EventHub is the Event Hub run mode reads the resource changes from. Required in run mode.
	EventHub EventHubConnection `json:"eventHub"`
	// CheckpointStore is the Blob Storage container run mode keeps the Event Hub checkpoints in.
	// Required in run mode.
	CheckpointStore CheckpointStoreConnection `json:"checkpointStore"`
}

// CredentialsConnection is who ibdm reads Azure as. Each authentication method takes its own
// parameters and secrets.
type CredentialsConnection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodDefault, AuthMethodClientSecret,
	// AuthMethodClientCertificate, AuthMethodWorkloadIdentity or AuthMethodManagedIdentity.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters CredentialsParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets CredentialsSecrets `json:"secrets"`
}

// CredentialsParameters are the settings of the credentials connection that are not secret.
type CredentialsParameters struct {
	// TenantID is the Microsoft Entra tenant of the service principal or of the workload identity.
	// Required by AuthMethodClientSecret, AuthMethodClientCertificate and
	// AuthMethodWorkloadIdentity.
	TenantID string `json:"tenant-id,omitempty"`
	// ClientID is the client ID of the service principal or of the workload identity, required by
	// AuthMethodClientSecret, AuthMethodClientCertificate and AuthMethodWorkloadIdentity; with
	// AuthMethodManagedIdentity, the optional client ID of a user-assigned identity.
	ClientID string `json:"client-id,omitempty"`
	// TokenFile is the absolute path of the file holding the federated token. Only for
	// AuthMethodWorkloadIdentity, which requires it.
	TokenFile string `json:"token-file,omitempty"`
	// ResourceID is the resource ID of a user-assigned identity. Only for
	// AuthMethodManagedIdentity, and not together with ClientID.
	ResourceID string `json:"resource-id,omitempty"`
}

// CredentialsSecrets are the secrets of the credentials connection.
type CredentialsSecrets struct {
	// ClientSecret is the client secret of the service principal. Only for
	// AuthMethodClientSecret, which requires it.
	ClientSecret secret.Ref `json:"client-secret"`
	// Certificate is the PEM certificate of the service principal followed by its private key,
	// which must not be encrypted. Only for AuthMethodClientCertificate, which requires it.
	Certificate secret.Ref `json:"certificate"`
}

// EventHubConnection is the Event Hub run mode reads the resource changes from.
type EventHubConnection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodConnectionString or
	// AuthMethodAzureIdentity.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters EventHubParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets EventHubSecrets `json:"secrets"`
}

// EventHubParameters are the settings of the Event Hub connection that are not secret.
type EventHubParameters struct {
	// Name is the name of the Event Hub. Required by AuthMethodAzureIdentity; with
	// AuthMethodConnectionString, required when the connection string has no EntityPath and not
	// allowed when it has one.
	Name string `json:"name,omitempty"`
	// Namespace is the Event Hubs namespace, as its name or its fully qualified host name. Only
	// for AuthMethodAzureIdentity, which requires it.
	Namespace string `json:"namespace,omitempty"`
}

// EventHubSecrets are the secrets of the Event Hub connection.
type EventHubSecrets struct {
	// ConnectionString is the connection string of the Event Hubs namespace or of the Event Hub.
	// Only for AuthMethodConnectionString, which requires it.
	ConnectionString secret.Ref `json:"connection-string"`
}

// CheckpointStoreConnection is the Blob Storage container run mode keeps the Event Hub
// checkpoints in.
type CheckpointStoreConnection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodConnectionString or
	// AuthMethodAzureIdentity.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters CheckpointStoreParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets CheckpointStoreSecrets `json:"secrets"`
}

// CheckpointStoreParameters are the settings of the checkpoint store connection that are not
// secret.
type CheckpointStoreParameters struct {
	// Container is the name of the Blob Storage container. Required by both methods.
	Container string `json:"container,omitempty"`
	// AccountName is the storage account, as its name or its blob service URL. Only for
	// AuthMethodAzureIdentity, which requires it.
	AccountName string `json:"account-name,omitempty"`
}

// CheckpointStoreSecrets are the secrets of the checkpoint store connection.
type CheckpointStoreSecrets struct {
	// ConnectionString is the connection string of the storage account. Only for
	// AuthMethodConnectionString, which requires it.
	ConnectionString secret.Ref `json:"connection-string"`
}
