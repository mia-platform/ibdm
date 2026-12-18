// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sonarqube

import (
	"errors"
	"fmt"
	"net/url"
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
	urlEnvName           = "SONARQUBE_URL"
	publicURLEnvName     = "SONARQUBE_PUBLIC_URL"
	tokenEnvName         = "SONARQUBE_TOKEN" //nolint:gosec // G101: the name of a variable, not a credential
	maxIssuesEnvName     = "SONARQUBE_MAX_ISSUES"
	webhookSecretEnvName = "SONARQUBE_WEBHOOK_SECRET" //nolint:gosec // G101: the name of a variable, not a credential
	allowUnsignedEnvName = "SONARQUBE_WEBHOOK_ALLOW_UNSIGNED"
)

// envConfig holds the SonarQube settings shared by sync and webhook, read from the environment.
// SONARQUBE_ISSUE_STATUSES is passed to the Web API as it is; SONARQUBE_PROJECT_KEYS is a
// comma-separated list whose keys are trimmed and whose empty items are dropped.
type envConfig struct {
	URL           string        `env:"SONARQUBE_URL"`
	PublicURL     string        `env:"SONARQUBE_PUBLIC_URL"`
	Token         string        `env:"SONARQUBE_TOKEN"`
	HTTPTimeout   time.Duration `env:"SONARQUBE_HTTP_TIMEOUT"   envDefault:"30s"`
	IssueStatuses string        `env:"SONARQUBE_ISSUE_STATUSES" envDefault:"OPEN,CONFIRMED"`
	NewCodeOnly   bool          `env:"SONARQUBE_NEW_CODE_ONLY"  envDefault:"false"`
	MaxIssues     int           `env:"SONARQUBE_MAX_ISSUES"     envDefault:"20000"`
	ProjectKeys   []string      `env:"SONARQUBE_PROJECT_KEYS"   envSeparator:","`

	SCMProvider string `env:"SONARQUBE_SCM_PROVIDER"     envDefault:"auto"`
	SCMTemplate string `env:"SONARQUBE_SCM_URL_TEMPLATE"`
}

// envWebhookConfig holds the SonarQube webhook settings read from the environment.
type envWebhookConfig struct {
	WebhookPath   string `env:"SONARQUBE_WEBHOOK_PATH"           envDefault:"/sonarqube/webhook"`
	WebhookSecret string `env:"SONARQUBE_WEBHOOK_SECRET"`
	AllowUnsigned bool   `env:"SONARQUBE_WEBHOOK_ALLOW_UNSIGNED" envDefault:"false"`
}

// NewSourceFromEnv constructs a Source from the SONARQUBE_* environment variables. It returns
// ErrSonarQubeSource if they are missing or invalid. SONARQUBE_WEBHOOK_SECRET is checked only
// when the webhook is requested.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSonarQubeSource, err)
	}
	return newSource(cfg), nil
}

// settingsFromEnv parses the SONARQUBE_* environment variables, validates them and returns the
// settings of the source. The settings shared by sync and webhook are read and checked before the
// webhook settings.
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

	provider, err := parseProvider(vars.SCMProvider)
	if err != nil {
		return sourceSettings{}, err
	}

	return sourceSettings{
		API: apiSettings{
			URL:           strings.TrimRight(vars.URL, "/"),
			PublicURL:     strings.TrimRight(vars.PublicURL, "/"),
			Token:         vars.Token,
			HTTPTimeout:   vars.HTTPTimeout,
			IssueStatuses: vars.IssueStatuses,
			NewCodeOnly:   vars.NewCodeOnly,
			MaxIssues:     vars.MaxIssues,
			ProjectKeys:   cleanList(vars.ProjectKeys),
		},
		Webhook: webhookSettings{
			WebhookPath:   webhookVars.WebhookPath,
			WebhookSecret: webhookVars.WebhookSecret,
			AllowUnsigned: webhookVars.AllowUnsigned,
			missingSecret: fmt.Errorf("%w: %s (or set %s=true to accept unauthenticated deliveries)",
				ErrMissingEnvVariable, webhookSecretEnvName, allowUnsignedEnvName),
		},
		SCM: scmSettings{
			provider:    provider,
			urlTemplate: vars.SCMTemplate,
		},
	}, nil
}

// validate checks that all required variables are present and that the optional ones are within
// acceptable bounds.
func (c envConfig) validate() error {
	missing := make([]string, 0)
	if c.URL == "" {
		missing = append(missing, urlEnvName)
	}
	if c.Token == "" {
		missing = append(missing, tokenEnvName)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, strings.Join(missing, ", "))
	}

	if err := validateHTTPURL(urlEnvName, c.URL); err != nil {
		return err
	}
	if c.PublicURL != "" {
		if err := validateHTTPURL(publicURLEnvName, c.PublicURL); err != nil {
			return err
		}
	}

	if c.MaxIssues < 1 {
		return fmt.Errorf("%w: %s must be at least 1, got %d", ErrInvalidEnvVariable, maxIssuesEnvName, c.MaxIssues)
	}

	if _, err := parseProvider(c.SCMProvider); err != nil {
		return err
	}

	return nil
}

// validateHTTPURL checks that value, the value of the variable name, is an absolute http(s) URL.
// Checked at startup: a typo in a base URL otherwise surfaces hours later as a connection error on
// the first webhook. Unlike a configuration document, the variables may carry user information, a
// query or a fragment.
func validateHTTPURL(name, value string) error {
	switch urlProblem(value) {
	case msgInvalidURL:
		_, err := url.Parse(value)
		return fmt.Errorf("%w: %s is not a valid URL: %w", ErrInvalidEnvVariable, name, err)
	case msgURLScheme, msgURLHost:
		return fmt.Errorf("%w: %s must be an absolute http or https URL, got %q", ErrInvalidEnvVariable, name, value)
	}
	return nil
}
