// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Google Cloud integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

// syncParentRegex matches the resource the assets of a sync are listed under: an organization, a
// folder or a project.
var syncParentRegex = regexp.MustCompile(`^(projects|organizations|folders)\/.*`)

// Values of the type field of the credential files of Google Cloud.
const (
	serviceAccountKeyType    = "service_account"
	externalAccountFileType  = "external_account"
	credentialsFileTypeField = "type"
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath           = "/source/connection"
	authMethodPath           = connectionPath + "/authMethod"
	configFilePath           = connectionPath + "/parameters/config-file"
	targetServiceAccountPath = connectionPath + "/parameters/target-service-account"
	delegatesPath            = connectionPath + "/parameters/delegates"
	scopesPath               = connectionPath + "/parameters/scopes"
	serviceAccountKeyPath    = connectionPath + "/secrets/service-account-key"
	syncParentPath           = "/source/syncParent"
	pubSubProjectPath        = "/source/pubsub/project"
	pubSubSubscriptionPath   = "/source/pubsub/subscription"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration, nor
// a part of a key or of a credential file.
const (
	msgRequired           = "required"
	msgRequiredInSync     = "required in sync mode"
	msgRequiredInRun      = "required in run mode"
	msgNotAllowed         = "not allowed"
	msgUnknownMethod      = "must be one of " + AuthMethodDefault + ", " + AuthMethodServiceAccountKey + ", " + AuthMethodExternalAccount + " or " + AuthMethodImpersonation
	msgSyncParent         = "must start with organizations/, projects/ or folders/"
	msgAbsolutePath       = "must be an absolute path"
	msgUnreadableFile     = "cannot be read"
	msgInvalidJSON        = "not valid JSON"
	msgNotServiceAccount  = "must be a service account key"
	msgNotExternalAccount = "must be an external account configuration"
)

// Config is the configuration of the Google Cloud source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the identity ibdm reads Google Cloud as, for the Cloud Asset API of a sync and
	// the Pub/Sub subscription of run mode. Without a connection in the document, the method is
	// AuthMethodDefault.
	Connection Connection `json:"connection"`
	// SyncParent is the organization, folder or project whose assets a sync lists:
	// organizations/{number}, folders/{number}, projects/{id} or projects/{number}. Required in
	// sync mode.
	SyncParent string `json:"syncParent,omitempty"`
	// Pubsub is the subscription run mode reads the asset changes from.
	Pubsub PubSubConfig `json:"pubsub"`
}

// PubSubConfig is the Pub/Sub subscription run mode reads the asset changes from, fed by a Cloud
// Asset feed.
type PubSubConfig struct {
	// Project is the identifier of the project of the subscription. Required in run mode.
	Project string `json:"project,omitempty"`
	// Subscription is the identifier of the subscription, without its project. Required in run
	// mode.
	Subscription string `json:"subscription,omitempty"`
}

// DefaultConfig returns the defaults of Config: authentication with Application Default
// Credentials.
func DefaultConfig() Config {
	return Config{
		Connection: Connection{AuthMethod: AuthMethodDefault},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// credentials and sync parent are usable. The parameters and secrets of the connection are checked
// for its authentication method only, and those of the other methods are rejected; a service
// account key and an external account configuration file are read and checked for their type. The
// sync parent is required in sync mode only, and the Pub/Sub project and subscription in run mode
// only; the other rules apply in every mode. It reads the secrets, so they must be resolved first.
// Every error matches settings.ErrMissingSetting or settings.ErrInvalidSetting and carries a
// settings.FieldError naming the field.
func (c Config) Validate(mode settings.Mode) error {
	var errs []error
	switch c.Connection.AuthMethod {
	case AuthMethodDefault:
		errs = c.validateDefault()
	case AuthMethodServiceAccountKey:
		errs = c.validateServiceAccountKey()
	case AuthMethodExternalAccount:
		errs = c.validateExternalAccount()
	case AuthMethodImpersonation:
		errs = c.validateImpersonation()
	default:
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}

	if c.SyncParent != "" && !syncParentRegex.MatchString(c.SyncParent) {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, syncParentPath, msgSyncParent))
	}

	switch mode {
	case settings.ModeSync:
		if c.SyncParent == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, syncParentPath, msgRequiredInSync))
		}
	case settings.ModeRun:
		errs = append(errs, c.Pubsub.missingInRun()...)
	}
	return errors.Join(errs...)
}

// missingInRun returns an error for each setting of the subscription that run mode needs and that
// is empty.
func (p PubSubConfig) missingInRun() []error {
	var errs []error
	if p.Project == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, pubSubProjectPath, msgRequiredInRun))
	}
	if p.Subscription == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, pubSubSubscriptionPath, msgRequiredInRun))
	}
	return errs
}

// validateDefault rejects the parameters and secrets of the other methods.
func (c Config) validateDefault() []error {
	errs := c.rejectExternalAccount()
	errs = append(errs, c.rejectImpersonation()...)
	if !c.Connection.Secrets.ServiceAccountKey.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, serviceAccountKeyPath, msgNotAllowed))
	}
	return errs
}

// validateServiceAccountKey checks the key of AuthMethodServiceAccountKey and rejects the
// parameters of the other methods.
func (c Config) validateServiceAccountKey() []error {
	errs := c.rejectExternalAccount()
	errs = append(errs, c.rejectImpersonation()...)
	key := c.Connection.Secrets.ServiceAccountKey.Read()
	if key == "" {
		return append(errs, fieldError(settings.ErrMissingSetting, serviceAccountKeyPath, msgRequired))
	}
	if message := credentialsProblem([]byte(key), serviceAccountKeyType, msgNotServiceAccount); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, serviceAccountKeyPath, message))
	}
	return errs
}

// validateExternalAccount checks the configuration file of AuthMethodExternalAccount and rejects
// the parameters and secrets of the other methods.
func (c Config) validateExternalAccount() []error {
	errs := c.rejectImpersonation()
	if !c.Connection.Secrets.ServiceAccountKey.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, serviceAccountKeyPath, msgNotAllowed))
	}
	configFile := c.Connection.Parameters.ConfigFile
	switch {
	case configFile == "":
		return append(errs, fieldError(settings.ErrMissingSetting, configFilePath, msgRequired))
	case !filepath.IsAbs(configFile):
		return append(errs, fieldError(settings.ErrInvalidSetting, configFilePath, msgAbsolutePath))
	}

	content, err := os.ReadFile(configFile)
	if err != nil {
		return append(errs, fieldError(settings.ErrInvalidSetting, configFilePath, msgUnreadableFile))
	}
	if message := credentialsProblem(content, externalAccountFileType, msgNotExternalAccount); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, configFilePath, message))
	}
	return errs
}

// validateImpersonation checks the parameters and the optional base key of
// AuthMethodImpersonation and rejects the parameter of AuthMethodExternalAccount.
func (c Config) validateImpersonation() []error {
	errs := c.rejectExternalAccount()
	if c.Connection.Parameters.TargetServiceAccount == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, targetServiceAccountPath, msgRequired))
	}
	if key := c.Connection.Secrets.ServiceAccountKey.Read(); key != "" {
		if message := credentialsProblem([]byte(key), serviceAccountKeyType, msgNotServiceAccount); message != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, serviceAccountKeyPath, message))
		}
	}
	return errs
}

// rejectExternalAccount returns an error when the parameter of AuthMethodExternalAccount is set.
func (c Config) rejectExternalAccount() []error {
	if c.Connection.Parameters.ConfigFile != "" {
		return []error{fieldError(settings.ErrInvalidSetting, configFilePath, msgNotAllowed)}
	}
	return nil
}

// rejectImpersonation returns an error for each parameter of AuthMethodImpersonation that is set.
func (c Config) rejectImpersonation() []error {
	parameters := c.Connection.Parameters
	var errs []error
	if parameters.TargetServiceAccount != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, targetServiceAccountPath, msgNotAllowed))
	}
	if len(parameters.Delegates) > 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, delegatesPath, msgNotAllowed))
	}
	if len(parameters.Scopes) > 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, scopesPath, msgNotAllowed))
	}
	return errs
}

// credentialsProblem returns what is wrong with content as a credential file of Google Cloud whose
// type field is fileType, or the empty string. wrongType is the message of a JSON object of
// another type. The client libraries accept a credential file only after this check, as they ask
// for credentials coming from a configuration. The messages never quote the content.
func credentialsProblem(content []byte, fileType, wrongType string) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(content, &fields); err != nil {
		return msgInvalidJSON
	}
	var actualType string
	if err := json.Unmarshal(fields[credentialsFileTypeField], &actualType); err != nil || actualType != fileType {
		return wrongType
	}
	return ""
}

// resolve returns the settings the source works with. The configuration must be valid and its
// secrets resolved.
func (c Config) resolve() sourceSettings {
	parameters := c.Connection.Parameters
	resolved := sourceSettings{
		credentials: credentials{method: c.Connection.AuthMethod},
		asset:       assetSettings{Parent: c.SyncParent},
		pubSub: pubSubSettings{
			ProjectID:      c.Pubsub.Project,
			SubscriptionID: c.Pubsub.Subscription,
		},
	}
	if c.SyncParent == "" {
		resolved.asset.syncError = fieldError(settings.ErrMissingSetting, syncParentPath, msgRequiredInSync)
	}
	resolved.pubSub.streamError = errors.Join(c.Pubsub.missingInRun()...)

	switch c.Connection.AuthMethod {
	case AuthMethodServiceAccountKey:
		resolved.credentials.serviceAccountKey = []byte(c.Connection.Secrets.ServiceAccountKey.Read())
	case AuthMethodExternalAccount:
		resolved.credentials.configFile = parameters.ConfigFile
	case AuthMethodImpersonation:
		if key := c.Connection.Secrets.ServiceAccountKey.Read(); key != "" {
			resolved.credentials.serviceAccountKey = []byte(key)
		}
		resolved.credentials.targetServiceAccount = parameters.TargetServiceAccount
		resolved.credentials.delegates = parameters.Delegates
		resolved.credentials.scopes = parameters.Scopes
		if len(parameters.Scopes) == 0 {
			resolved.credentials.scopes = []string{CloudPlatformScope}
		}
	}
	return resolved
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	credentials credentials
	asset       assetSettings
	pubSub      pubSubSettings
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
