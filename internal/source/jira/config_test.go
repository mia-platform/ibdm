// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

// testSecret returns a secret.Ref holding value, as a plain string in a document decodes to.
func testSecret(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

// testConfig returns a valid configuration of the api-token method for testProjectKey, without
// a webhook secret.
func testConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodAPIToken
	cfg.Connection.Parameters.BaseURL = testCloudSiteURL
	cfg.Connection.Secrets.Email = testSecret(t, testEmail)
	cfg.Connection.Secrets.Token = testSecret(t, testToken)
	cfg.ProjectKeys = []string{testProjectKey}
	return cfg
}

// testScopedConfig returns testConfig with the scoped-token method.
func testScopedConfig(t *testing.T) Config {
	t.Helper()

	cfg := testConfig(t)
	cfg.Connection.AuthMethod = AuthMethodScopedToken
	cfg.Connection.Parameters.CloudID = testCloudID
	cfg.Connection.Secrets.Email = secret.Ref{}
	return cfg
}

// decodeConfig decodes document, a source block without its type, over the defaults and resolves
// its secrets, as the configuration loader does.
func decodeConfig(t *testing.T, document string) Config {
	t.Helper()

	cfg := DefaultConfig()
	require.NoError(t, settings.DecodeStrict([]byte(document), &cfg))
	require.NoError(t, settings.ResolveSecrets(&cfg))
	return cfg
}

// apiTokenDocument returns a source block of the api-token method for testProjectKey, with extra
// fields added to the source block.
func apiTokenDocument(extra string) string {
	if extra != "" {
		extra = ", " + extra
	}
	return `{
		"connection": {
			"authMethod": "api-token",
			"parameters": {"base-url": "` + testCloudSiteURL + `"},
			"secrets": {"email": "` + testEmail + `", "token": "` + testToken + `"}
		},
		"projectKeys": ["` + testProjectKey + `"]` + extra + `
	}`
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		Priorities:     []string{"Highest", "High", "Medium", "Low", "Lowest"},
		Issues:         IssuesConfig{JQL: "issuetype = Story"},
		Hours:          HoursConfig{CloseDay: 5},
		HTTPTimeout:    settings.Duration(30 * time.Second),
		PageSize:       100,
		MaxConcurrency: 4,
		Retry:          RetryConfig{MaxAttempts: 5, MaxWait: settings.Duration(60 * time.Second)},
		Webhook:        WebhookConfig{Path: "/jira/webhook", RecomputeDelay: settings.Duration(60 * time.Second)},
	}, DefaultConfig())

	defaults := DefaultConfig()
	defaults.Priorities[0] = "Blocker"
	assert.Equal(t, "Highest", DefaultConfig().Priorities[0], "every call returns its own priorities")
}

func TestConfigFromDocumentDefaults(t *testing.T) {
	t.Parallel()

	cfg := decodeConfig(t, apiTokenDocument(""))
	require.NoError(t, cfg.Validate(settings.ModeSync))

	expected := newSettings(testCloudSiteURL, testAuth(), testProjectKey)
	expected.issues.fields = nil
	assert.Equal(t, expected, cfg.resolve())
	assert.True(t, cfg.resolve().webhook.secret.isEmpty())
}

func TestConfigFromDocumentEveryField(t *testing.T) {
	t.Parallel()

	secretFile := filepath.Join(t.TempDir(), "webhook-secret")
	require.NoError(t, os.WriteFile(secretFile, []byte(testWebhookSecret+"\n"), 0o600))
	secretFileJSON, err := json.Marshal(secretFile)
	require.NoError(t, err)

	cfg := decodeConfig(t, `{
		"connection": {
			"id": "019f1cb8-0000-7000-8000-000000000001",
			"name": "jira-my-site",
			"title": "Jira of my-site",
			"description": "The Jira Cloud site of my-org",
			"template": "019f1cb8-0000-7000-8000-000000000002",
			"authMethod": "api-token",
			"parameters": {"base-url": "https://example.atlassian.net/jira/"},
			"secrets": {"email": "`+testEmail+`", "token": "`+testToken+`"}
		},
		"projectKeys": ["PROJ", "OPS", "MY_PROJ2"],
		"definitions": {"critical": "priority in (Highest, Critical)", "blocker": "priority = Blocker"},
		"priorities": ["Critical", "High", "Low"],
		"slaDays": {"Critical": 2, "High": 7},
		"issues": {"jql": "issuetype in (Story, Task)", "fields": ["customfield_10010", "Story Points"]},
		"hours": {"enabled": true, "timeZone": "Europe/Rome", "closeDay": 28, "categories": {"training": "labels = training", "support": "${bug}"}},
		"httpTimeout": "45s",
		"pageSize": 5000,
		"maxConcurrency": 16,
		"retry": {"maxAttempts": 10, "maxWait": "0s"},
		"webhook": {"path": "/hooks/jira", "secret": {"type": "file", "path": `+string(secretFileJSON)+`}, "recomputeDelay": "2m"}
	}`)
	require.NoError(t, cfg.Validate(settings.ModeRun))

	assert.Equal(t, sourceSettings{
		siteURL:        "https://example.atlassian.net/jira/",
		gatewayURL:     defaultGatewayURL,
		auth:           testAuth(),
		httpTimeout:    45 * time.Second,
		pageSize:       5000,
		maxConcurrency: 16,
		retry:          retrySettings{maxAttempts: 10, maxWait: 0},
		projectKeys:    []string{"PROJ", "OPS", "MY_PROJ2"},
		definitions: map[string]string{
			"bug":      "issuetype = Bug",
			"open":     "statusCategory != Done",
			"critical": "priority in (Highest, Critical)",
			"security": "labels = security OR level is not EMPTY",
			"blocker":  "priority = Blocker",
		},
		issues:     issueSettings{jql: "issuetype in (Story, Task)", fields: []string{"customfield_10010", "Story Points"}},
		priorities: []string{"Critical", "High", "Low"},
		slaDays:    map[string]int{"Critical": 2, "High": 7},
		hours: hoursSettings{
			enabled:    true,
			timeZone:   "Europe/Rome",
			closeDay:   28,
			categories: map[string]string{"training": "labels = training", "support": "${bug}"},
		},
		webhook: webhookSettings{
			path:           "/hooks/jira",
			secret:         newCredential(testWebhookSecret),
			recomputeDelay: 2 * time.Minute,
		},
	}, cfg.resolve())
	assert.Equal(t, "priority = Highest", defaultDefinitions["critical"], "the built-in definitions are never changed")

	src, err := NewSource(cfg)
	require.NoError(t, err)
	assert.Equal(t, "example.atlassian.net/jira", src.site.key)
	assert.Equal(t, []string{"MY_PROJ2", "OPS", "PROJ"}, src.projectKeys)
}

func TestConfigFromDocumentScopedToken(t *testing.T) {
	t.Parallel()

	testCases := map[string]string{
		"lowercase cloud id": testCloudID,
		"uppercase cloud id": "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
	}
	for name, cloudID := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, `{
				"connection": {
					"authMethod": "scoped-token",
					"parameters": {"base-url": "`+testCloudSiteURL+`", "cloud-id": "`+cloudID+`"},
					"secrets": {"token": "`+testToken+`"}
				},
				"projectKeys": ["PROJ"]
			}`)
			require.NoError(t, cfg.Validate(settings.ModeSync))

			resolved := cfg.resolve()
			assert.Equal(t, newScopedTokenAuth(cloudID, newCredential(testToken)), resolved.auth)
			assert.Equal(t, "https://api.atlassian.com/ex/jira/"+cloudID+"/rest/api/2", resolved.apiRoot())
			assert.Equal(t, testCloudSiteURL, resolved.siteURL, "the site URL is the site URL with both methods")

			src, err := NewSource(cfg)
			require.NoError(t, err)
			assert.Equal(t, "example.atlassian.net", src.site.key, "the site is identified by the site URL, not by the gateway")
		})
	}
}

func TestConfigAllProjects(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	cfg.ProjectKeys = []string{"*"}
	require.NoError(t, cfg.Validate(settings.ModeSync))

	resolved := cfg.resolve()
	assert.True(t, resolved.allProjects)
	assert.Empty(t, resolved.projectKeys)

	src, err := NewSource(cfg)
	require.NoError(t, err)
	assert.True(t, src.allProjects)
	assert.True(t, src.inProjects("ANY"), "every project is in scope")

	cfg.ProjectKeys = []string{"PROJ", "OPS"}
	resolved = cfg.resolve()
	assert.False(t, resolved.allProjects)
	assert.Equal(t, []string{"PROJ", "OPS"}, resolved.projectKeys)
}

func TestConfigBoundsAccepted(t *testing.T) {
	t.Parallel()

	testCases := map[string]func(*Config){
		"smallest page size":       func(c *Config) { c.PageSize = 1 },
		"largest page size":        func(c *Config) { c.PageSize = 5000 },
		"smallest concurrency":     func(c *Config) { c.MaxConcurrency = 1 },
		"one attempt":              func(c *Config) { c.Retry.MaxAttempts = 1 },
		"no retry wait":            func(c *Config) { c.Retry.MaxWait = 0 },
		"shortest recompute delay": func(c *Config) { c.Webhook.RecomputeDelay = settings.Duration(5 * time.Second) },
		"longest recompute delay":  func(c *Config) { c.Webhook.RecomputeDelay = settings.Duration(15 * time.Minute) },
		"first close day":          func(c *Config) { c.Hours.CloseDay = 1 },
		"utc time zone":            func(c *Config) { c.Hours.TimeZone = "UTC" },
		"empty objects": func(c *Config) {
			c.Definitions, c.SLADays, c.Hours.Categories = map[string]string{}, map[string]int{}, map[string]string{}
		},
		"hours disabled with timezone": func(c *Config) { c.Hours.TimeZone = "America/New_York" },
		"http on loopback ipv4":        func(c *Config) { c.Connection.Parameters.BaseURL = "http://127.0.0.1:8080" },
		"http on loopback ipv6":        func(c *Config) { c.Connection.Parameters.BaseURL = "http://[::1]:8080" },
		"http on loopback subnet":      func(c *Config) { c.Connection.Parameters.BaseURL = "http://127.0.0.2" },
		"https in uppercase":           func(c *Config) { c.Connection.Parameters.BaseURL = "HTTPS://example.atlassian.net" },
	}

	for name, change := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := testConfig(t)
			change(&cfg)
			require.NoError(t, cfg.Validate(settings.ModeSync))
		})
	}
}

func TestConfigWebhookSecretRequiredInRunModeOnly(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	require.NoError(t, cfg.Validate(settings.ModeSync))
	require.NoError(t, cfg.Validate(settings.ModeNone))

	err := cfg.Validate(settings.ModeRun)
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	assert.Equal(t, []settings.FieldError{{Path: "/source/webhook/secret", Message: "required in run mode"}}, settings.FieldErrors(err))

	src, err := NewSource(cfg)
	require.NoError(t, err, "a sync needs no webhook secret")
	assert.True(t, src.webhook.secret.isEmpty())

	cfg.Webhook.Secret = testSecret(t, testWebhookSecret)
	require.NoError(t, cfg.Validate(settings.ModeRun))
	src, err = NewSource(cfg)
	require.NoError(t, err)
	assert.Equal(t, testWebhookSecret, src.webhook.secret.reveal())
}

func TestNewSourceRefusesAnInvalidConfig(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	cfg.PageSize = 0
	_, err := NewSource(cfg)
	require.ErrorIs(t, err, ErrJiraSource)
	require.ErrorIs(t, err, settings.ErrInvalidSetting)
	require.EqualError(t, err, "jira source: invalid setting: /source/pageSize: must be between 1 and 5000")
}

func TestConfigErrorsNeverHoldTheValue(t *testing.T) {
	t.Parallel()

	const marker = "LEAKMARKER"

	testCases := map[string]func(*Config){
		"url credentials": func(c *Config) {
			c.Connection.Parameters.BaseURL = "https://" + marker + ":" + marker + "@example.atlassian.net"
		},
		"url query":               func(c *Config) { c.Connection.Parameters.BaseURL = "https://example.atlassian.net/?q=" + marker },
		"url that cannot parse":   func(c *Config) { c.Connection.Parameters.BaseURL = "https://example.atlassian.net/" + marker + "%zz" },
		"url over http":           func(c *Config) { c.Connection.Parameters.BaseURL = "http://" + marker + ".example.com" },
		"auth method":             func(c *Config) { c.Connection.AuthMethod = marker },
		"cloud id with api token": func(c *Config) { c.Connection.Parameters.CloudID = marker },
		"project key":             func(c *Config) { c.ProjectKeys = []string{"PROJ", marker + "-1"} },
		"definition name":         func(c *Config) { c.Definitions = map[string]string{marker + "-x": "labels = a"} },
		"definition query":        func(c *Config) { c.Definitions = map[string]string{"critical": "${" + marker + "}"} },
		"category name":           func(c *Config) { c.Hours.Categories = map[string]string{marker: "labels = a"} },
		"time zone":               func(c *Config) { c.Hours.TimeZone = marker },
		"webhook path":            func(c *Config) { c.Webhook.Path = marker },
	}

	for name, change := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := testConfig(t)
			change(&cfg)
			_, err := NewSource(cfg)
			require.ErrorIs(t, err, ErrJiraSource)
			assert.NotContains(t, err.Error(), marker)
			assert.NotContains(t, err.Error(), testToken)
			assert.NotContains(t, err.Error(), testEmail)
		})
	}

	t.Run("email with a colon", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t)
		cfg.Connection.Secrets.Email = testSecret(t, marker+":"+testEmail)
		_, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrJiraSource)
		assert.NotContains(t, err.Error(), marker)
	})

	t.Run("cloud id with scoped token", func(t *testing.T) {
		t.Parallel()

		cfg := testScopedConfig(t)
		cfg.Connection.Parameters.CloudID = marker
		_, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrJiraSource)
		assert.NotContains(t, err.Error(), marker)
	})
}

func TestResolvedConfigNeverPrintsTheCredentials(t *testing.T) {
	t.Parallel()

	for name, cfg := range map[string]Config{"api-token": testConfig(t), "scoped-token": testScopedConfig(t)} {
		cfg.Webhook.Secret = testSecret(t, testWebhookSecret)
		resolved := cfg.resolve()
		assert.Equal(t, testToken, resolved.auth.token.reveal(), name)
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			for _, value := range []any{cfg, resolved} {
				printed := fmt.Sprintf(verb, value)
				assert.NotContains(t, printed, testToken, "%s %s", name, verb)
				assert.NotContains(t, printed, testEmail, "%s %s", name, verb)
				assert.NotContains(t, printed, testWebhookSecret, "%s %s", name, verb)
			}
		}
	}
}
