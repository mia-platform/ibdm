// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	_ "embed"
	"errors"
	"maps"
	"slices"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Jira integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

// Config is the configuration of the Jira source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the Jira Cloud site and the credentials ibdm reads it with.
	Connection Connection `json:"connection"`
	// ProjectKeys lists the keys of the projects to read, or is ["*"] alone to read every
	// project the account may browse.
	ProjectKeys []string `json:"projectKeys,omitempty"`
	// Definitions maps the name of a JQL fragment to the fragment, merged over the built-in
	// definitions. The queries of the mappings refer to them with ${name} placeholders.
	Definitions map[string]string `json:"definitions,omitempty"`
	// Priorities lists the priorities of the site, which every metric grouped by priority
	// reports, zero included.
	Priorities []string `json:"priorities"`
	// SLADays maps a priority name to the number of days an open work item of that priority may
	// stay open before it is out of its service level.
	SLADays map[string]int `json:"slaDays,omitempty"`
	// Issues is the default work item selection of the issue data type.
	Issues IssuesConfig `json:"issues"`
	// Hours configures the worklogTotal data type.
	Hours HoursConfig `json:"hours"`
	// HTTPTimeout is the timeout of every request.
	HTTPTimeout settings.Duration `json:"httpTimeout"`
	// PageSize is the number of work items asked for per page of a listing with fields.
	PageSize int `json:"pageSize"`
	// MaxConcurrency is the number of requests that may be in flight at once.
	MaxConcurrency int `json:"maxConcurrency"`
	// Retry configures the retries of the requests Jira refuses because of rate limiting.
	Retry RetryConfig `json:"retry"`
	// Webhook is the webhook served in run mode.
	Webhook WebhookConfig `json:"webhook"`
}

// IssuesConfig is the work item selection of the issue data type used when a mapping does not
// choose its own.
type IssuesConfig struct {
	// JQL selects the work items of a project; it may hold ${name} placeholders.
	JQL string `json:"jql"`
	// Fields lists the fields read besides the fixed ones, by id or by name, for every mapping of
	// the issue data type.
	Fields []string `json:"fields,omitempty"`
}

// HoursConfig configures the monthly worklog totals of the worklogTotal data type.
type HoursConfig struct {
	// Enabled tells whether worklogs are read at all.
	Enabled bool `json:"enabled"`
	// TimeZone is the IANA time zone the months are cut in. When empty, the time zone of the site
	// is used.
	TimeZone string `json:"timeZone,omitempty"`
	// CloseDay is the last day of a month on which the hours of the previous month are still
	// recomputed, from 1 to 28.
	CloseDay int `json:"closeDay"`
	// Categories maps the name of an hour category to the JQL selecting its work items.
	Categories map[string]string `json:"categories,omitempty"`
}

// RetryConfig configures the retries of the requests Jira refuses because of rate limiting.
type RetryConfig struct {
	// MaxAttempts is the number of attempts of one request, the first one included.
	MaxAttempts int `json:"maxAttempts"`
	// MaxWait is the longest Retry-After the client waits for: a longer one stops the work. Zero
	// stops the work at the first Retry-After.
	MaxWait settings.Duration `json:"maxWait"`
}

// WebhookConfig is the configuration of the webhook Jira calls in run mode.
type WebhookConfig struct {
	// Path is the path the webhook is served on.
	Path string `json:"path"`
	// Secret is the secret Jira signs every delivery with. Required in run mode.
	Secret secret.Ref `json:"secret"`
	// RecomputeDelay is how long the changes of a project are gathered before its signals and
	// hours are recomputed, from 5s to 15m.
	RecomputeDelay settings.Duration `json:"recomputeDelay"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		Priorities:     slices.Clone(defaultPriorities),
		Issues:         IssuesConfig{JQL: defaultIssuesJQL},
		Hours:          HoursConfig{CloseDay: defaultHoursCloseDay},
		HTTPTimeout:    settings.Duration(defaultHTTPTimeout),
		PageSize:       defaultPageSize,
		MaxConcurrency: defaultMaxConcurrency,
		Retry: RetryConfig{
			MaxAttempts: defaultRetryMaxAttempts,
			MaxWait:     settings.Duration(defaultRetryMaxWait),
		},
		Webhook: WebhookConfig{
			Path:           defaultWebhookPath,
			RecomputeDelay: settings.Duration(defaultRecomputeDelay),
		},
	}
}

// Validate checks that the configuration has every field the source needs in mode and that every
// value is within its bounds. The parameters and secrets of the connection are checked for its
// authentication method only, and those of the other method are rejected. The webhook secret is
// required in run mode only; the other rules apply in every mode, the time zone and the close day
// of the hours included, even when hours are disabled. It reads the secrets, so they must be
// resolved first. Every error matches settings.ErrMissingSetting or settings.ErrInvalidSetting
// and carries a settings.FieldError naming the field; no message quotes a value.
func (c Config) Validate(mode settings.Mode) error {
	errs := c.validateConnection()
	errs = append(errs, checkProjectKeys(c.ProjectKeys)...)
	errs = append(errs, checkDefinitions(c.Definitions)...)
	errs = append(errs, checkPriorities(c.Priorities)...)
	errs = append(errs, checkSLADays(c.SLADays)...)
	errs = append(errs, c.Issues.validate()...)
	errs = append(errs, c.Hours.validate()...)
	errs = append(errs, c.validateLimits()...)
	errs = append(errs, c.Webhook.validate()...)
	if mode == settings.ModeRun && c.Webhook.Secret.Read() == "" {
		errs = append(errs, webhookSecretError())
	}
	return errors.Join(errs...)
}

// resolve returns the settings the source works with: the credentials of the authentication
// method only, the definitions merged over the built-in ones, and every project when the project
// keys are * alone. The configuration must be valid and its secrets resolved.
func (c Config) resolve() sourceSettings {
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	var auth authSettings
	if c.Connection.AuthMethod == AuthMethodScopedToken {
		auth = newScopedTokenAuth(parameters.CloudID, credentialOf(secrets.Token))
	} else {
		auth = newAPITokenAuth(credentialOf(secrets.Email), credentialOf(secrets.Token))
	}

	s := newSettings(parameters.BaseURL, auth)
	if isAllProjects(c.ProjectKeys) {
		s.allProjects = true
	} else {
		s.projectKeys = slices.Clone(c.ProjectKeys)
	}
	s.httpTimeout = c.HTTPTimeout.Std()
	s.pageSize = c.PageSize
	s.maxConcurrency = c.MaxConcurrency
	s.retry = retrySettings{maxAttempts: c.Retry.MaxAttempts, maxWait: c.Retry.MaxWait.Std()}
	maps.Copy(s.definitions, c.Definitions)
	s.priorities = slices.Clone(c.Priorities)
	maps.Copy(s.slaDays, c.SLADays)
	s.issues = issueSettings{jql: c.Issues.JQL, fields: slices.Clone(c.Issues.Fields)}
	s.hours.enabled = c.Hours.Enabled
	s.hours.timeZone = c.Hours.TimeZone
	s.hours.closeDay = c.Hours.CloseDay
	maps.Copy(s.hours.categories, c.Hours.Categories)
	s.webhook = webhookSettings{
		path:           c.Webhook.Path,
		secret:         credentialOf(c.Webhook.Secret),
		recomputeDelay: c.Webhook.RecomputeDelay.Std(),
	}
	return s
}

// isAllProjects reports whether keys selects every project the account may browse: it is the
// all-projects value alone.
func isAllProjects(keys []string) bool {
	return len(keys) == 1 && keys[0] == allProjectsValue
}

// credentialOf returns the credential holding the value of ref, a resolved secret, or the empty
// credential when ref holds no value.
func credentialOf(ref secret.Ref) credential {
	if ref.Read() == "" {
		return credential{}
	}
	return newCredential(ref.Read())
}
