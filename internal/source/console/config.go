// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/console/service"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Console integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultHTTPTimeout is the default timeout of every request to the Console API and to its
	// token endpoint.
	DefaultHTTPTimeout = 30 * time.Second
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/console/webhook"
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath    = "/source/connection"
	authMethodPath    = connectionPath + "/authMethod"
	endpointPath      = connectionPath + "/parameters/endpoint"
	authEndpointPath  = connectionPath + "/parameters/auth-endpoint"
	clientIDPath      = connectionPath + "/parameters/client-id"
	clientSecretPath  = connectionPath + "/secrets/client-secret"
	httpTimeoutPath   = "/source/httpTimeout"
	webhookBlockPath  = "/source/webhook"
	webhookRoutePath  = webhookBlockPath + "/path"
	webhookSecretPath = webhookBlockPath + "/secret"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired         = "required"
	msgRequiredInRun    = "required in run mode"
	msgNotAllowed       = "not allowed"
	msgUnknownMethod    = "must be one of " + AuthMethodClientCredentials + " or " + AuthMethodNone
	msgInvalidURL       = "not a valid URL"
	msgURLScheme        = "must use the http or https scheme"
	msgURLHost          = "must include a host"
	msgURLUser          = "must not include user information"
	msgURLQuery         = "must not include a query or a fragment"
	msgWebhookRoutePath = "must start with /"
	msgEndpointAPIPath  = "must be the URL of the Console API, not of one of its paths"
	msgPositiveDuration = "must be a positive duration"
)

// apiPathSegments are the first segments of the paths the Console API client appends to the
// endpoint: the groups of its requests and the path of the token endpoint.
var apiPathSegments = []string{"/backend", "/user", "/tenants", "/m2m"}

// Config is the configuration of the Console source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the Console API and the credentials ibdm reads it with. A sync reads the
	// Console through it, and so does the webhook, to complete the configuration events.
	Connection Connection `json:"connection"`
	// HTTPTimeout is the timeout of every request to the Console API and to its token endpoint.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// WebhookConfig is the configuration of the webhook the Console calls in run mode.
type WebhookConfig struct {
	// Path is the path the webhook is served on. It starts with a slash.
	Path string `json:"path"`
	// Secret is the secret of the webhook, which signs every delivery. Required in run mode.
	Secret secret.Ref `json:"secret"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		HTTPTimeout: settings.Duration(DefaultHTTPTimeout),
		Webhook:     WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// URLs, HTTP timeout and webhook path are usable. The parameters and secrets of the connection are
// checked for its authentication method only, and those of the other method are rejected. The
// webhook secret is required in run mode only; the other rules apply in every mode, as the webhook
// calls the Console API too. It reads the secrets, so they must be resolved first. Every error
// matches settings.ErrMissingSetting or settings.ErrInvalidSetting and carries a
// settings.FieldError naming the field.
func (c Config) Validate(mode settings.Mode) error {
	errs := c.validateConnection()
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	if !strings.HasPrefix(c.Webhook.Path, "/") {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, webhookRoutePath, msgWebhookRoutePath))
	}
	if mode == settings.ModeRun && c.Webhook.Secret.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredInRun))
	}
	return errors.Join(errs...)
}

// validateConnection checks the authentication method, the URLs, and the parameters and secrets of
// the method.
func (c Config) validateConnection() []error {
	var errs []error
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	switch c.Connection.AuthMethod {
	case AuthMethodClientCredentials:
		if parameters.ClientID == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, clientIDPath, msgRequired))
		}
		if secrets.ClientSecret.Read() == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, clientSecretPath, msgRequired))
		}
	case AuthMethodNone:
		if parameters.ClientID != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, clientIDPath, msgNotAllowed))
		}
		if !secrets.ClientSecret.IsZero() {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, clientSecretPath, msgNotAllowed))
		}
	default:
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}

	if parameters.Endpoint == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, endpointPath, msgRequired))
	} else if message := urlProblem(parameters.Endpoint); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, endpointPath, message))
	} else if isAPIPath(parameters.Endpoint) {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, endpointPath, msgEndpointAPIPath))
	}
	if parameters.AuthEndpoint != "" {
		if message := urlProblem(parameters.AuthEndpoint); message != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, authEndpointPath, message))
		}
	}
	return errs
}

// resolve returns the settings the source works with: the endpoint without trailing slashes, the
// token endpoint, by default the /m2m/oauth/token path below the endpoint, the client credentials
// of AuthMethodClientCredentials only, and the HTTP timeout. The configuration must be valid and
// its secrets resolved.
func (c Config) resolve() sourceSettings {
	parameters := c.Connection.Parameters
	endpoint := strings.TrimRight(parameters.Endpoint, "/")
	api := service.Settings{
		Endpoint:     endpoint,
		AuthEndpoint: parameters.AuthEndpoint,
		HTTPTimeout:  c.HTTPTimeout.Std(),
	}
	if api.AuthEndpoint == "" {
		api.AuthEndpoint = service.DefaultAuthEndpoint(endpoint)
	}
	if c.Connection.AuthMethod == AuthMethodClientCredentials {
		api.ClientID = parameters.ClientID
		api.ClientSecret = c.Connection.Secrets.ClientSecret.Read()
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
	API     service.Settings
	Webhook webhookSettings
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

// missingSecretError returns the error GetWebhook returns when WebhookSecret is empty. It always
// matches ErrWebhookSecretMissing.
func (s webhookSettings) missingSecretError() error {
	if s.missingSecret != nil {
		return s.missingSecret
	}
	return fmt.Errorf("%w: %w", ErrWebhookSecretMissing, fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredInRun))
}

// urlProblem returns what is wrong with rawURL as the URL of the Console API or of its token
// endpoint, or the empty string. Request paths are appended to the URL of the API, so it must be
// an absolute http or https URL with a host, without user information, query or fragment.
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

// isAPIPath reports whether rawURL, a valid URL, points below the root of the Console API rather
// than at it: its path, without trailing slashes and compared case-insensitively, ends in one of
// the segments the client appends to the endpoint or goes below one. Only whole segments match, so
// a custom prefix of the API is accepted. Request paths are appended to the endpoint, so taking one
// of them for the endpoint would send every request to a path that does not exist.
func isAPIPath(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	endpointPath := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	for _, segment := range apiPathSegments {
		if strings.HasSuffix(endpointPath, segment) || strings.Contains(endpointPath, segment+"/") {
			return true
		}
	}
	return false
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
