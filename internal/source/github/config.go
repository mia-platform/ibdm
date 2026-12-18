// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the GitHub integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultBaseURL is the web root of github.com, the default of the base-url parameter.
	DefaultBaseURL = "https://github.com"
	// DefaultHTTPTimeout is the default timeout of every request to the REST API.
	DefaultHTTPTimeout = 30 * time.Second
	// DefaultPageSize is the default number of items requested per page.
	DefaultPageSize = githubMaxPageSize
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/github/webhook"

	// githubMaxPageSize is the largest page size: the GitHub REST API returns at most 100 items
	// per page.
	githubMaxPageSize = 100

	// defaultAPIURL is the root of the REST API of github.com.
	defaultAPIURL = "https://api.github.com"
	// enterpriseAPIPath is the path of the REST API under the web root of a GitHub Enterprise
	// Server.
	enterpriseAPIPath = "/api/v3"
	// defaultAPIHost is the host of the REST API of github.com.
	defaultAPIHost = "api.github.com"
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath    = "/source/connection"
	authMethodPath    = connectionPath + "/authMethod"
	baseURLPath       = connectionPath + "/parameters/base-url"
	apiURLPath        = connectionPath + "/parameters/api-url"
	tokenPath         = connectionPath + "/secrets/token"
	organizationPath  = "/source/organization"
	httpTimeoutPath   = "/source/httpTimeout"
	pageSizePath      = "/source/pageSize"
	webhookPath       = "/source/webhook"
	webhookSecretPath = webhookPath + "/secret"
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
	msgBaseURLIsAPIRoot = "must be the web root, not the API root; set api-url for the API root"
	msgPositiveDuration = "must be a positive duration"
	msgPageSize         = "must be between 1 and 100"
)

// Config is the configuration of the GitHub source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the GitHub instance and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// Organization is the organization whose repositories are read.
	Organization string `json:"organization,omitempty"`
	// HTTPTimeout is the timeout of every request to the REST API.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// PageSize is the number of items requested per page, between 1 and 100.
	PageSize int `json:"pageSize"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// WebhookConfig is the configuration of the webhook GitHub calls in run mode.
type WebhookConfig struct {
	// Path is the path the webhook is served on.
	Path string `json:"path"`
	// Secret is the secret of the webhook, which signs every delivery. Required in run mode.
	Secret secret.Ref `json:"secret"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		Connection: Connection{
			Parameters: ConnectionParameters{BaseURL: DefaultBaseURL},
		},
		HTTPTimeout: settings.Duration(DefaultHTTPTimeout),
		PageSize:    DefaultPageSize,
		Webhook:     WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// URLs, HTTP timeout and page size are usable. The webhook secret is required in run mode only;
// the other rules apply in every mode. It reads the secrets, so they must be resolved first.
// Every error matches settings.ErrMissingSetting or settings.ErrInvalidSetting and carries a
// settings.FieldError naming the field.
func (c Config) Validate(mode settings.Mode) error {
	var errs []error
	if c.Connection.AuthMethod != AuthMethodPAT {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	errs = append(errs, c.validateURLs()...)
	if c.Connection.Secrets.Token.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, tokenPath, msgRequired))
	}
	if c.Organization == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, organizationPath, msgRequired))
	}
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	if c.PageSize < 1 || c.PageSize > githubMaxPageSize {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, pageSizePath, msgPageSize))
	}
	if mode == settings.ModeRun && c.Webhook.Secret.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredInRun))
	}
	return errors.Join(errs...)
}

// validateURLs checks base-url and api-url. base-url is needed only when api-url is not set.
func (c Config) validateURLs() []error {
	var errs []error
	parameters := c.Connection.Parameters
	if parameters.BaseURL == "" && parameters.APIURL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, baseURLPath, msgRequired))
	}
	if parameters.BaseURL != "" {
		if message := urlProblem(parameters.BaseURL); message != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, baseURLPath, message))
		} else if isAPIRoot(parameters.BaseURL) {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, baseURLPath, msgBaseURLIsAPIRoot))
		}
	}
	if parameters.APIURL != "" {
		if message := urlProblem(parameters.APIURL); message != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, apiURLPath, message))
		}
	}
	return errs
}

// resolve returns the settings the source works with. The configuration must be valid and its
// secrets resolved.
func (c Config) resolve() sourceSettings {
	return sourceSettings{
		URL:           apiRoot(c.Connection.Parameters),
		Token:         c.Connection.Secrets.Token.Read(),
		Org:           c.Organization,
		HTTPTimeout:   c.HTTPTimeout.Std(),
		PageSize:      c.PageSize,
		WebhookSecret: c.Webhook.Secret.Read(),
		WebhookPath:   c.Webhook.Path,
	}
}

// apiRoot returns the root of the REST API, without trailing slash: api-url when it is set,
// otherwise https://api.github.com for github.com and the /api/v3 path under base-url for a
// GitHub Enterprise Server.
func apiRoot(parameters ConnectionParameters) string {
	if parameters.APIURL != "" {
		return strings.TrimRight(parameters.APIURL, "/")
	}
	baseURL := strings.TrimRight(parameters.BaseURL, "/")
	if strings.EqualFold(baseURL, DefaultBaseURL) {
		return defaultAPIURL
	}
	return baseURL + enterpriseAPIPath
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	// URL is the root of the REST API, the prefix of every request path.
	URL           string
	Token         string
	Org           string
	HTTPTimeout   time.Duration
	PageSize      int
	WebhookSecret string
	WebhookPath   string
	// missingWebhookSecret, when set, is the error GetWebhook returns when WebhookSecret is empty,
	// naming the setting the way the configuration was given. When nil, the error names the field
	// of the configuration document.
	missingWebhookSecret error
}

// webhookSecretError returns the error GetWebhook returns when WebhookSecret is empty.
func (s sourceSettings) webhookSecretError() error {
	if s.missingWebhookSecret != nil {
		return s.missingWebhookSecret
	}
	return fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredInRun)
}

// urlProblem returns what is wrong with rawURL as a GitHub URL, or the empty string. Request
// paths are appended to it, so it must be an absolute http or https URL with a host, without user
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

// isAPIRoot reports whether rawURL, a valid URL, is a root of the REST API rather than a web root:
// its host is the API host of github.com, or its path ends in the API path of a GitHub Enterprise
// Server. The API root is derived from base-url, so taking one for the other would send every
// request to a path that does not exist.
func isAPIRoot(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if strings.EqualFold(parsed.Hostname(), defaultAPIHost) {
		return true
	}
	path := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	return strings.HasSuffix(path, enterpriseAPIPath)
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
