// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	"errors"
	"fmt"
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
	urlEnvName              = "SYSDIG_URL"
	apiTokenEnvName         = "SYSDIG_API_TOKEN" //nolint:gosec // G101: the name of a variable, not a credential
	pageSizeEnvName         = "SYSDIG_PAGE_SIZE"
	vulnerabilityURLEnvName = "SYSDIG_BASE_URL"
	bearerTokenEnvName      = "SYSDIG_BEARER_TOKEN" //nolint:gosec // G101: the name of a variable, not a credential
)

// envConfig holds the Sysdig SysQL API settings read from the environment.
type envConfig struct {
	URL         string        `env:"SYSDIG_URL"`
	APIToken    string        `env:"SYSDIG_API_TOKEN"`
	HTTPTimeout time.Duration `env:"SYSDIG_HTTP_TIMEOUT" envDefault:"30s"`
	PageSize    int           `env:"SYSDIG_PAGE_SIZE"    envDefault:"1000"`
}

// envWebhookConfig holds the Sysdig webhook and Vulnerability API settings read from the
// environment. SYSDIG_BASE_URL and SYSDIG_BEARER_TOKEN have no fallback.
type envWebhookConfig struct {
	WebhookPath string `env:"SYSDIG_WEBHOOK_URL"  envDefault:"/sysdig/webhook"`
	BaseURL     string `env:"SYSDIG_BASE_URL"`
	BearerToken string `env:"SYSDIG_BEARER_TOKEN"`
}

// NewSourceFromEnv constructs a Source from the SYSDIG_* environment variables. It returns
// ErrSysdigSource if they are missing or invalid. SYSDIG_BASE_URL and SYSDIG_BEARER_TOKEN are
// checked only when the webhook is requested.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSysdigSource, err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the SYSDIG_* environment variables, validates them and returns the
// settings of the source. The SysQL API settings are read and checked before the webhook settings.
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
			WebhookPath:               webhookVars.WebhookPath,
			VulnerabilityURL:          webhookVars.BaseURL,
			VulnerabilityToken:        webhookVars.BearerToken,
			missingVulnerabilityURL:   fmt.Errorf("%w: %s", ErrMissingEnvVariable, vulnerabilityURLEnvName),
			missingVulnerabilityToken: fmt.Errorf("%w: %s", ErrMissingEnvVariable, bearerTokenEnvName),
		},
	}, nil
}

// validate checks that all required variables are set and that the page size is within bounds.
func (c envConfig) validate() error {
	if len(c.URL) == 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, urlEnvName)
	}
	if len(c.APIToken) == 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, apiTokenEnvName)
	}
	if c.PageSize < 1 || c.PageSize > sysdigMaxPageSize {
		return fmt.Errorf("%w: %s must be between 1 and %d, got %d", ErrInvalidEnvVariable, pageSizeEnvName, sysdigMaxPageSize, c.PageSize)
	}
	return nil
}
