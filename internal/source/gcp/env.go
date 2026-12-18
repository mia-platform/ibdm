// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"errors"
	"fmt"
	"strings"

	"github.com/caarlos0/env/v11"
)

var (
	// ErrMissingEnvVariable reports missing mandatory environment variables.
	ErrMissingEnvVariable = errors.New("missing environment variable")
	// ErrInvalidEnvVariable reports malformed environment variable values.
	ErrInvalidEnvVariable = errors.New("invalid environment value")
)

// envConfig holds the Google Cloud settings read from the environment.
type envConfig struct {
	ProjectID      string `env:"GOOGLE_CLOUD_PUBSUB_PROJECT"`
	SubscriptionID string `env:"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION"`
	Parent         string `env:"GOOGLE_CLOUD_SYNC_PARENT"`
}

// NewSourceFromEnv returns a ready-to-use Source from the GOOGLE_CLOUD_* environment variables.
// The clients authenticate with Application Default Credentials. The sync parent is checked only
// when a sync starts, and the Pub/Sub project and subscription only when the event stream starts.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, handleError(err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the GOOGLE_CLOUD_* environment variables and returns the settings of the
// source, with the errors of the missing or invalid settings naming the variables.
func settingsFromEnv() (sourceSettings, error) {
	vars, err := env.ParseAs[envConfig]()
	if err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		credentials: credentials{method: AuthMethodDefault},
		asset: assetSettings{
			Parent:    vars.Parent,
			syncError: checkEnvSyncParent(vars.Parent),
		},
		pubSub: pubSubSettings{
			ProjectID:      vars.ProjectID,
			SubscriptionID: vars.SubscriptionID,
			streamError:    checkEnvPubSub(vars.ProjectID, vars.SubscriptionID),
		},
	}, nil
}

// checkEnvPubSub returns the error naming the Pub/Sub variables that are missing, or nil.
func checkEnvPubSub(projectID, subscriptionID string) error {
	missingEnvs := make([]string, 0)
	if projectID == "" {
		missingEnvs = append(missingEnvs, "GOOGLE_CLOUD_PUBSUB_PROJECT")
	}
	if subscriptionID == "" {
		missingEnvs = append(missingEnvs, "GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION")
	}

	if len(missingEnvs) > 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, strings.Join(missingEnvs, ", "))
	}
	return nil
}

// checkEnvSyncParent returns the error about a missing or malformed GOOGLE_CLOUD_SYNC_PARENT, or
// nil.
func checkEnvSyncParent(parent string) error {
	if parent == "" {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, "GOOGLE_CLOUD_SYNC_PARENT")
	}

	if !syncParentRegex.MatchString(parent) {
		return fmt.Errorf("%w: %s", ErrInvalidEnvVariable, "GOOGLE_CLOUD_SYNC_PARENT must be one of 'organizations/[organization-number]', 'projects/[project-id]', 'projects/[project-number]', or 'folders/[folder-number]'")
	}
	return nil
}
