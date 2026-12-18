// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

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

// envConfig holds the Azure DevOps settings read from the environment.
type envConfig struct {
	OrganizationURL string `env:"AZURE_DEVOPS_ORGANIZATION_URL"`
	PersonalToken   string `env:"AZURE_DEVOPS_PERSONAL_TOKEN"`
	WebhookPath     string `env:"AZURE_DEVOPS_WEBHOOK_PATH" envDefault:"/azure-devops/webhook"`
	WebhookUser     string `env:"AZURE_DEVOPS_WEBHOOK_USER"`
	WebhookPassword string `env:"AZURE_DEVOPS_WEBHOOK_PASSWORD"`
}

// NewSourceFromEnv constructs a Source from the AZURE_DEVOPS_* environment variables. The
// organization URL and the personal access token are checked only when a sync starts, and the
// webhook user and password only when the webhook is requested. The requests to the REST API
// have no timeout.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, handleErr(err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the AZURE_DEVOPS_* environment variables and returns the settings of the
// source, with the errors of the missing settings naming the variables.
func settingsFromEnv() (sourceSettings, error) {
	vars, err := env.ParseAs[envConfig]()
	if err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		API: apiSettings{
			OrganizationURL:        vars.OrganizationURL,
			PersonalToken:          vars.PersonalToken,
			missingOrganizationURL: fmt.Errorf("%w: %s", ErrMissingEnvVariable, "AZURE_DEVOPS_ORGANIZATION_URL"),
			missingPersonalToken:   fmt.Errorf("%w: %s", ErrMissingEnvVariable, "AZURE_DEVOPS_PERSONAL_TOKEN"),
		},
		Webhook: webhookSettings{
			WebhookPath:     vars.WebhookPath,
			WebhookUser:     vars.WebhookUser,
			WebhookPassword: vars.WebhookPassword,
			missingPassword: fmt.Errorf("%w: %s", ErrInvalidEnvVariable,
				"if AZURE_DEVOPS_WEBHOOK_USER is set, AZURE_DEVOPS_WEBHOOK_PASSWORD must be set too"),
		},
	}, nil
}
