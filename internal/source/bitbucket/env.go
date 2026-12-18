// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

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

const webhookSecretEnvName = "BITBUCKET_WEBHOOK_SECRET" //nolint:gosec // G101: the name of a variable, not a credential

// envConfig holds the Bitbucket API settings read from the environment. BITBUCKET_URL is the root
// of the REST API, used as it is.
type envConfig struct {
	URL         string        `env:"BITBUCKET_URL"          envDefault:"https://api.bitbucket.org"`
	AccessToken string        `env:"BITBUCKET_ACCESS_TOKEN"`
	APIUsername string        `env:"BITBUCKET_API_USERNAME"`
	APIToken    string        `env:"BITBUCKET_API_TOKEN"`
	HTTPTimeout time.Duration `env:"BITBUCKET_HTTP_TIMEOUT"  envDefault:"30s"`
	Workspace   string        `env:"BITBUCKET_WORKSPACE"`
}

// envWebhookConfig holds the Bitbucket webhook settings read from the environment.
type envWebhookConfig struct {
	WebhookSecret string `env:"BITBUCKET_WEBHOOK_SECRET"`
	WebhookPath   string `env:"BITBUCKET_WEBHOOK_PATH"   envDefault:"/bitbucket/webhook"`
}

// NewSourceFromEnv constructs a Source from the BITBUCKET_* environment variables. It returns
// ErrBitbucketSource if they are missing or invalid. BITBUCKET_WEBHOOK_SECRET is checked only when
// the webhook is requested.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBitbucketSource, err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the BITBUCKET_* environment variables, validates them and returns the
// settings of the source. The API settings are read and checked before the webhook settings. The
// authentication method follows from the variables set: BITBUCKET_ACCESS_TOKEN for a bearer token,
// BITBUCKET_API_USERNAME and BITBUCKET_API_TOKEN for basic authentication.
func settingsFromEnv() (sourceSettings, error) {
	vars, err := env.ParseAs[envConfig]()
	if err != nil {
		return sourceSettings{}, err
	}
	if err := vars.validate(); err != nil {
		return sourceSettings{}, err
	}

	webhookVars, err := env.ParseAs[envWebhookConfig]()
	if err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		// The variables hold exactly the API settings, used as they are.
		API: apiSettings(vars),
		Webhook: webhookSettings{
			WebhookPath:   webhookVars.WebhookPath,
			WebhookSecret: webhookVars.WebhookSecret,
			missingSecret: fmt.Errorf("%w: %s", ErrMissingEnvVariable, webhookSecretEnvName),
		},
	}, nil
}

// validate checks that exactly one authentication method is configured, completely.
func (c envConfig) validate() error {
	hasAccessToken := c.AccessToken != ""
	hasBasicAuth := c.APIUsername != "" || c.APIToken != ""

	switch {
	case !hasAccessToken && !hasBasicAuth:
		return fmt.Errorf("%w: one of BITBUCKET_ACCESS_TOKEN or BITBUCKET_API_USERNAME/BITBUCKET_API_TOKEN must be set",
			ErrMissingEnvVariable)
	case hasAccessToken && hasBasicAuth:
		return fmt.Errorf("%w: BITBUCKET_ACCESS_TOKEN and BITBUCKET_API_USERNAME/BITBUCKET_API_TOKEN are mutually exclusive",
			ErrInvalidEnvVariable)
	case hasBasicAuth && (c.APIUsername == "" || c.APIToken == ""):
		return fmt.Errorf("%w: BITBUCKET_API_USERNAME and BITBUCKET_API_TOKEN must both be set for basic auth",
			ErrMissingEnvVariable)
	}

	return nil
}
