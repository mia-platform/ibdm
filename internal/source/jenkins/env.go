// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jenkins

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
	urlEnvName      = "JENKINS_URL"
	usernameEnvName = "JENKINS_USERNAME"
	apiTokenEnvName = "JENKINS_API_TOKEN"
	timeoutEnvName  = "JENKINS_HTTP_TIMEOUT"
)

// envConfig holds the Jenkins settings read from the environment.
type envConfig struct {
	URL         string        `env:"JENKINS_URL"`
	Username    string        `env:"JENKINS_USERNAME"`
	APIToken    string        `env:"JENKINS_API_TOKEN"`
	HTTPTimeout time.Duration `env:"JENKINS_HTTP_TIMEOUT" envDefault:"30s"`
}

// NewSourceFromEnv constructs a Source from the JENKINS_URL, JENKINS_USERNAME, JENKINS_API_TOKEN
// and JENKINS_HTTP_TIMEOUT environment variables. It returns ErrJenkinsSource if they are missing
// or invalid.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, handleErr(err)
	}

	src, err := newSource(cfg)
	if err != nil {
		return nil, handleErr(err)
	}
	return src, nil
}

// settingsFromEnv parses the JENKINS_* environment variables, validates them and returns the
// settings of the source, with the controller URL stripped of any trailing slash.
func settingsFromEnv() (sourceSettings, error) {
	vars, err := env.ParseAs[envConfig]()
	if err != nil {
		return sourceSettings{}, fmt.Errorf("%w: %w", ErrInvalidEnvVariable, err)
	}

	if err := vars.validate(); err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		URL:         strings.TrimRight(vars.URL, "/"),
		Username:    vars.Username,
		APIToken:    vars.APIToken,
		HTTPTimeout: vars.HTTPTimeout,
	}, nil
}

// validate checks that the required variables are set and that the controller URL and the HTTP
// timeout are usable.
func (c envConfig) validate() error {
	missing := make([]string, 0)
	if c.URL == "" {
		missing = append(missing, urlEnvName)
	}
	if c.Username == "" {
		missing = append(missing, usernameEnvName)
	}
	if c.APIToken == "" {
		missing = append(missing, apiTokenEnvName)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, strings.Join(missing, ", "))
	}

	if problem := urlProblem(c.URL); problem != "" {
		if problem == msgInvalidURL {
			problem = "is " + problem
		}
		return fmt.Errorf("%w: %s %s", ErrInvalidEnvVariable, urlEnvName, problem)
	}

	if c.HTTPTimeout <= 0 {
		return fmt.Errorf("%w: %s must be a positive duration", ErrInvalidEnvVariable, timeoutEnvName)
	}

	return nil
}
