// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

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
// document that selects the Bitbucket integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultAPIURL is the root of the REST API of Bitbucket Cloud, the default of the api-url
	// parameter.
	DefaultAPIURL = "https://api.bitbucket.org"
	// DefaultHTTPTimeout is the default timeout of every request to the REST API.
	DefaultHTTPTimeout = 30 * time.Second
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/bitbucket/webhook"
)

// apiVersionPath is the path of the version of the REST API that request paths start with.
const apiVersionPath = "/2.0"

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath    = "/source/connection"
	authMethodPath    = connectionPath + "/authMethod"
	apiURLPath        = connectionPath + "/parameters/api-url"
	usernamePath      = connectionPath + "/parameters/username"
	accessTokenPath   = connectionPath + "/secrets/access-token"
	apiTokenPath      = connectionPath + "/secrets/api-token"
	httpTimeoutPath   = "/source/httpTimeout"
	webhookBlockPath  = "/source/webhook"
	webhookSecretPath = webhookBlockPath + "/secret"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired         = "required"
	msgRequiredInRun    = "required in run mode"
	msgNotAllowed       = "not allowed"
	msgUnknownMethod    = "must be one of " + AuthMethodAccessToken + " or " + AuthMethodAPIToken
	msgInvalidURL       = "not a valid URL"
	msgURLScheme        = "must use the http or https scheme"
	msgURLHost          = "must include a host"
	msgURLUser          = "must not include user information"
	msgURLQuery         = "must not include a query or a fragment"
	msgURLIsVersionRoot = "must be the root URL of the REST API, without its version path"
	msgPositiveDuration = "must be a positive duration"
)

// Config is the configuration of the Bitbucket source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the Bitbucket REST API and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// Workspace is the slug of the only workspace a sync reads. When empty, a sync reads every
	// workspace the credentials can list.
	Workspace string `json:"workspace,omitempty"`
	// HTTPTimeout is the timeout of every request to the REST API.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// WebhookConfig is the configuration of the webhook Bitbucket calls in run mode.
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
			Parameters: ConnectionParameters{APIURL: DefaultAPIURL},
		},
		HTTPTimeout: settings.Duration(DefaultHTTPTimeout),
		Webhook:     WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// API URL and HTTP timeout are usable. The parameters and secrets of the connection are checked
// for its authentication method only, and those of the other method are rejected. The webhook
// secret is required in run mode only; the other rules apply in every mode. It reads the secrets,
// so they must be resolved first. Every error matches settings.ErrMissingSetting or
// settings.ErrInvalidSetting and carries a settings.FieldError naming the field.
func (c Config) Validate(mode settings.Mode) error {
	errs := c.validateConnection()
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	if mode == settings.ModeRun && c.Webhook.Secret.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredInRun))
	}
	return errors.Join(errs...)
}

// validateConnection checks the authentication method, the API URL, and the parameters and
// secrets of the method.
func (c Config) validateConnection() []error {
	var errs []error
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	switch c.Connection.AuthMethod {
	case AuthMethodAccessToken:
		if parameters.Username != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, usernamePath, msgNotAllowed))
		}
		if secrets.AccessToken.Read() == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, accessTokenPath, msgRequired))
		}
		if !secrets.APIToken.IsZero() {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, apiTokenPath, msgNotAllowed))
		}
	case AuthMethodAPIToken:
		if parameters.Username == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, usernamePath, msgRequired))
		}
		if !secrets.AccessToken.IsZero() {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, accessTokenPath, msgNotAllowed))
		}
		if secrets.APIToken.Read() == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, apiTokenPath, msgRequired))
		}
	default:
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}

	if parameters.APIURL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, apiURLPath, msgRequired))
	} else if message := urlProblem(parameters.APIURL); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, apiURLPath, message))
	} else if isVersionPath(parameters.APIURL) {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, apiURLPath, msgURLIsVersionRoot))
	}
	return errs
}

// resolve returns the settings the source works with: the API URL without trailing slashes and
// the credentials of the authentication method only. The configuration must be valid and its
// secrets resolved.
func (c Config) resolve() sourceSettings {
	api := apiSettings{
		URL:         strings.TrimRight(c.Connection.Parameters.APIURL, "/"),
		HTTPTimeout: c.HTTPTimeout.Std(),
		Workspace:   c.Workspace,
	}
	switch c.Connection.AuthMethod {
	case AuthMethodAccessToken:
		api.AccessToken = c.Connection.Secrets.AccessToken.Read()
	case AuthMethodAPIToken:
		api.APIUsername = c.Connection.Parameters.Username
		api.APIToken = c.Connection.Secrets.APIToken.Read()
	}

	return sourceSettings{
		API: api,
		Webhook: webhookSettings{
			WebhookPath:   c.Webhook.Path,
			WebhookSecret: c.Webhook.Secret.Read(),
		},
	}
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	API     apiSettings
	Webhook webhookSettings
}

// apiSettings are the settings of the client of the REST API and of the sync.
type apiSettings struct {
	// URL is the root of the REST API, the prefix of every request path.
	URL string
	// AccessToken, when set, is sent as a bearer token; otherwise APIUsername and APIToken are sent
	// with basic authentication.
	AccessToken string
	APIUsername string
	APIToken    string
	HTTPTimeout time.Duration
	// Workspace is the only workspace a sync reads; empty means every workspace the credentials can
	// list.
	Workspace string
}

// webhookSettings are the settings of the webhook served in run mode.
type webhookSettings struct {
	WebhookPath   string
	WebhookSecret string
	// missingSecret, when set, is the error GetWebhook returns when WebhookSecret is empty, naming
	// the setting the way the configuration was given. When nil, the error names the field of the
	// configuration document.
	missingSecret error
}

// missingSecretError returns the error GetWebhook returns when WebhookSecret is empty.
func (s webhookSettings) missingSecretError() error {
	if s.missingSecret != nil {
		return s.missingSecret
	}
	return fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredInRun)
}

// urlProblem returns what is wrong with rawURL as the root of the Bitbucket REST API, or the
// empty string. Request paths are appended to it, so it must be an absolute http or https URL
// with a host, without user information, query or fragment. A path, such as the one of a proxy,
// is kept.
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

// isVersionPath reports whether rawURL, a valid URL, points at the version of the REST API rather
// than at its root: its path, without trailing slashes, is the version path, ends in it or goes
// below it. Every request path starts with the version path, so a URL that already holds it would
// send every request to a path that does not exist.
func isVersionPath(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	apiPath := strings.TrimRight(parsed.Path, "/")
	return strings.HasSuffix(apiPath, apiVersionPath) || strings.Contains(apiPath, apiVersionPath+"/")
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
