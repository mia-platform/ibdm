// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package service

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/caarlos0/env/v11"
)

var (
	errParsingConfig       = errors.New("error parsing console configuration from environment variables")
	errMissingClientID     = errors.New("CONSOLE_CLIENT_ID is required when CONSOLE_CLIENT_SECRET is set")
	errMissingClientSecret = errors.New("CONSOLE_CLIENT_SECRET is required when CONSOLE_CLIENT_ID is set")
)

// envConfig holds the Console API settings read from the environment.
type envConfig struct {
	ConsoleEndpoint string `env:"CONSOLE_ENDPOINT,required"`
	ClientID        string `env:"CONSOLE_CLIENT_ID"`
	ClientSecret    string `env:"CONSOLE_CLIENT_SECRET"`
	AuthEndpoint    string `env:"CONSOLE_AUTH_ENDPOINT"`
}

// SettingsFromEnv parses the CONSOLE_ENDPOINT, CONSOLE_AUTH_ENDPOINT, CONSOLE_CLIENT_ID and
// CONSOLE_CLIENT_SECRET environment variables, validates them and returns the settings of a
// ConsoleService. The client credentials are used when both variables are set; setting only one
// of them is an error. The returned error is a *ConsoleError.
func SettingsFromEnv() (Settings, error) {
	vars, err := loadConfigFromEnv()
	if err != nil {
		return Settings{}, handleError(err)
	}
	return Settings{
		Endpoint:     vars.ConsoleEndpoint,
		AuthEndpoint: vars.AuthEndpoint,
		ClientID:     vars.ClientID,
		ClientSecret: vars.ClientSecret,
	}, nil
}

func loadConfigFromEnv() (*envConfig, error) {
	config, err := env.ParseAs[envConfig]()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errParsingConfig, err)
	}
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &config, nil
}

func (c *envConfig) validate() error {
	if c.ConsoleEndpoint == "" {
		return errors.New("CONSOLE_ENDPOINT is required")
	}
	_, err := url.Parse(c.ConsoleEndpoint)
	if err != nil {
		return fmt.Errorf("invalid CONSOLE_ENDPOINT: %w", err)
	}

	// Normalise: remove trailing slash so path concatenation is always correct.
	c.ConsoleEndpoint = strings.TrimRight(c.ConsoleEndpoint, "/")

	switch {
	case len(c.ClientID) > 0 && len(c.ClientSecret) == 0:
		return errMissingClientSecret
	case len(c.ClientSecret) > 0 && len(c.ClientID) == 0:
		return errMissingClientID
	}

	if len(c.AuthEndpoint) == 0 {
		c.AuthEndpoint = DefaultAuthEndpoint(c.ConsoleEndpoint)
	} else {
		_, err := url.Parse(c.AuthEndpoint)
		if err != nil {
			return fmt.Errorf("invalid CONSOLE_AUTH_ENDPOINT: %w", err)
		}
	}
	return nil
}
