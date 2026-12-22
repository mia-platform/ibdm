// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/google/uuid"
)

const (
	// testScopeAll syncs every test case.
	testScopeAll = "all"
	// testScopeLinked syncs only the test cases that trace to a synced requirement, risk or
	// control measure.
	testScopeLinked = "linked"
	// testScopeNone syncs no test case.
	testScopeNone = "none"
)

var (
	// ErrMissingEnvVariable reports missing mandatory environment variables.
	ErrMissingEnvVariable = errors.New("missing environment variable")
	// ErrInvalidEnvVariable reports malformed environment variable values.
	ErrInvalidEnvVariable = errors.New("invalid environment value")

	testScopes = []string{testScopeAll, testScopeLinked, testScopeNone}
)

// config holds the environment-driven P4SaMD settings.
type config struct {
	// URL is where every call goes, the token request included. URLs found in the responses are
	// never followed.
	URL string `env:"P4SAMD_URL"`
	// PublicURL is the address a person opens P4SaMD at, used for the link on each item. Empty
	// means URL.
	PublicURL string `env:"P4SAMD_PUBLIC_URL"`
	// ClientID and ClientSecret are the credentials of a read-only P4SaMD service account.
	ClientID     string `env:"P4SAMD_CLIENT_ID"`
	ClientSecret string `env:"P4SAMD_CLIENT_SECRET"`
	// ProjectIDs restricts the sync to these products. Empty means every active product the
	// service account can read: P4SaMD does not list the archived ones.
	ProjectIDs []string `env:"P4SAMD_PROJECT_IDS" envSeparator:","`
	// TestScope selects the test cases to sync: all, linked or none.
	TestScope   string        `env:"P4SAMD_TEST_SCOPE"   envDefault:"linked"`
	HTTPTimeout time.Duration `env:"P4SAMD_HTTP_TIMEOUT" envDefault:"30s"`
	// MaxConcurrency bounds the requests to P4SaMD in flight.
	MaxConcurrency int `env:"P4SAMD_MAX_CONCURRENCY" envDefault:"4"`
	// WebhookSecret is the signing secret of the P4SaMD webhook, in the whsec_ form. Only ibdm run
	// needs it.
	WebhookSecret string `env:"P4SAMD_WEBHOOK_SECRET"`
	// WebhookPath is the path the webhook is served at.
	WebhookPath string `env:"P4SAMD_WEBHOOK_PATH" envDefault:"/p4samd/webhook"`
	// WebhookDebounce is how long the changes of a product are collected before they are read.
	WebhookDebounce time.Duration `env:"P4SAMD_WEBHOOK_DEBOUNCE" envDefault:"2s"`
}

// loadConfigFromEnv parses the configuration from the environment variables, normalises it and
// validates the result.
func loadConfigFromEnv() (config, error) {
	cfg, err := env.ParseAs[config]()
	if err != nil {
		return config{}, err
	}

	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	cfg.PublicURL = strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/")
	cfg.WebhookSecret = strings.TrimSpace(cfg.WebhookSecret)
	cfg.TestScope = strings.ToLower(strings.TrimSpace(cfg.TestScope))

	if err := cfg.validate(); err != nil {
		return config{}, err
	}

	cfg.ProjectIDs, err = parseProjectIDs(cfg.ProjectIDs)
	if err != nil {
		return config{}, err
	}
	if cfg.PublicURL == "" {
		cfg.PublicURL = cfg.URL
	}

	return cfg, nil
}

// validate checks that the required fields are present and that every field is in its bounds. Its
// errors name the variables, and never carry the value of a credential or of a URL.
func (c config) validate() error {
	missing := make([]string, 0)
	for _, variable := range []struct{ name, value string }{
		{name: "P4SAMD_URL", value: c.URL},
		{name: "P4SAMD_CLIENT_ID", value: c.ClientID},
		{name: "P4SAMD_CLIENT_SECRET", value: c.ClientSecret},
	} {
		if variable.value == "" {
			missing = append(missing, variable.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissingEnvVariable, strings.Join(missing, ", "))
	}

	if err := validateBaseURL("P4SAMD_URL", c.URL); err != nil {
		return err
	}
	if c.PublicURL != "" {
		if err := validateBaseURL("P4SAMD_PUBLIC_URL", c.PublicURL); err != nil {
			return err
		}
	}

	if !slices.Contains(testScopes, c.TestScope) {
		return fmt.Errorf("%w: P4SAMD_TEST_SCOPE must be one of %s, got %q", ErrInvalidEnvVariable, strings.Join(testScopes, ", "), c.TestScope)
	}
	if c.HTTPTimeout <= 0 {
		return fmt.Errorf("%w: P4SAMD_HTTP_TIMEOUT must be positive, got %s", ErrInvalidEnvVariable, c.HTTPTimeout)
	}
	if c.MaxConcurrency < 1 {
		return fmt.Errorf("%w: P4SAMD_MAX_CONCURRENCY must be at least 1, got %d", ErrInvalidEnvVariable, c.MaxConcurrency)
	}
	if c.WebhookSecret != "" {
		if _, err := signingKey(c.WebhookSecret); err != nil {
			return fmt.Errorf("%w: P4SAMD_WEBHOOK_SECRET %w", ErrInvalidEnvVariable, err)
		}
	}
	if c.WebhookDebounce < 0 {
		return fmt.Errorf("%w: P4SAMD_WEBHOOK_DEBOUNCE must not be negative, got %s", ErrInvalidEnvVariable, c.WebhookDebounce)
	}

	return nil
}

// validateBaseURL checks that value is an absolute http(s) URL that paths can be appended to. The
// value is not reported, since a URL can carry a password.
func validateBaseURL(name, value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("%w: %s is not a valid URL", ErrInvalidEnvVariable, name)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%w: %s must be an absolute http or https URL", ErrInvalidEnvVariable, name)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return fmt.Errorf("%w: %s must not include user information, a query or a fragment", ErrInvalidEnvVariable, name)
	}
	return nil
}

// parseProjectIDs returns the distinct ids of values in their canonical form, dropping the empty
// ones.
func parseProjectIDs(values []string) ([]string, error) {
	ids := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}

		id, err := uuid.Parse(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%w: P4SAMD_PROJECT_IDS must list product UUIDs, got %q", ErrInvalidEnvVariable, trimmed)
		}
		if !slices.Contains(ids, id.String()) {
			ids = append(ids, id.String())
		}
	}
	return ids, nil
}
