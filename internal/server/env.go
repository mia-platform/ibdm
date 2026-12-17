// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package server

import (
	"errors"
	"fmt"
	"strings"

	"github.com/caarlos0/env/v11"
)

var (
	// ErrEnvVariablesNotValid reports environment variables ConfigFromEnv cannot use.
	ErrEnvVariablesNotValid = errors.New("environment variables not valid")
)

// envConfig holds the server settings read from the environment.
type envConfig struct {
	DisableStartupMessage bool   `env:"DISABLE_STARTUP_MESSAGE" envDefault:"true"`
	HTTPHost              string `env:"HTTP_HOST" envDefault:"0.0.0.0"`
	HTTPPort              int    `env:"HTTP_PORT" envDefault:"3000"`
	// MaxBodySize is the largest request body accepted, in bytes; larger bodies are answered 413.
	MaxBodySize int64 `env:"HTTP_MAX_BODY_SIZE" envDefault:"4194304"`
}

// ConfigFromEnv reads the configuration of the server from the HTTP_HOST, HTTP_PORT,
// HTTP_MAX_BODY_SIZE and DISABLE_STARTUP_MESSAGE environment variables, with the defaults of
// DefaultConfig. Every error matches ErrEnvVariablesNotValid.
func ConfigFromEnv() (Config, error) {
	var envVars envConfig
	if err := env.Parse(&envVars); err != nil {
		return Config{}, fmt.Errorf("%w: %s", ErrEnvVariablesNotValid, err.Error())
	}

	if err := validateEnvironmentVariables(&envVars); err != nil {
		return Config{}, err
	}
	return Config{
		Host:                  envVars.HTTPHost,
		Port:                  envVars.HTTPPort,
		MaxBodySize:           envVars.MaxBodySize,
		DisableStartupMessage: envVars.DisableStartupMessage,
	}, nil
}

func validateEnvironmentVariables(envVars *envConfig) error {
	envError := make([]string, 0)

	if envVars.HTTPPort < 0 || envVars.HTTPPort > maxPort {
		envError = append(envError, "HTTP_PORT is out of valid range (1-65535)")
	}

	if envVars.MaxBodySize <= 0 {
		envError = append(envError, "HTTP_MAX_BODY_SIZE must be a positive number of bytes")
	}

	if len(envError) > 0 {
		return fmt.Errorf("%w: %s", ErrEnvVariablesNotValid, strings.Join(envError, ", "))
	}
	return nil
}
