// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"errors"
	"fmt"
	"strings"

	"github.com/caarlos0/env/v11"

	"github.com/mia-platform/ibdm/internal/source/console/service"
)

const (
	MessageInvalidWebhookPath = "CONSOLE_WEBHOOK_PATH must start with '/'"
)

var (
	ErrWebhookConfigNotValid = errors.New("console source configuration not valid")
)

// envWebhookConfig holds the Console webhook settings read from the environment.
type envWebhookConfig struct {
	WebhookPath   string `env:"CONSOLE_WEBHOOK_PATH" envDefault:"/console/webhook"`
	WebhookSecret string `env:"CONSOLE_WEBHOOK_SECRET"`
}

// NewSourceFromEnv constructs a Source from the CONSOLE_* environment variables. It returns
// ErrSourceCreation if either the webhook settings or the settings of the Console API are missing
// or invalid. CONSOLE_WEBHOOK_SECRET is checked only when the webhook is requested.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceCreation, err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the CONSOLE_* environment variables, validates them and returns the
// settings of the source. The webhook settings are read and checked before the settings of the
// Console API.
func settingsFromEnv() (sourceSettings, error) {
	webhookVars, err := env.ParseAs[envWebhookConfig]()
	if err != nil {
		return sourceSettings{}, err
	}
	if err := webhookVars.validate(); err != nil {
		return sourceSettings{}, err
	}

	api, err := service.SettingsFromEnv()
	if err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		API: api,
		Webhook: webhookSettings{
			WebhookPath:   webhookVars.WebhookPath,
			WebhookSecret: webhookVars.WebhookSecret,
			missingSecret: ErrWebhookSecretMissing,
		},
	}, nil
}

// validate checks that the webhook path starts with a slash.
func (c envWebhookConfig) validate() error {
	errorsList := make([]string, 0)

	if !strings.HasPrefix(c.WebhookPath, "/") {
		errorsList = append(errorsList, MessageInvalidWebhookPath)
	}

	if len(errorsList) > 0 {
		return fmt.Errorf("%w: %v", ErrWebhookConfigNotValid, strings.Join(errorsList, "; "))
	}
	return nil
}
