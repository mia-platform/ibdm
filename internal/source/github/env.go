// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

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
	tokenEnvName         = "GITHUB_TOKEN" //nolint:gosec // G101: the name of a variable, not a credential
	orgEnvName           = "GITHUB_ORG"
	pageSizeEnvName      = "GITHUB_PAGE_SIZE"
	webhookSecretEnvName = "GITHUB_WEBHOOK_SECRET" //nolint:gosec // G101: the name of a variable, not a credential
)

// envConfig holds the GitHub settings read from the environment. GITHUB_URL is the root of the
// REST API, used as it is.
type envConfig struct {
	URL           string        `env:"GITHUB_URL"            envDefault:"https://api.github.com"`
	Token         string        `env:"GITHUB_TOKEN"`
	Org           string        `env:"GITHUB_ORG"`
	HTTPTimeout   time.Duration `env:"GITHUB_HTTP_TIMEOUT"   envDefault:"30s"`
	PageSize      int           `env:"GITHUB_PAGE_SIZE"      envDefault:"100"`
	WebhookSecret string        `env:"GITHUB_WEBHOOK_SECRET"`
	WebhookPath   string        `env:"GITHUB_WEBHOOK_PATH"   envDefault:"/github/webhook"`
}

// NewSourceFromEnv constructs a Source from the GITHUB_* environment variables. It returns
// ErrGitHubSource if they are missing or invalid. GITHUB_WEBHOOK_SECRET is checked only when the
// webhook is requested.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGitHubSource, err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the GITHUB_* environment variables, validates them and returns the
// settings of the source.
func settingsFromEnv() (sourceSettings, error) {
	vars, err := env.ParseAs[envConfig]()
	if err != nil {
		return sourceSettings{}, err
	}
	if err := vars.validate(); err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		URL:                  vars.URL,
		Token:                vars.Token,
		Org:                  vars.Org,
		HTTPTimeout:          vars.HTTPTimeout,
		PageSize:             vars.PageSize,
		WebhookSecret:        vars.WebhookSecret,
		WebhookPath:          vars.WebhookPath,
		missingWebhookSecret: fmt.Errorf("%w: %s", ErrMissingEnvVariable, webhookSecretEnvName),
	}, nil
}

// validate checks that all required variables are set and that the page size is within the
// limits of the REST API.
func (c envConfig) validate() error {
	if len(c.Token) == 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, tokenEnvName)
	}
	if len(c.Org) == 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, orgEnvName)
	}
	if c.PageSize < 1 || c.PageSize > githubMaxPageSize {
		return fmt.Errorf("%w: %s must be between 1 and %d, got %d", ErrInvalidEnvVariable, pageSizeEnvName, githubMaxPageSize, c.PageSize)
	}
	return nil
}
