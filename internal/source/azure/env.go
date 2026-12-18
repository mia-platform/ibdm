// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"errors"
	"fmt"

	"github.com/caarlos0/env/v11"
)

var (
	// ErrMissingEnvVariable reports missing mandatory environment variables.
	ErrMissingEnvVariable = errors.New("missing environment variable")
	// ErrInvalidEnvVariable reports malformed environment variable values.
	ErrInvalidEnvVariable = errors.New("invalid environment value")
)

// envConfig holds the Azure settings read from the environment.
type envConfig struct {
	SubscriptionID string `env:"AZURE_SUBSCRIPTION_ID"`

	EventHubConnectionString string `env:"AZURE_EVENT_HUB_CONNECTION_STRING"`
	EventHubNamespace        string `env:"AZURE_EVENT_HUB_NAMESPACE"`
	EventHubName             string `env:"AZURE_EVENT_HUB_NAME"`
	EventHubConsumerGroup    string `env:"AZURE_EVENT_HUB_CONSUMER_GROUP" envDefault:"$Default"`

	CheckpointConnectionString string `env:"AZURE_STORAGE_BLOB_CONNECTION_STRING"`
	CheckpointStorageAccount   string `env:"AZURE_STORAGE_BLOB_ACCOUNT_NAME"`
	CheckpointContainerName    string `env:"AZURE_STORAGE_BLOB_CONTAINER_NAME"`
}

// NewSourceFromEnv returns a ready-to-use Source from the AZURE_* environment variables. It
// authenticates with the default credential chain of the Azure SDK. The subscription is checked
// only when a sync or the event stream starts, and the Event Hub and checkpoint store settings
// only when the event stream starts.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, handleError(err)
	}
	return newSource(cfg, sdkCredentialConstructors(), sdkClientConstructors())
}

// settingsFromEnv parses the AZURE_* environment variables and returns the settings of the
// source, with the errors of the missing or invalid settings naming the variables.
func settingsFromEnv() (sourceSettings, error) {
	vars, err := env.ParseAs[envConfig]()
	if err != nil {
		return sourceSettings{}, err
	}
	return vars.settings(), nil
}

// settings returns the settings of the source for the variables, authenticated with the default
// credential chain.
func (c envConfig) settings() sourceSettings {
	return sourceSettings{
		SubscriptionID:             c.SubscriptionID,
		EventHubConnectionString:   c.EventHubConnectionString,
		EventHubNamespace:          c.EventHubNamespace,
		EventHubName:               c.EventHubName,
		EventHubConsumerGroup:      c.EventHubConsumerGroup,
		CheckpointConnectionString: c.CheckpointConnectionString,
		CheckpointStorageAccount:   c.CheckpointStorageAccount,
		CheckpointContainerName:    c.CheckpointContainerName,
		credentials:                credentials{method: AuthMethodDefault},
		syncError:                  c.validateForSync(),
		streamError:                c.validateForEventStream(),
	}
}

// validateForSync checks if the configuration is valid for sync operations.
func (c envConfig) validateForSync() error {
	if len(c.SubscriptionID) == 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, "AZURE_SUBSCRIPTION_ID")
	}

	return nil
}

// validateForEventStream checks if the configuration is valid for event stream operations.
func (c envConfig) validateForEventStream() error {
	switch {
	case len(c.SubscriptionID) == 0:
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, "AZURE_SUBSCRIPTION_ID")
	case len(c.EventHubConnectionString) == 0 && len(c.EventHubNamespace) == 0:
		return fmt.Errorf("%w: %s", ErrInvalidEnvVariable, "one of AZURE_EVENT_HUB_CONNECTION_STRING or AZURE_EVENT_HUB_NAMESPACE must be present")
	case len(c.EventHubNamespace) > 0 && len(c.EventHubName) == 0:
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, "AZURE_EVENT_HUB_NAME")
	case len(c.CheckpointConnectionString) == 0 && len(c.CheckpointStorageAccount) == 0:
		return fmt.Errorf("%w: %s", ErrInvalidEnvVariable, "one of AZURE_STORAGE_BLOB_CONNECTION_STRING or AZURE_STORAGE_BLOB_ACCOUNT_NAME must be present")
	case len(c.CheckpointStorageAccount) > 0 && len(c.CheckpointContainerName) == 0:
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, "AZURE_STORAGE_BLOB_CONTAINER_NAME")
	}

	return nil
}
