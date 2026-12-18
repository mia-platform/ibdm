// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Nexus integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultHTTPTimeout is the default timeout of every request to the Nexus REST API.
	DefaultHTTPTimeout = 30 * time.Second
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/nexus/webhook"
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath    = "/source/connection"
	authMethodPath    = connectionPath + "/authMethod"
	urlPath           = connectionPath + "/parameters/url"
	secretsPath       = connectionPath + "/secrets"
	tokenNamePath     = secretsPath + "/token-name"
	tokenPasscodePath = secretsPath + "/token-passcode"
	httpTimeoutPath   = "/source/httpTimeout"
	webhookBlockPath  = "/source/webhook"
	webhookSecretPath = webhookBlockPath + "/secret"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired         = "required"
	msgUnknownMethod    = "must be " + AuthMethodUserToken
	msgInvalidURL       = "not a valid URL"
	msgURLScheme        = "must use the http or https scheme"
	msgURLHost          = "must include a host"
	msgURLUser          = "must not include user information"
	msgURLQuery         = "must not include a query or a fragment"
	msgURLIsAPIRoot     = "must be the root URL of the instance, not of its REST API"
	msgPositiveDuration = "must be a positive duration"
)

// Config is the configuration of the Nexus source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the Nexus instance and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// HTTPTimeout is the timeout of every request to the Nexus REST API.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// SpecificRepository, when set, is the only repository the sync reads; otherwise it reads
	// every repository.
	SpecificRepository string `json:"specificRepository,omitempty"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// WebhookConfig is the configuration of the webhook Nexus calls in run mode.
type WebhookConfig struct {
	// Path is the path the webhook is served on.
	Path string `json:"path"`
	// Secret is the secret Nexus signs every delivery with. When empty, deliveries must not be
	// signed.
	Secret secret.Ref `json:"secret"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		HTTPTimeout: settings.Duration(DefaultHTTPTimeout),
		Webhook:     WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs and that its URL and
// HTTP timeout are usable. The rules are the same in every mode: the webhook secret is optional,
// and deliveries are verified only when it is set. It reads the secrets, so they must be resolved
// first. Every error matches settings.ErrMissingSetting or settings.ErrInvalidSetting and carries
// a settings.FieldError naming the field.
func (c Config) Validate(_ settings.Mode) error {
	var errs []error
	if c.Connection.AuthMethod != AuthMethodUserToken {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	if rawURL := c.Connection.Parameters.URL; rawURL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, urlPath, msgRequired))
	} else if message := urlProblem(rawURL); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, urlPath, message))
	} else if isAPIPath(rawURL) {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, urlPath, msgURLIsAPIRoot))
	}
	if c.Connection.Secrets.TokenName.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, tokenNamePath, msgRequired))
	}
	if c.Connection.Secrets.TokenPasscode.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, tokenPasscodePath, msgRequired))
	}
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	return errors.Join(errs...)
}

// resolve returns the settings the source works with. url is split into its scheme and the host
// of the instance: its host with the port, if any, followed by its context path. The
// configuration must be valid and its secrets resolved.
func (c Config) resolve() sourceSettings {
	var scheme, host string
	if parsed, err := url.Parse(c.Connection.Parameters.URL); err == nil {
		scheme, host = parsed.Scheme, instanceHost(parsed)
	}
	secrets := c.Connection.Secrets

	return sourceSettings{
		API: apiSettings{
			URLSchema:          scheme,
			URLHost:            host,
			TokenName:          secrets.TokenName.Read(),
			TokenPasscode:      secrets.TokenPasscode.Read(),
			HTTPTimeout:        c.HTTPTimeout.Std(),
			SpecificRepository: c.SpecificRepository,
		},
		Webhook: webhookSettings{
			WebhookSecret: c.Webhook.Secret.Read(),
			WebhookPath:   c.Webhook.Path,
		},
	}
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	API     apiSettings
	Webhook webhookSettings
}

// apiSettings are the settings of the client of the Nexus REST API and of the sync.
type apiSettings struct {
	// URLSchema is the scheme of the Nexus instance, such as https.
	URLSchema string
	// URLHost is the host of the Nexus instance, with the port and the context path if any, such
	// as nexus.example.com/nexus. Items carry it to tell apart the components of different
	// instances.
	URLHost            string
	TokenName          string
	TokenPasscode      string
	HTTPTimeout        time.Duration
	SpecificRepository string
}

// webhookSettings are the settings of the webhook served in run mode.
type webhookSettings struct {
	// WebhookSecret is the secret deliveries are signed with; when empty, they must not be signed.
	WebhookSecret string
	WebhookPath   string
	// secretName, when set, is how errors name the webhook secret, the way the configuration was
	// given. When empty, they name the field of the configuration document.
	secretName string
}

// webhookSecretName returns the name errors give to the webhook secret.
func (s webhookSettings) webhookSecretName() string {
	if s.secretName != "" {
		return s.secretName
	}
	return webhookSecretPath
}

// urlProblem returns what is wrong with rawURL as the URL of a Nexus instance, or the empty
// string. The API path is joined to its scheme and the host of the instance, so it must be an
// absolute http or https URL with a host and without user information, query or fragment. Its
// context path, if any, must be clean and need no escaping, so that the client and the items get
// it exactly as written; the scheme and the host of the instance must also make the same URL on
// their own, as the client parses them again.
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

	contextPath := strings.TrimRight(parsed.Path, "/")
	if contextPath != "" && (parsed.EscapedPath() != parsed.Path || path.Clean(contextPath) != contextPath) {
		return msgInvalidURL
	}
	reparsed, err := url.Parse(parsed.Scheme + "://" + instanceHost(parsed))
	if err != nil || reparsed.Host != parsed.Host || reparsed.Path != contextPath {
		return msgInvalidURL
	}
	return ""
}

// isAPIPath reports whether rawURL, a valid URL, points at the REST API rather than at the root of
// the instance: its path, compared case-insensitively, ends in the REST API path or goes below it.
// The REST API path is appended to the root of the instance, so taking one for the other would send
// every request to a path that does not exist.
func isAPIPath(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	contextPath := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	return strings.HasSuffix(contextPath, apiBasePath) || strings.Contains(contextPath, apiBasePath+"/")
}

// instanceHost returns the host of the instance at parsed: its host with the port, if any,
// followed by its path without trailing slashes, the way the NEXUS_URL_HOST variable gives it.
func instanceHost(parsed *url.URL) string {
	return parsed.Host + strings.TrimRight(parsed.Path, "/")
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
