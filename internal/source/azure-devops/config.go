// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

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
// document that selects the Azure DevOps integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultHTTPTimeout is the default timeout of every request to the REST API.
	DefaultHTTPTimeout = 30 * time.Second
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/azure-devops/webhook"
)

const (
	// cloudHost is the host of Azure DevOps Services, whose organization URLs are
	// https://dev.azure.com/{organization}.
	cloudHost = "dev.azure.com"
	// apisSegment is the path segment the REST API starts at, below the organization.
	apisSegment = "_apis"
)

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath      = "/source/connection"
	authMethodPath      = connectionPath + "/authMethod"
	organizationURLPath = connectionPath + "/parameters/organization-url"
	personalTokenPath   = connectionPath + "/secrets/personal-token"
	httpTimeoutPath     = "/source/httpTimeout"
	webhookBlockPath    = "/source/webhook"
	webhookPasswordPath = webhookBlockPath + "/password"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequiredInSync         = "required in sync mode"
	msgPasswordRequiredInRun  = "required in run mode when user is set"
	msgUnknownMethod          = "must be " + AuthMethodPAT
	msgInvalidURL             = "not a valid URL"
	msgURLScheme              = "must use the http or https scheme"
	msgURLHost                = "must include a host"
	msgURLUser                = "must not include user information"
	msgURLQuery               = "must not include a query or a fragment"
	msgURLIsAPIPath           = "must be the URL of the organization, not of its REST API"
	msgURLWithoutOrganization = "must include the organization"
	msgPositiveDuration       = "must be a positive duration"
)

// Config is the configuration of the Azure DevOps source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the Azure DevOps organization and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// HTTPTimeout is the timeout of every request to the REST API.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// WebhookConfig is the configuration of the webhook the Azure DevOps service hooks call in run
// mode. When neither User nor Password is set, deliveries are accepted without authentication;
// otherwise every delivery must carry them with HTTP basic authentication.
type WebhookConfig struct {
	// Path is the path the webhook is served on.
	Path string `json:"path"`
	// User is the user name of the basic authentication of the deliveries. When set, Password is
	// required in run mode.
	User string `json:"user,omitempty"`
	// Password is the password of the basic authentication of the deliveries. Set alone, the
	// deliveries must carry it with an empty user name.
	Password secret.Ref `json:"password"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		HTTPTimeout: settings.Duration(DefaultHTTPTimeout),
		Webhook:     WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// organization URL and HTTP timeout are usable. The organization URL and the personal access
// token are required in sync mode only, and the webhook password, when the webhook user is set,
// in run mode only; the other rules apply in every mode. It reads the secrets, so they must be
// resolved first. Every error matches settings.ErrMissingSetting or settings.ErrInvalidSetting and
// carries a settings.FieldError naming the field.
func (c Config) Validate(mode settings.Mode) error {
	var errs []error
	if c.Connection.AuthMethod != AuthMethodPAT {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	organizationURL := c.Connection.Parameters.OrganizationURL
	if organizationURL != "" {
		if message := organizationURLProblem(organizationURL); message != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, organizationURLPath, message))
		}
	}
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}

	switch mode {
	case settings.ModeSync:
		if organizationURL == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, organizationURLPath, msgRequiredInSync))
		}
		if c.Connection.Secrets.PersonalToken.Read() == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, personalTokenPath, msgRequiredInSync))
		}
	case settings.ModeRun:
		if c.Webhook.User != "" && c.Webhook.Password.Read() == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, webhookPasswordPath, msgPasswordRequiredInRun))
		}
	}
	return errors.Join(errs...)
}

// resolve returns the settings the source works with. The organization URL is used as written:
// the request paths are appended to it with their own slash. The configuration must be valid and
// its secrets resolved.
func (c Config) resolve() sourceSettings {
	return sourceSettings{
		API: apiSettings{
			OrganizationURL: c.Connection.Parameters.OrganizationURL,
			PersonalToken:   c.Connection.Secrets.PersonalToken.Read(),
			HTTPTimeout:     c.HTTPTimeout.Std(),
		},
		Webhook: webhookSettings{
			WebhookPath:     c.Webhook.Path,
			WebhookUser:     c.Webhook.User,
			WebhookPassword: c.Webhook.Password.Read(),
		},
	}
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	API     apiSettings
	Webhook webhookSettings
}

// apiSettings are the settings of the client of the REST API, used by a sync.
type apiSettings struct {
	// OrganizationURL is the URL the request paths are appended to.
	OrganizationURL string
	PersonalToken   string
	// HTTPTimeout is the timeout of every request; zero means no timeout.
	HTTPTimeout time.Duration
	// missingOrganizationURL and missingPersonalToken, when set, are the errors a sync returns when
	// OrganizationURL or PersonalToken is empty, naming the setting the way the configuration was
	// given. When nil, the errors name the fields of the configuration document.
	missingOrganizationURL error
	missingPersonalToken   error
}

// syncError returns the error a sync returns before any request when a setting it needs is
// empty, or nil. The organization URL is checked before the personal access token.
func (s apiSettings) syncError() error {
	switch {
	case s.OrganizationURL == "":
		if s.missingOrganizationURL != nil {
			return s.missingOrganizationURL
		}
		return fieldError(settings.ErrMissingSetting, organizationURLPath, msgRequiredInSync)
	case s.PersonalToken == "":
		if s.missingPersonalToken != nil {
			return s.missingPersonalToken
		}
		return fieldError(settings.ErrMissingSetting, personalTokenPath, msgRequiredInSync)
	default:
		return nil
	}
}

// client returns a client of the REST API built from the settings.
func (s apiSettings) client() (*client, error) {
	return newClient(s.OrganizationURL, s.PersonalToken, s.HTTPTimeout)
}

// webhookSettings are the settings of the webhook served in run mode.
type webhookSettings struct {
	WebhookPath     string
	WebhookUser     string
	WebhookPassword string
	// missingPassword, when set, is the error GetWebhook returns when WebhookUser is set and
	// WebhookPassword is empty, naming the settings the way the configuration was given. When nil,
	// the error names the field of the configuration document.
	missingPassword error
}

// webhookError returns the error GetWebhook returns when the webhook user is set without a
// password, or nil.
func (s webhookSettings) webhookError() error {
	if s.WebhookUser == "" || s.WebhookPassword != "" {
		return nil
	}
	if s.missingPassword != nil {
		return s.missingPassword
	}
	return fieldError(settings.ErrMissingSetting, webhookPasswordPath, msgPasswordRequiredInRun)
}

// organizationURLProblem returns what is wrong with rawURL as the URL of an organization, or the
// empty string. Request paths starting at /_apis are appended to it, so it must be an absolute
// http or https URL with a host, without user information, query or fragment, and its path must
// not already reach the REST API. On Azure DevOps Services its path must name the organization.
func organizationURLProblem(rawURL string) string {
	if message := urlProblem(rawURL); message != "" {
		return message
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return msgInvalidURL
	}
	segments := 0
	for segment := range strings.SplitSeq(parsed.Path, "/") {
		if segment == "" {
			continue
		}
		if strings.EqualFold(segment, apisSegment) {
			return msgURLIsAPIPath
		}
		segments++
	}
	if strings.EqualFold(parsed.Hostname(), cloudHost) && segments == 0 {
		return msgURLWithoutOrganization
	}
	return ""
}

// urlProblem returns what is wrong with rawURL as an absolute http or https URL with a host,
// without user information, query or fragment, or the empty string.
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
