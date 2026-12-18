// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sonarqube

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the SonarQube integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

const (
	// DefaultHTTPTimeout is the default timeout of every request to the SonarQube Web API.
	DefaultHTTPTimeout = 30 * time.Second
	// DefaultMaxIssues is the default number of issues read at most for one project ref.
	DefaultMaxIssues = 20000
	// DefaultSCMProvider is the default forge of the analysed repositories: inferred from their
	// host.
	DefaultSCMProvider = "auto"
	// DefaultWebhookPath is the default path the webhook is served on in run mode.
	DefaultWebhookPath = "/sonarqube/webhook"
)

// webAPIPath is the path of the Web API below the root of the server.
const webAPIPath = "/api"

// defaultIssueStatuses are the statuses of the issues read by default.
var defaultIssueStatuses = []string{"OPEN", "CONFIRMED"}

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath    = "/source/connection"
	authMethodPath    = connectionPath + "/authMethod"
	urlPath           = connectionPath + "/parameters/url"
	publicURLPath     = connectionPath + "/parameters/public-url"
	tokenPath         = connectionPath + "/secrets/token"
	httpTimeoutPath   = "/source/httpTimeout"
	maxIssuesPath     = "/source/maxIssues"
	scmProviderPath   = "/source/scm/provider"
	webhookBlockPath  = "/source/webhook"
	webhookSecretPath = webhookBlockPath + "/secret"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired               = "required"
	msgRequiredUnlessUnsigned = "required in run mode unless allowUnsigned is true"
	msgUnknownMethod          = "must be " + AuthMethodToken
	msgInvalidURL             = "not a valid URL"
	msgURLScheme              = "must use the http or https scheme"
	msgURLHost                = "must include a host"
	msgURLUser                = "must not include user information"
	msgURLQuery               = "must not include a query or a fragment"
	msgURLIsAPIRoot           = "must be the root URL of the server, not of its Web API"
	msgPositiveDuration       = "must be a positive duration"
	msgMaxIssues              = "must be at least 1"
	msgSCMProvider            = "must be one of auto, gitlab, github, bitbucket, bitbucket-server, azure-devops, custom or none"
)

// Config is the configuration of the SonarQube source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the SonarQube server and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// HTTPTimeout is the timeout of every request to the SonarQube Web API.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// IssueStatuses are the statuses of the issues read, the issueStatuses filter of the Web API.
	IssueStatuses []string `json:"issueStatuses"`
	// NewCodeOnly limits the issues read to those in the new code period of the project.
	NewCodeOnly bool `json:"newCodeOnly"`
	// MaxIssues is the number of issues read at most for one project ref, at least 1.
	MaxIssues int `json:"maxIssues"`
	// ProjectKeys are the keys of the projects a sync reads. When empty, a sync reads every project
	// the token can browse.
	ProjectKeys []string `json:"projectKeys,omitempty"`
	// SCM decides the links from the items to the analysed source code.
	SCM SCMConfig `json:"scm"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// SCMConfig is the configuration of the links from the items to the analysed source code.
type SCMConfig struct {
	// Provider is the forge the analysed repositories are on: auto, gitlab, github, bitbucket,
	// bitbucket-server, azure-devops, custom or none.
	Provider string `json:"provider"`
	// URLTemplate, when set, is the shape of the link to a file and a line, overriding the shape of
	// the forge.
	URLTemplate string `json:"urlTemplate,omitempty"`
}

// WebhookConfig is the configuration of the webhook SonarQube calls in run mode.
type WebhookConfig struct {
	// Path is the path the webhook is served on.
	Path string `json:"path"`
	// Secret is the secret SonarQube signs every delivery with. Required in run mode unless
	// AllowUnsigned is set.
	Secret secret.Ref `json:"secret"`
	// AllowUnsigned accepts unsigned deliveries when no secret is set.
	AllowUnsigned bool `json:"allowUnsigned"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		HTTPTimeout:   settings.Duration(DefaultHTTPTimeout),
		IssueStatuses: slices.Clone(defaultIssueStatuses),
		MaxIssues:     DefaultMaxIssues,
		SCM:           SCMConfig{Provider: DefaultSCMProvider},
		Webhook:       WebhookConfig{Path: DefaultWebhookPath},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that its
// URLs, HTTP timeout, issue limit and SCM provider are usable. The webhook secret is required in
// run mode only, unless unsigned deliveries are allowed; the other rules apply in every mode. It
// reads the secrets, so they must be resolved first. Every error matches settings.ErrMissingSetting
// or settings.ErrInvalidSetting and carries a settings.FieldError naming the field.
func (c Config) Validate(mode settings.Mode) error {
	errs := c.validateConnection()
	if c.HTTPTimeout.Std() <= 0 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, httpTimeoutPath, msgPositiveDuration))
	}
	if c.MaxIssues < 1 {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, maxIssuesPath, msgMaxIssues))
	}
	if _, err := parseProvider(c.SCM.Provider); err != nil {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, scmProviderPath, msgSCMProvider))
	}
	if mode == settings.ModeRun && c.Webhook.Secret.Read() == "" && !c.Webhook.AllowUnsigned {
		errs = append(errs, fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredUnlessUnsigned))
	}
	return errors.Join(errs...)
}

// validateConnection checks the authentication method, the URLs and the token of the connection.
func (c Config) validateConnection() []error {
	var errs []error
	if c.Connection.AuthMethod != AuthMethodToken {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	parameters := c.Connection.Parameters
	if parameters.URL == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, urlPath, msgRequired))
	} else if message := urlProblem(parameters.URL); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, urlPath, message))
	} else if isAPIPath(parameters.URL) {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, urlPath, msgURLIsAPIRoot))
	}
	if parameters.PublicURL != "" {
		if message := urlProblem(parameters.PublicURL); message != "" {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, publicURLPath, message))
		} else if isAPIPath(parameters.PublicURL) {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, publicURLPath, msgURLIsAPIRoot))
		}
	}
	if c.Connection.Secrets.Token.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, tokenPath, msgRequired))
	}
	return errs
}

// resolve returns the settings the source works with: the URLs without trailing slashes, the
// issue statuses joined into the comma-separated filter of the Web API, and the project keys
// trimmed, without empty ones. The configuration must be valid and its secrets resolved.
func (c Config) resolve() sourceSettings {
	parameters := c.Connection.Parameters
	provider, _ := parseProvider(c.SCM.Provider)

	return sourceSettings{
		API: apiSettings{
			URL:           strings.TrimRight(parameters.URL, "/"),
			PublicURL:     strings.TrimRight(parameters.PublicURL, "/"),
			Token:         c.Connection.Secrets.Token.Read(),
			HTTPTimeout:   c.HTTPTimeout.Std(),
			IssueStatuses: strings.Join(c.IssueStatuses, ","),
			NewCodeOnly:   c.NewCodeOnly,
			MaxIssues:     c.MaxIssues,
			ProjectKeys:   cleanList(c.ProjectKeys),
		},
		Webhook: webhookSettings{
			WebhookPath:   c.Webhook.Path,
			WebhookSecret: c.Webhook.Secret.Read(),
			AllowUnsigned: c.Webhook.AllowUnsigned,
		},
		SCM: scmSettings{
			provider:    provider,
			urlTemplate: c.SCM.URLTemplate,
		},
	}
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	API     apiSettings
	Webhook webhookSettings
	SCM     scmSettings
}

// apiSettings are the settings of the client of the SonarQube Web API and of the sync.
type apiSettings struct {
	// URL is where every Web API call goes, without trailing slash. The serverUrl carried by a
	// webhook payload is never followed: that would let a request body choose the destination of
	// a request carrying the SonarQube token.
	URL string
	// PublicURL is the address a person opens SonarQube at, without trailing slash, used for the
	// link on each item. Empty means the payload serverUrl (webhook) or URL (sync).
	PublicURL   string
	Token       string
	HTTPTimeout time.Duration
	// IssueStatuses is the comma-separated issueStatuses filter of the issues read.
	IssueStatuses string
	NewCodeOnly   bool
	MaxIssues     int
	// ProjectKeys are the projects a sync reads; empty means every project the token can browse.
	ProjectKeys []string
}

// webhookSettings are the settings of the webhook served in run mode.
type webhookSettings struct {
	WebhookPath string
	// WebhookSecret is the secret deliveries are signed with. When set, every delivery is
	// verified, whatever AllowUnsigned says.
	WebhookSecret string
	// AllowUnsigned accepts unsigned deliveries when WebhookSecret is empty.
	AllowUnsigned bool
	// missingSecret, when set, is the error GetWebhook returns when neither WebhookSecret nor
	// AllowUnsigned is set, naming the settings the way the configuration was given. When nil, the
	// error names the field of the configuration document.
	missingSecret error
}

// missingSecretError returns the error GetWebhook returns when neither WebhookSecret nor
// AllowUnsigned is set.
func (s webhookSettings) missingSecretError() error {
	if s.missingSecret != nil {
		return s.missingSecret
	}
	return fieldError(settings.ErrMissingSetting, webhookSecretPath, msgRequiredUnlessUnsigned)
}

// urlProblem returns what is wrong with rawURL as a SonarQube URL, or the empty string. Web API
// paths are appended to the server URL and dashboard paths to the public URL, so each must be an
// absolute http or https URL with a host, without user information, query or fragment. A context
// path is kept.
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

// isAPIPath reports whether rawURL, a valid URL, points at the Web API rather than at the root of
// the server: its path, without trailing slashes and compared case-insensitively, is the Web API
// path, ends in it or goes below it. Web API paths are appended to the server URL and dashboard
// paths to the public URL, so taking the Web API root for either would send every request, or
// every link, to a path that does not exist.
func isAPIPath(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	serverPath := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	return strings.HasSuffix(serverPath, webAPIPath) || strings.Contains(serverPath, webAPIPath+"/")
}

// cleanList trims every element and drops the empty ones.
func cleanList(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
