// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jenkins

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Jenkins integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

// DefaultHTTPTimeout is the default timeout of every request to the controller.
const DefaultHTTPTimeout = 30 * time.Second

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath  = "/source/connection"
	authMethodPath  = connectionPath + "/authMethod"
	urlPath         = connectionPath + "/parameters/url"
	usernamePath    = connectionPath + "/parameters/username"
	apiTokenPath    = connectionPath + "/secrets/api-token"
	httpTimeoutPath = "/source/httpTimeout"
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
)

// Config is the configuration of the Jenkins source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the controller and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// HTTPTimeout is the timeout of every request to the controller.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		HTTPTimeout: settings.Duration(DefaultHTTPTimeout),
	}
}

// Validate checks that the configuration has every field the source needs and that the controller
// URL and the HTTP timeout are usable. The source only syncs, so its rules are the same in every
// mode. It reads the secrets, so they must be resolved first. Every error matches
// settings.ErrMissingSetting or settings.ErrInvalidSetting and carries a settings.FieldError naming
// the field.
func (c Config) Validate(_ settings.Mode) error {
	var errs []error
	if c.Connection.AuthMethod != AuthMethodAPIToken {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	if c.Connection.Parameters.URL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, urlPath, msgRequired))
	} else if message := urlProblem(c.Connection.Parameters.URL); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, urlPath, message))
	}
	if c.Connection.Parameters.Username == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, usernamePath, msgRequired))
	}
	if c.Connection.Secrets.APIToken.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, apiTokenPath, msgRequired))
	}
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	return errors.Join(errs...)
}

// resolve returns the settings the source works with. The configuration must be valid and its
// secrets resolved.
func (c Config) resolve() sourceSettings {
	return sourceSettings{
		URL:         strings.TrimRight(c.Connection.Parameters.URL, "/"),
		Username:    c.Connection.Parameters.Username,
		APIToken:    c.Connection.Secrets.APIToken.Read(),
		HTTPTimeout: c.HTTPTimeout.Std(),
	}
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	// URL is the controller URL without trailing slash.
	URL         string
	Username    string
	APIToken    string
	HTTPTimeout time.Duration
}

// urlProblem returns what is wrong with rawURL as a controller URL, or the empty string. The
// controller URL is the prefix of every API request, so it must be an absolute http or https URL
// with a host, without user information, query or fragment.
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
