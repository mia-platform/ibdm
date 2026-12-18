// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Sysdig integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultHTTPTimeout is the default timeout of every request to Sysdig Secure.
	DefaultHTTPTimeout = 30 * time.Second
	// DefaultPageSize is the default number of items requested per SysQL query page.
	DefaultPageSize = sysdigMaxPageSize
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/sysdig/webhook"

	// sysdigMaxPageSize is the largest number of items requested per SysQL query page.
	sysdigMaxPageSize = 1000
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath       = "/source/connection"
	authMethodPath       = connectionPath + "/authMethod"
	urlPath              = connectionPath + "/parameters/url"
	vulnerabilityURLPath = connectionPath + "/parameters/vulnerability-url"
	apiTokenPath         = connectionPath + "/secrets/api-token"
	httpTimeoutPath      = "/source/httpTimeout"
	pageSizePath         = "/source/pageSize"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired         = "required"
	msgUnknownMethod    = "must be " + AuthMethodAPIToken
	msgInvalidURL       = "not a valid URL"
	msgURLScheme        = "must use the http or https scheme"
	msgURLHost          = "must include a host"
	msgURLUser          = "must not include user information"
	msgURLQuery         = "must not include a query or a fragment"
	msgPositiveDuration = "must be a positive duration"
	msgPageSize         = "must be between 1 and 1000"
)

// Config is the configuration of the Sysdig source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the Sysdig Secure instance and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// HTTPTimeout is the timeout of every request to Sysdig Secure.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// PageSize is the number of items requested per SysQL query page, between 1 and 1000.
	PageSize int `json:"pageSize"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// WebhookConfig is the configuration of the webhook Sysdig calls in run mode.
type WebhookConfig struct {
	// Path is the path the webhook is served on.
	Path string `json:"path"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		HTTPTimeout: settings.Duration(DefaultHTTPTimeout),
		PageSize:    DefaultPageSize,
		Webhook:     WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs and that its URLs,
// HTTP timeout and page size are usable. The rules are the same in every mode: the Vulnerability
// API used in run mode falls back to url and api-token, which are always required. It reads the
// secrets, so they must be resolved first. Every error matches settings.ErrMissingSetting or
// settings.ErrInvalidSetting and carries a settings.FieldError naming the field.
func (c Config) Validate(_ settings.Mode) error {
	var errs []error
	if c.Connection.AuthMethod != AuthMethodAPIToken {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	parameters := c.Connection.Parameters
	if parameters.URL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, urlPath, msgRequired))
	} else if message := urlProblem(parameters.URL); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, urlPath, message))
	}
	if parameters.VulnerabilityURL != "" {
		if message := urlProblem(parameters.VulnerabilityURL); message != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, vulnerabilityURLPath, message))
		}
	}
	if c.Connection.Secrets.APIToken.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, apiTokenPath, msgRequired))
	}
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	if c.PageSize < 1 || c.PageSize > sysdigMaxPageSize {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, pageSizePath, msgPageSize))
	}
	return errors.Join(errs...)
}

// resolve returns the settings the source works with. The Vulnerability API is called on
// vulnerability-url with vulnerability-token, each falling back to url and api-token when empty.
// URLs are used as they are. The configuration must be valid and its secrets resolved.
func (c Config) resolve() sourceSettings {
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	vulnerabilityURL := parameters.VulnerabilityURL
	if vulnerabilityURL == "" {
		vulnerabilityURL = parameters.URL
	}
	vulnerabilityToken := secrets.VulnerabilityToken.Read()
	if vulnerabilityToken == "" {
		vulnerabilityToken = secrets.APIToken.Read()
	}

	return sourceSettings{
		API: apiSettings{
			URL:         parameters.URL,
			APIToken:    secrets.APIToken.Read(),
			HTTPTimeout: c.HTTPTimeout.Std(),
			PageSize:    c.PageSize,
		},
		Webhook: webhookSettings{
			WebhookPath:        c.Webhook.Path,
			VulnerabilityURL:   vulnerabilityURL,
			VulnerabilityToken: vulnerabilityToken,
		},
	}
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	API     apiSettings
	Webhook webhookSettings
}

// apiSettings are the settings of the client of the SysQL API.
type apiSettings struct {
	// URL is the prefix of the SysQL API path.
	URL         string
	APIToken    string
	HTTPTimeout time.Duration
	PageSize    int
}

// webhookSettings are the settings of the webhook served in run mode and of the Vulnerability
// API it calls.
type webhookSettings struct {
	WebhookPath string
	// VulnerabilityURL is the prefix of the Vulnerability API path.
	VulnerabilityURL   string
	VulnerabilityToken string
	// missingVulnerabilityURL and missingVulnerabilityToken, when set, are the errors GetWebhook
	// returns when VulnerabilityURL or VulnerabilityToken is empty, naming the setting the way the
	// configuration was given. When nil, the errors name the field of the configuration document
	// the value falls back to.
	missingVulnerabilityURL   error
	missingVulnerabilityToken error
}

// check returns an error if the Vulnerability API the webhook calls is not configured.
func (s webhookSettings) check() error {
	if s.VulnerabilityURL == "" {
		if s.missingVulnerabilityURL != nil {
			return s.missingVulnerabilityURL
		}
		return fieldError(settings.ErrMissingSetting, urlPath, msgRequired)
	}
	if s.VulnerabilityToken == "" {
		if s.missingVulnerabilityToken != nil {
			return s.missingVulnerabilityToken
		}
		return fieldError(settings.ErrMissingSetting, apiTokenPath, msgRequired)
	}
	return nil
}

// urlProblem returns what is wrong with rawURL as a Sysdig URL, or the empty string. API paths
// are appended to it, so it must be an absolute http or https URL with a host, without user
// information, query or fragment.
func urlProblem(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	switch {
	case err != nil:
		return msgInvalidURL
	case parsed.Scheme != "http" && parsed.Scheme != "https":
		return msgURLScheme
	case parsed.Host == "":
		return msgURLHost
	case parsed.User != nil:
		return msgURLUser
	case parsed.RawQuery != "" || parsed.Fragment != "":
		return msgURLQuery
	}
	return ""
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
