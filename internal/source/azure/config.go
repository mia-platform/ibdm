// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Azure integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

// DefaultConsumerGroup is the consumer group the event stream reads the Event Hub as by default.
const DefaultConsumerGroup = "$Default"

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionsPath = "/source/connections"

	credentialsPath            = connectionsPath + "/credentials"
	credentialsMethodPath      = credentialsPath + "/authMethod"
	tenantIDPath               = credentialsPath + "/parameters/tenant-id"
	clientIDPath               = credentialsPath + "/parameters/client-id"
	tokenFilePath              = credentialsPath + "/parameters/token-file"
	resourceIDPath             = credentialsPath + "/parameters/resource-id"
	credentialsClientKeyPath   = credentialsPath + "/secrets/client-secret"
	credentialsCertificatePath = credentialsPath + "/secrets/certificate"

	eventHubPath                 = connectionsPath + "/eventHub"
	eventHubMethodPath           = eventHubPath + "/authMethod"
	eventHubNamePath             = eventHubPath + "/parameters/name"
	eventHubNamespacePath        = eventHubPath + "/parameters/namespace"
	eventHubConnectionStringPath = eventHubPath + "/secrets/connection-string"

	checkpointStorePath                 = connectionsPath + "/checkpointStore"
	checkpointStoreMethodPath           = checkpointStorePath + "/authMethod"
	checkpointContainerPath             = checkpointStorePath + "/parameters/container"
	checkpointAccountNamePath           = checkpointStorePath + "/parameters/account-name"
	checkpointStoreConnectionStringPath = checkpointStorePath + "/secrets/connection-string"

	subscriptionIDPath = "/source/subscriptionId"
	consumerGroupPath  = "/source/eventHub/consumerGroup"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration, nor
// a part of a secret, a connection string or a certificate.
const (
	msgRequired                 = "required"
	msgRequiredInRun            = "required in run mode"
	msgNotAllowed               = "not allowed"
	msgUnknownCredentialsMethod = "must be one of " + AuthMethodDefault + ", " + AuthMethodClientSecret + ", " + AuthMethodClientCertificate + ", " + AuthMethodWorkloadIdentity + " or " + AuthMethodManagedIdentity
	msgUnknownConnectionMethod  = "must be one of " + AuthMethodConnectionString + " or " + AuthMethodAzureIdentity
	msgAbsolutePath             = "must be an absolute path"
	msgTenantID                 = "not a valid tenant ID"
	msgNotAllowedWithClientID   = "not allowed with client-id"
	msgCertificate              = "must hold a PEM certificate"
	msgPrivateKey               = "must hold one unencrypted private key"
	msgCertificateKey           = "must hold the RSA private key of the certificate"
	msgConnectionString         = "not a valid connection string"
	msgNameWithoutEntityPath    = "required when the connection string has no EntityPath"
	msgNameWithEntityPath       = "not allowed when the connection string has an EntityPath"
)

// Config is the configuration of the Azure source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connections are where and who ibdm reads Azure as: the credentials, and the Event Hub and
	// checkpoint store of run mode.
	Connections Connections `json:"connections"`
	// SubscriptionID is the subscription whose resources a sync lists and whose resources the
	// event stream reads. Required.
	SubscriptionID string `json:"subscriptionId,omitempty"`
	// EventHub holds how run mode reads the Event Hub of Connections.EventHub.
	EventHub EventHubSettings `json:"eventHub"`
}

// EventHubSettings hold how run mode reads the Event Hub; where the Event Hub is, and how to
// connect to it, is the Event Hub connection.
type EventHubSettings struct {
	// ConsumerGroup is the consumer group the event stream reads the Event Hub as.
	ConsumerGroup string `json:"consumerGroup"`
}

// DefaultConfig returns the defaults of Config: authentication with the default credential chain
// of the Azure SDK, and the default consumer group.
func DefaultConfig() Config {
	return Config{
		Connections: Connections{
			Credentials: CredentialsConnection{AuthMethod: AuthMethodDefault},
		},
		EventHub: EventHubSettings{ConsumerGroup: DefaultConsumerGroup},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// credentials and connection strings are usable. The parameters and secrets of each connection
// are checked for its authentication method only, and those of the other methods are rejected; a
// certificate and the connection strings are read and checked before the Azure SDK uses them. The
// Event Hub and checkpoint store connections are required in run mode only, and checked in every
// mode when present; the other rules apply in every mode. It reads the secrets, so they must be
// resolved first. Every error matches settings.ErrMissingSetting or settings.ErrInvalidSetting
// and carries a settings.FieldError naming the field.
func (c Config) Validate(mode settings.Mode) error {
	errs := c.Connections.Credentials.validate()
	errs = append(errs, c.Connections.EventHub.validate()...)
	errs = append(errs, c.Connections.CheckpointStore.validate()...)

	if c.SubscriptionID == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, subscriptionIDPath, msgRequired))
	}
	if c.EventHub.ConsumerGroup == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, consumerGroupPath, msgRequired))
	}

	if mode == settings.ModeRun {
		errs = append(errs, c.Connections.missingInRun()...)
	}
	return errors.Join(errs...)
}

// missingInRun returns an error for each connection that run mode needs and that is missing.
func (c Connections) missingInRun() []error {
	var errs []error
	if c.EventHub.isZero() {
		errs = append(errs, fieldError(settings.ErrMissingSetting, eventHubPath, msgRequiredInRun))
	}
	if c.CheckpointStore.isZero() {
		errs = append(errs, fieldError(settings.ErrMissingSetting, checkpointStorePath, msgRequiredInRun))
	}
	return errs
}

// resolve returns the settings the source works with. The configuration must be valid and its
// secrets resolved.
func (c Config) resolve() sourceSettings {
	eventHub := c.Connections.EventHub
	checkpointStore := c.Connections.CheckpointStore
	resolved := sourceSettings{
		SubscriptionID:          c.SubscriptionID,
		EventHubName:            eventHub.Parameters.Name,
		EventHubConsumerGroup:   c.EventHub.ConsumerGroup,
		CheckpointContainerName: checkpointStore.Parameters.Container,
		credentials:             c.Connections.Credentials.resolve(),
		streamError:             errors.Join(c.Connections.missingInRun()...),
	}

	switch eventHub.AuthMethod {
	case AuthMethodConnectionString:
		resolved.EventHubConnectionString = eventHub.Secrets.ConnectionString.Read()
	case AuthMethodAzureIdentity:
		resolved.EventHubNamespace = eventHub.Parameters.Namespace
	}

	switch checkpointStore.AuthMethod {
	case AuthMethodConnectionString:
		resolved.CheckpointConnectionString = checkpointStore.Secrets.ConnectionString.Read()
	case AuthMethodAzureIdentity:
		resolved.CheckpointStorageAccount = checkpointStore.Parameters.AccountName
	}
	return resolved
}

// resolve returns how the credential of the connection is created.
func (c CredentialsConnection) resolve() credentials {
	parameters := c.Parameters
	resolved := credentials{method: c.AuthMethod}
	switch c.AuthMethod {
	case AuthMethodClientSecret:
		resolved.tenantID = parameters.TenantID
		resolved.clientID = parameters.ClientID
		resolved.clientSecret = c.Secrets.ClientSecret.Read()
	case AuthMethodClientCertificate:
		resolved.tenantID = parameters.TenantID
		resolved.clientID = parameters.ClientID
		resolved.certificate = []byte(c.Secrets.Certificate.Read())
	case AuthMethodWorkloadIdentity:
		resolved.tenantID = parameters.TenantID
		resolved.clientID = parameters.ClientID
		resolved.tokenFile = parameters.TokenFile
	case AuthMethodManagedIdentity:
		resolved.clientID = parameters.ClientID
		resolved.resourceID = parameters.ResourceID
	}
	return resolved
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}

// validate checks the parameters and secrets of the authentication method of the credentials
// connection, and rejects those of the other methods.
func (c CredentialsConnection) validate() []error {
	var errs []error
	switch c.AuthMethod {
	case AuthMethodDefault:
		errs = c.reject(tenantIDPath, clientIDPath, tokenFilePath, resourceIDPath, credentialsClientKeyPath, credentialsCertificatePath)
	case AuthMethodClientSecret:
		errs = c.reject(tokenFilePath, resourceIDPath, credentialsCertificatePath)
		errs = append(errs, c.validateServicePrincipal()...)
		if c.Secrets.ClientSecret.Read() == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, credentialsClientKeyPath, msgRequired))
		}
	case AuthMethodClientCertificate:
		errs = c.reject(tokenFilePath, resourceIDPath, credentialsClientKeyPath)
		errs = append(errs, c.validateServicePrincipal()...)
		errs = append(errs, c.validateCertificate()...)
	case AuthMethodWorkloadIdentity:
		errs = c.reject(resourceIDPath, credentialsClientKeyPath, credentialsCertificatePath)
		errs = append(errs, c.validateServicePrincipal()...)
		switch {
		case c.Parameters.TokenFile == "":
			errs = append(errs, fieldError(settings.ErrMissingSetting, tokenFilePath, msgRequired))
		case !filepath.IsAbs(c.Parameters.TokenFile):
			errs = append(errs, fieldError(settings.ErrInvalidSetting, tokenFilePath, msgAbsolutePath))
		}
	case AuthMethodManagedIdentity:
		errs = c.reject(tenantIDPath, tokenFilePath, credentialsClientKeyPath, credentialsCertificatePath)
		if c.Parameters.ClientID != "" && c.Parameters.ResourceID != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, resourceIDPath, msgNotAllowedWithClientID))
		}
	default:
		errs = append(errs, fieldError(settings.ErrInvalidSetting, credentialsMethodPath, msgUnknownCredentialsMethod))
	}
	return errs
}

// validateServicePrincipal checks the tenant and client of a service principal or of a workload
// identity.
func (c CredentialsConnection) validateServicePrincipal() []error {
	var errs []error
	switch {
	case c.Parameters.TenantID == "":
		errs = append(errs, fieldError(settings.ErrMissingSetting, tenantIDPath, msgRequired))
	case !validTenantID(c.Parameters.TenantID):
		errs = append(errs, fieldError(settings.ErrInvalidSetting, tenantIDPath, msgTenantID))
	}
	if c.Parameters.ClientID == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, clientIDPath, msgRequired))
	}
	return errs
}

// validateCertificate checks the certificate and private key of AuthMethodClientCertificate.
func (c CredentialsConnection) validateCertificate() []error {
	certificate := c.Secrets.Certificate.Read()
	if certificate == "" {
		return []error{fieldError(settings.ErrMissingSetting, credentialsCertificatePath, msgRequired)}
	}
	if message := certificateProblem([]byte(certificate)); message != "" {
		return []error{fieldError(settings.ErrInvalidSetting, credentialsCertificatePath, message)}
	}
	return nil
}

// reject returns an error for each field at paths that is set.
func (c CredentialsConnection) reject(paths ...string) []error {
	set := map[string]bool{
		tenantIDPath:               c.Parameters.TenantID != "",
		clientIDPath:               c.Parameters.ClientID != "",
		tokenFilePath:              c.Parameters.TokenFile != "",
		resourceIDPath:             c.Parameters.ResourceID != "",
		credentialsClientKeyPath:   !c.Secrets.ClientSecret.IsZero(),
		credentialsCertificatePath: !c.Secrets.Certificate.IsZero(),
	}
	return rejectSet(set, paths)
}

// rejectSet returns an error for each of paths that set marks as set, in the order of paths.
func rejectSet(set map[string]bool, paths []string) []error {
	var errs []error
	for _, path := range paths {
		if set[path] {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, path, msgNotAllowed))
		}
	}
	return errs
}

// isZero reports whether the connection is absent from the configuration.
func (c EventHubConnection) isZero() bool {
	return c.AuthMethod == "" && c.Parameters == (EventHubParameters{}) && c.Secrets.ConnectionString.IsZero()
}

// validate checks the Event Hub connection when it is present: the parameters and secrets of its
// authentication method, and the absence of those of the other method.
func (c EventHubConnection) validate() []error {
	var errs []error
	switch c.AuthMethod {
	case "":
		if !c.isZero() {
			errs = append(errs, fieldError(settings.ErrMissingSetting, eventHubMethodPath, msgRequired))
		}
	case AuthMethodConnectionString:
		if c.Parameters.Namespace != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, eventHubNamespacePath, msgNotAllowed))
		}
		errs = append(errs, c.validateConnectionString()...)
	case AuthMethodAzureIdentity:
		if !c.Secrets.ConnectionString.IsZero() {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, eventHubConnectionStringPath, msgNotAllowed))
		}
		if c.Parameters.Name == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, eventHubNamePath, msgRequired))
		}
		if c.Parameters.Namespace == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, eventHubNamespacePath, msgRequired))
		}
	default:
		errs = append(errs, fieldError(settings.ErrInvalidSetting, eventHubMethodPath, msgUnknownConnectionMethod))
	}
	return errs
}

// validateConnectionString checks the connection string of AuthMethodConnectionString as the
// Event Hubs client reads it, and the name of the Event Hub against its EntityPath: the client
// takes the Event Hub from one of the two, never from both.
func (c EventHubConnection) validateConnectionString() []error {
	value := c.Secrets.ConnectionString.Read()
	if value == "" {
		return []error{fieldError(settings.ErrMissingSetting, eventHubConnectionStringPath, msgRequired)}
	}
	properties, err := azeventhubs.ParseConnectionString(value)
	if err != nil || (properties.EntityPath != nil && *properties.EntityPath == "") {
		return []error{fieldError(settings.ErrInvalidSetting, eventHubConnectionStringPath, msgConnectionString)}
	}

	switch {
	case properties.EntityPath == nil && c.Parameters.Name == "":
		return []error{fieldError(settings.ErrMissingSetting, eventHubNamePath, msgNameWithoutEntityPath)}
	case properties.EntityPath != nil && c.Parameters.Name != "":
		return []error{fieldError(settings.ErrInvalidSetting, eventHubNamePath, msgNameWithEntityPath)}
	}
	return nil
}

// isZero reports whether the connection is absent from the configuration.
func (c CheckpointStoreConnection) isZero() bool {
	return c.AuthMethod == "" && c.Parameters == (CheckpointStoreParameters{}) && c.Secrets.ConnectionString.IsZero()
}

// validate checks the checkpoint store connection when it is present: the parameters and secrets
// of its authentication method, and the absence of those of the other method.
func (c CheckpointStoreConnection) validate() []error {
	var errs []error
	switch c.AuthMethod {
	case "":
		if !c.isZero() {
			errs = append(errs, fieldError(settings.ErrMissingSetting, checkpointStoreMethodPath, msgRequired))
		}
		return errs
	case AuthMethodConnectionString:
		if c.Parameters.AccountName != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, checkpointAccountNamePath, msgNotAllowed))
		}
		errs = append(errs, c.validateConnectionString()...)
	case AuthMethodAzureIdentity:
		if !c.Secrets.ConnectionString.IsZero() {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, checkpointStoreConnectionStringPath, msgNotAllowed))
		}
		if c.Parameters.AccountName == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, checkpointAccountNamePath, msgRequired))
		}
	default:
		return append(errs, fieldError(settings.ErrInvalidSetting, checkpointStoreMethodPath, msgUnknownConnectionMethod))
	}

	if c.Parameters.Container == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, checkpointContainerPath, msgRequired))
	}
	return errs
}

// validateConnectionString checks the connection string of AuthMethodConnectionString by creating
// a Blob Storage client with it, which reads it and sends no request.
func (c CheckpointStoreConnection) validateConnectionString() []error {
	value := c.Secrets.ConnectionString.Read()
	if value == "" {
		return []error{fieldError(settings.ErrMissingSetting, checkpointStoreConnectionStringPath, msgRequired)}
	}
	if _, err := azblob.NewClientFromConnectionString(value, nil); err != nil {
		return []error{fieldError(settings.ErrInvalidSetting, checkpointStoreConnectionStringPath, msgConnectionString)}
	}
	return nil
}
