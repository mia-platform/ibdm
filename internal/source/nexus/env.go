// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

var (
	// ErrMissingEnvVariable reports missing mandatory environment variables.
	ErrMissingEnvVariable = errors.New("missing environment variable")
	// ErrInvalidEnvVariable reports malformed environment variable values.
	ErrInvalidEnvVariable = errors.New("invalid environment value")
)

const (
	urlSchemaEnvName     = "NEXUS_URL_SCHEMA"
	urlHostEnvName       = "NEXUS_URL_HOST"
	tokenNameEnvName     = "NEXUS_TOKEN_NAME"
	tokenPasscodeEnvName = "NEXUS_TOKEN_PASSCODE"
	webhookSecretEnvName = "NEXUS_WEBHOOK_SECRET" //nolint:gosec // G101: the name of a variable, not a credential
)

// envConfig holds the Nexus REST API settings read from the environment. NEXUS_URL_SCHEMA and
// NEXUS_URL_HOST are joined with "://" into the root of the instance.
type envConfig struct {
	URLSchema          string        `env:"NEXUS_URL_SCHEMA"`
	URLHost            string        `env:"NEXUS_URL_HOST"`
	TokenName          string        `env:"NEXUS_TOKEN_NAME"`
	TokenPasscode      string        `env:"NEXUS_TOKEN_PASSCODE"`
	HTTPTimeout        time.Duration `env:"NEXUS_HTTP_TIMEOUT"        envDefault:"30s"`
	SpecificRepository string        `env:"NEXUS_SPECIFIC_REPOSITORY"`
}

// envWebhookConfig holds the Nexus webhook settings read from the environment.
type envWebhookConfig struct {
	WebhookSecret string `env:"NEXUS_WEBHOOK_SECRET"`
	WebhookPath   string `env:"NEXUS_WEBHOOK_PATH" envDefault:"/nexus/webhook"`
}

// NewSourceFromEnv constructs a Source from the NEXUS_* environment variables. It returns
// ErrNexusSource if they are missing or invalid.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNexusSource, err)
	}
	src, err := newSource(cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNexusSource, err)
	}
	return src, nil
}

// settingsFromEnv parses the NEXUS_* environment variables, validates them and returns the
// settings of the source. The REST API settings are read and checked before the webhook settings.
func settingsFromEnv() (sourceSettings, error) {
	apiVars, err := env.ParseAs[envConfig]()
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

	return sourceSettings{
		API: apiSettings(apiVars),
		Webhook: webhookSettings{
			WebhookSecret: webhookVars.WebhookSecret,
			WebhookPath:   webhookVars.WebhookPath,
			secretName:    webhookSecretEnvName,
		},
	}, nil
}

// validate checks that the required variables are set, naming every missing one.
func (c envConfig) validate() error {
	missing := make([]string, 0)

	if c.URLSchema == "" {
		missing = append(missing, urlSchemaEnvName)
	}
	if c.URLHost == "" {
		missing = append(missing, urlHostEnvName)
	}
	if c.TokenName == "" {
		missing = append(missing, tokenNameEnvName)
	}
	if c.TokenPasscode == "" {
		missing = append(missing, tokenPasscodeEnvName)
	}

	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, strings.Join(missing, ", "))
	}

	return nil
}
