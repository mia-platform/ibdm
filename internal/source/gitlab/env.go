// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"errors"
	"fmt"
	"strings"

	"github.com/caarlos0/env/v11"
)

var (
	// ErrSourceConfigNotValid is returned when the source configuration is invalid.
	ErrSourceConfigNotValid = errors.New("gitlab source configuration not valid")
	// ErrWebhookConfigNotValid is returned when the webhook configuration is invalid.
	ErrWebhookConfigNotValid = errors.New("gitlab webhook configuration not valid")
)

const (
	msgMissingBaseURL     = "GITLAB_BASE_URL is required"
	msgInvalidWebhookPath = "GITLAB_WEBHOOK_PATH must start with '/'"
)

// envAPIConfig holds the GitLab API settings read from the environment.
type envAPIConfig struct {
	Token   string `env:"GITLAB_TOKEN,required"`
	BaseURL string `env:"GITLAB_BASE_URL,required"`
}

// envWebhookConfig holds the GitLab webhook settings read from the environment.
type envWebhookConfig struct {
	WebhookPath  string `env:"GITLAB_WEBHOOK_PATH" envDefault:"/gitlab/webhook"`
	WebhookToken string `env:"GITLAB_WEBHOOK_TOKEN"`
}

// NewSourceFromEnv constructs a Source from the GITLAB_* environment variables. It returns
// ErrSourceCreation if either the API settings or the webhook settings are missing or invalid.
// GITLAB_WEBHOOK_TOKEN is checked only when the webhook is requested.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceCreation, err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the GITLAB_* environment variables, validates them and returns the
// settings of the source. The API settings are read and checked before the webhook settings.
func settingsFromEnv() (sourceSettings, error) {
	apiVars, err := env.ParseAs[envAPIConfig]()
	if err != nil {
		return sourceSettings{}, err
	}
	if err := apiVars.validate(); err != nil {
		return sourceSettings{}, err
	}

	webhookVars, err := env.ParseAs[envWebhookConfig]()
	if err != nil {
		return sourceSettings{}, err
	}
	if err := webhookVars.validate(); err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		API: apiSettings(apiVars),
		Webhook: webhookSettings{
			WebhookPath:         webhookVars.WebhookPath,
			WebhookToken:        webhookVars.WebhookToken,
			missingWebhookToken: ErrWebhookTokenMissing,
		},
	}, nil
}

// validate checks that the base URL is not empty.
func (c envAPIConfig) validate() error {
	if c.BaseURL == "" {
		return fmt.Errorf("%w: %s", ErrSourceConfigNotValid, msgMissingBaseURL)
	}
	return nil
}

// validate checks that the webhook path starts with a slash.
func (c envWebhookConfig) validate() error {
	if !strings.HasPrefix(c.WebhookPath, "/") {
		return fmt.Errorf("%w: %s", ErrWebhookConfigNotValid, msgInvalidWebhookPath)
	}
	return nil
}
