// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	const (
		msgURLSchemeText = "must use the https scheme, or http for a loopback IP address"
		msgKeyText       = "must be a project key: an uppercase letter followed by uppercase letters, digits or underscores"
	)

	colonEmail := testSecret(t, "jira:reader@example.com")
	email := testSecret(t, testEmail)
	emptyToken := testSecret(t, "")

	testCases := map[string]struct {
		scoped   bool
		change   func(c *Config)
		sentinel error
		expected []settings.FieldError
	}{
		"unknown method": {
			change:   func(c *Config) { c.Connection.AuthMethod = "oauth" },
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be one of api-token or scoped-token"}},
		},
		"nothing set": {
			change:   func(c *Config) { *c = DefaultConfig(); c.Connection.AuthMethod = AuthMethodAPIToken },
			sentinel: settings.ErrMissingSetting,
			expected: []settings.FieldError{
				{Path: "/source/connection/secrets/email", Message: "required"},
				{Path: "/source/connection/secrets/token", Message: "required"},
				{Path: "/source/connection/parameters/base-url", Message: "required"},
				{Path: "/source/projectKeys", Message: "required"},
			},
		},
		"api-token with a cloud id": {
			change:   func(c *Config) { c.Connection.Parameters.CloudID = testCloudID },
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/cloud-id", Message: "not allowed"}},
		},
		"email with a colon": {
			change: func(c *Config) {
				c.Connection.Secrets.Email = colonEmail
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/secrets/email", Message: "must not contain a colon"}},
		},
		"scoped-token without a cloud id": {
			scoped:   true,
			change:   func(c *Config) { c.Connection.Parameters.CloudID = "" },
			sentinel: settings.ErrMissingSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/cloud-id", Message: "required"}},
		},
		"scoped-token with a cloud id that is not a uuid": {
			scoped: true,
			change: func(c *Config) {
				c.Connection.Parameters.CloudID = testCloudID + "/rest"
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/cloud-id", Message: "must be a UUID"}},
		},
		"scoped-token with an email": {
			scoped: true,
			change: func(c *Config) {
				c.Connection.Secrets.Email = email
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/secrets/email", Message: "not allowed"}},
		},
		"scoped-token without a token": {
			scoped: true,
			change: func(c *Config) {
				c.Connection.Secrets.Token = emptyToken
			},
			sentinel: settings.ErrMissingSetting,
			expected: []settings.FieldError{{Path: "/source/connection/secrets/token", Message: "required"}},
		},
		"site url over http": {
			change:   withBaseURL("http://example.atlassian.net"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: msgURLSchemeText}},
		},
		"site url over http on localhost by name": {
			change:   withBaseURL("http://localhost:8080"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: msgURLSchemeText}},
		},
		"site url over http on a private address": {
			change:   withBaseURL("http://10.0.0.1"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: msgURLSchemeText}},
		},
		"site url without a scheme": {
			change:   withBaseURL("example.atlassian.net"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: msgURLSchemeText}},
		},
		"site url with user information": {
			change:   withBaseURL("https://someone:my-password@example.atlassian.net"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include user information"}},
		},
		"site url with a query": {
			change:   withBaseURL("https://example.atlassian.net/?token=my-password"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include a query or a fragment"}},
		},
		"site url with a fragment": {
			change:   withBaseURL("https://example.atlassian.net/#my-password"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must not include a query or a fragment"}},
		},
		"site url without a host": {
			change:   withBaseURL("https:///jira"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "must include a host"}},
		},
		"site url that does not parse": {
			change:   withBaseURL("https://example.atlassian.net/%zz"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/connection/parameters/base-url", Message: "not a valid URL"}},
		},
		"wrong project keys": {
			change:   withProjectKeys("PROJ", "ops", "9PROJ", "", "PROJ*", "PROJ"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/projectKeys/1", Message: msgKeyText},
				{Path: "/source/projectKeys/2", Message: msgKeyText},
				{Path: "/source/projectKeys/3", Message: msgKeyText},
				{Path: "/source/projectKeys/4", Message: msgKeyText},
				{Path: "/source/projectKeys/5", Message: "must not repeat an earlier key"},
			},
		},
		"all projects listed with keys": {
			change:   withProjectKeys("PROJ", "*"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/projectKeys/1", Message: "* selects every project and must be the only key"}},
		},
		"all projects listed twice": {
			change:   withProjectKeys("*", "*"),
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/projectKeys/0", Message: "* selects every project and must be the only key"},
				{Path: "/source/projectKeys/1", Message: "* selects every project and must be the only key"},
			},
		},
		"wrong definitions": {
			change: func(c *Config) {
				c.Definitions = map[string]string{"my-critical": "priority = Highest", "critical": "  ", "open": "${bug} AND statusCategory != Done"}
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/definitions/critical", Message: "must not be empty"},
				{Path: "/source/definitions/open", Message: "must not hold a placeholder: definitions cannot use them"},
				{Path: "/source/definitions", Message: "every name must start with a letter and hold only letters and digits"},
			},
		},
		"no priority": {
			change:   func(c *Config) { c.Priorities = nil },
			sentinel: settings.ErrMissingSetting,
			expected: []settings.FieldError{{Path: "/source/priorities", Message: "required"}},
		},
		"blank priority": {
			change: func(c *Config) {
				c.Priorities = []string{"Highest", " ", "Low"}
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/priorities/1", Message: "must not be empty"}},
		},
		"wrong sla days": {
			change: func(c *Config) {
				c.SLADays = map[string]int{"": 3, "High/Low": 0}
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/slaDays/High~1Low", Message: "must be at least 1"},
				{Path: "/source/slaDays", Message: "every priority name must not be empty"},
			},
		},
		"blank issues query and field": {
			change: func(c *Config) {
				c.Issues = IssuesConfig{JQL: "   ", Fields: []string{"customfield_10010", ""}}
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/issues/jql", Message: "must not be empty"},
				{Path: "/source/issues/fields/1", Message: "must not be empty"},
			},
		},
		"wrong hours": {
			change: func(c *Config) {
				c.Hours = HoursConfig{TimeZone: "Mars/Olympus_Mons", CloseDay: 29, Categories: map[string]string{"Training": "labels = training", "support": ""}}
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/hours/timeZone", Message: "must be an IANA time zone"},
				{Path: "/source/hours/closeDay", Message: "must be between 1 and 28"},
				{Path: "/source/hours/categories/support", Message: "must not be empty"},
				{Path: "/source/hours/categories", Message: "every name must start with a lowercase letter and hold only letters and digits"},
			},
		},
		"local time zone": {
			change:   func(c *Config) { c.Hours.TimeZone = "Local" },
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{{Path: "/source/hours/timeZone", Message: "must be an IANA time zone"}},
		},
		"limits below their bounds": {
			change: func(c *Config) {
				c.HTTPTimeout = 0
				c.PageSize = 0
				c.MaxConcurrency = 0
				c.Retry = RetryConfig{MaxAttempts: 0, MaxWait: settings.Duration(-time.Second)}
				c.Hours.CloseDay = 0
				c.Webhook = WebhookConfig{Path: "jira/webhook", RecomputeDelay: settings.Duration(4 * time.Second)}
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/hours/closeDay", Message: "must be between 1 and 28"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
				{Path: "/source/pageSize", Message: "must be between 1 and 5000"},
				{Path: "/source/maxConcurrency", Message: "must be between 1 and 16"},
				{Path: "/source/retry/maxAttempts", Message: "must be between 1 and 10"},
				{Path: "/source/retry/maxWait", Message: "must not be negative"},
				{Path: "/source/webhook/path", Message: "must start with /"},
				{Path: "/source/webhook/recomputeDelay", Message: "must be between 5s and 15m"},
			},
		},
		"limits above their bounds": {
			change: func(c *Config) {
				c.PageSize = 5001
				c.MaxConcurrency = 17
				c.Retry.MaxAttempts = 11
				c.Webhook.RecomputeDelay = settings.Duration(16 * time.Minute)
			},
			sentinel: settings.ErrInvalidSetting,
			expected: []settings.FieldError{
				{Path: "/source/pageSize", Message: "must be between 1 and 5000"},
				{Path: "/source/maxConcurrency", Message: "must be between 1 and 16"},
				{Path: "/source/retry/maxAttempts", Message: "must be between 1 and 10"},
				{Path: "/source/webhook/recomputeDelay", Message: "must be between 5s and 15m"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := testConfig(t)
			if tc.scoped {
				cfg = testScopedConfig(t)
			}
			tc.change(&cfg)
			err := cfg.Validate(settings.ModeSync)
			require.ErrorIs(t, err, tc.sentinel)
			assert.Equal(t, tc.expected, settings.FieldErrors(err))
		})
	}
}

// withBaseURL returns a change setting baseURL as the site URL.
func withBaseURL(baseURL string) func(c *Config) {
	return func(c *Config) { c.Connection.Parameters.BaseURL = baseURL }
}

// withProjectKeys returns a change setting keys as the project keys.
func withProjectKeys(keys ...string) func(c *Config) {
	return func(c *Config) { c.ProjectKeys = keys }
}
