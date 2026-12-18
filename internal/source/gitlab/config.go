// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the GitLab integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultBaseURL is the URL of gitlab.com, the default of the base-url parameter.
	DefaultBaseURL = "https://gitlab.com"
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/gitlab/webhook"
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath   = "/source/connection"
	authMethodPath   = connectionPath + "/authMethod"
	baseURLPath      = connectionPath + "/parameters/base-url"
	tokenPath        = connectionPath + "/secrets/token"
	webhookBlockPath = "/source/webhook"
	webhookRoutePath = webhookBlockPath + "/path"
	webhookTokenPath = webhookBlockPath + "/token"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired         = "required"
	msgRequiredInRun    = "required in run mode"
	msgUnknownMethod    = "must be " + AuthMethodPAT
	msgInvalidURL       = "not a valid URL"
	msgURLScheme        = "must use the http or https scheme"
	msgURLHost          = "must include a host"
	msgURLUser          = "must not include user information"
	msgURLQuery         = "must not include a query or a fragment"
	msgWebhookRoutePath = "must start with /"
)

// Config is the configuration of the GitLab source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the GitLab instance and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// WebhookConfig is the configuration of the webhook GitLab calls in run mode.
type WebhookConfig struct {
	// Path is the path the webhook is served on. It starts with a slash.
	Path string `json:"path"`
	// Token is the secret token of the webhook, which GitLab sends with every delivery. Required
	// in run mode.
	Token secret.Ref `json:"token"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		Connection: Connection{
			Parameters: ConnectionParameters{BaseURL: DefaultBaseURL},
		},
		Webhook: WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// URL and webhook path are usable. The webhook token is required in run mode only; the other rules
// apply in every mode. It reads the secrets, so they must be resolved first. Every error matches
// settings.ErrMissingSetting or settings.ErrInvalidSetting and carries a settings.FieldError naming
// the field.
func (c Config) Validate(mode settings.Mode) error {
	var errs []error
	if c.Connection.AuthMethod != AuthMethodPAT {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	if baseURL := c.Connection.Parameters.BaseURL; baseURL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, baseURLPath, msgRequired))
	} else if message := urlProblem(baseURL); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, baseURLPath, message))
	}
	if c.Connection.Secrets.Token.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, tokenPath, msgRequired))
	}
	if !strings.HasPrefix(c.Webhook.Path, "/") {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, webhookRoutePath, msgWebhookRoutePath))
	}
	if mode == settings.ModeRun && c.Webhook.Token.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, webhookTokenPath, msgRequiredInRun))
	}
	return errors.Join(errs...)
}

// resolve returns the settings the source works with. The configuration must be valid and its
// secrets resolved.
func (c Config) resolve() sourceSettings {
	return sourceSettings{
		API: apiSettings{
			Token:   c.Connection.Secrets.Token.Read(),
			BaseURL: c.Connection.Parameters.BaseURL,
		},
		Webhook: webhookSettings{
			WebhookPath:  c.Webhook.Path,
			WebhookToken: c.Webhook.Token.Read(),
		},
	}
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	API     apiSettings
	Webhook webhookSettings
}

// apiSettings are the settings of the client of the GitLab REST API.
type apiSettings struct {
	Token string
	// BaseURL is the URL of the GitLab instance. Requests keep its scheme, host and user
	// information and replace its path and query with the ones of the API call.
	BaseURL string
}

// webhookSettings are the settings of the webhook served in run mode.
type webhookSettings struct {
	WebhookPath  string
	WebhookToken string
	// missingWebhookToken, when set, is the error GetWebhook returns when WebhookToken is empty,
	// naming the setting the way the configuration was given. When nil, the error names the field
	// of the configuration document.
	missingWebhookToken error
}

// webhookTokenError returns the error GetWebhook returns when WebhookToken is empty. It always
// matches ErrWebhookTokenMissing.
func (s webhookSettings) webhookTokenError() error {
	if s.missingWebhookToken != nil {
		return s.missingWebhookToken
	}
	return fmt.Errorf("%w: %w", ErrWebhookTokenMissing, fieldError(settings.ErrMissingSetting, webhookTokenPath, msgRequiredInRun))
}

// urlProblem returns what is wrong with rawURL as a GitLab URL, or the empty string. API paths are
// set on it, so it must be an absolute http or https URL with a host, without user information,
// query or fragment.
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
