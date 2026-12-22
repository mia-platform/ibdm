// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/jira"
)

const (
	testJiraSiteURL = "https://my-site.atlassian.net"
	testJiraEmail   = "jira-reader@example.com"
	testJiraCloudID = "019f1cb8-0000-7000-8000-000000000001"
)

// jiraDocument returns a document of the jira integration with connection as its connection
// block and extra fields added to the source block.
func jiraDocument(connection, sourceExtra string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	return `{
  "version": 1,
  "source": {"type": "jira", "connection": ` + connection + `, "projectKeys": ["PROJ", "OPS"]` + sourceExtra + `},
  "destination": {"type": "stdout"}
}`
}

// jiraConnection returns a jira connection block with the authentication method method, the
// parameters parameters and the secrets secrets.
func jiraConnection(method, parameters, secrets string) string {
	return `{"authMethod": "` + method + `", "parameters": ` + parameters + `, "secrets": ` + secrets + `}`
}

// jiraAPITokenConnection returns a valid connection block of the api-token method.
func jiraAPITokenConnection() string {
	return jiraConnection("api-token", `{"base-url": "`+testJiraSiteURL+`"}`, `{"email": "`+testJiraEmail+`", "token": "`+testTokenValue+`"}`)
}

func TestLoadJiraDocument(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	webhookSecretPath := secretFile(t, "webhook-secret", testWebhookValue)
	settingsBlock := `"definitions": {"critical": "priority in (Highest, Critical)"},
		"priorities": ["Highest", "Critical", "High"],
		"slaDays": {"Highest": 2, "Critical": 3},
		"issues": {"jql": "issuetype in (Story, Epic)", "fields": ["Story Points"]},
		"hours": {"enabled": true, "timeZone": "Europe/Rome", "closeDay": 10, "categories": {"training": "labels = training"}},
		"httpTimeout": "10s",
		"pageSize": 50,
		"maxConcurrency": 2,
		"retry": {"maxAttempts": 3, "maxWait": "30s"},
		"webhook": {"path": "/webhook/custom", "secret": ` + fileSecret(webhookSecretPath) + `, "recomputeDelay": "2m"}`

	testCases := map[string]struct {
		connection string
		check      func(t *testing.T, connection jira.Connection)
	}{
		"api-token": {
			connection: jiraConnection("api-token", `{"base-url": "`+testJiraSiteURL+`"}`, `{"email": "`+testJiraEmail+`", "token": `+fileSecret(tokenPath)+`}`),
			check: func(t *testing.T, connection jira.Connection) {
				t.Helper()
				assert.Equal(t, jira.AuthMethodAPIToken, connection.AuthMethod)
				assert.Empty(t, connection.Parameters.CloudID)
				assert.Equal(t, testJiraEmail, connection.Secrets.Email.Read())
			},
		},
		"scoped-token": {
			connection: jiraConnection("scoped-token", `{"base-url": "`+testJiraSiteURL+`", "cloud-id": "`+testJiraCloudID+`"}`, `{"token": `+fileSecret(tokenPath)+`}`),
			check: func(t *testing.T, connection jira.Connection) {
				t.Helper()
				assert.Equal(t, jira.AuthMethodScopedToken, connection.AuthMethod)
				assert.Equal(t, testJiraCloudID, connection.Parameters.CloudID)
				assert.True(t, connection.Secrets.Email.IsZero())
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
				loaded, err := Load(strings.NewReader(jiraDocument(tc.connection, settingsBlock)), LoadOptions{Mode: mode})
				require.NoError(t, err, "mode %q", mode)
				assert.Equal(t, "jira", loaded.Integration.Name)
				assert.Empty(t, loaded.Warnings)

				cfg, ok := loaded.Source.(*jira.Config)
				require.True(t, ok, "the source block decodes into the configuration of the integration")
				assert.Equal(t, testJiraSiteURL, cfg.Connection.Parameters.BaseURL)
				assert.Equal(t, testTokenValue, cfg.Connection.Secrets.Token.Read())
				tc.check(t, cfg.Connection)
				assert.Equal(t, []string{"PROJ", "OPS"}, cfg.ProjectKeys)
				assert.Equal(t, map[string]string{"critical": "priority in (Highest, Critical)"}, cfg.Definitions)
				assert.Equal(t, []string{"Highest", "Critical", "High"}, cfg.Priorities)
				assert.Equal(t, map[string]int{"Highest": 2, "Critical": 3}, cfg.SLADays)
				assert.Equal(t, jira.IssuesConfig{JQL: "issuetype in (Story, Epic)", Fields: []string{"Story Points"}}, cfg.Issues)
				assert.Equal(t, jira.HoursConfig{Enabled: true, TimeZone: "Europe/Rome", CloseDay: 10, Categories: map[string]string{"training": "labels = training"}}, cfg.Hours)
				assert.Equal(t, 10*time.Second, cfg.HTTPTimeout.Std())
				assert.Equal(t, 50, cfg.PageSize)
				assert.Equal(t, 2, cfg.MaxConcurrency)
				assert.Equal(t, 3, cfg.Retry.MaxAttempts)
				assert.Equal(t, 30*time.Second, cfg.Retry.MaxWait.Std())
				assert.Equal(t, "/webhook/custom", cfg.Webhook.Path)
				assert.Equal(t, testWebhookValue, cfg.Webhook.Secret.Read())
				assert.Equal(t, 2*time.Minute, cfg.Webhook.RecomputeDelay.Std())

				src, err := loaded.Integration.New(t.Context(), loaded.Source)
				require.NoError(t, err)
				assert.IsType(t, &jira.Source{}, src)
			}
		})
	}
}

func TestLoadJiraDocumentDefaults(t *testing.T) {
	t.Parallel()

	loaded, err := Load(strings.NewReader(jiraDocument(jiraAPITokenConnection(), "")), LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Warning{{Mode: settings.ModeRun, Message: "missing setting: /source/webhook/secret: required in run mode"}}, loaded.Warnings,
		"without a mode, the rules of run mode are warnings")

	cfg, ok := loaded.Source.(*jira.Config)
	require.True(t, ok)
	assert.Empty(t, cfg.Definitions)
	assert.Equal(t, []string{"Highest", "High", "Medium", "Low", "Lowest"}, cfg.Priorities)
	assert.Empty(t, cfg.SLADays)
	assert.Equal(t, jira.IssuesConfig{JQL: "issuetype = Story"}, cfg.Issues)
	assert.Equal(t, jira.HoursConfig{CloseDay: 5}, cfg.Hours)
	assert.Equal(t, "30s", cfg.HTTPTimeout.String())
	assert.Equal(t, 100, cfg.PageSize)
	assert.Equal(t, 4, cfg.MaxConcurrency)
	assert.Equal(t, 5, cfg.Retry.MaxAttempts)
	assert.Equal(t, time.Minute, cfg.Retry.MaxWait.Std())
	assert.Equal(t, "/jira/webhook", cfg.Webhook.Path)
	assert.True(t, cfg.Webhook.Secret.IsZero())
	assert.Equal(t, time.Minute, cfg.Webhook.RecomputeDelay.Std())

	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &jira.Source{}, src)

	_, err = Load(strings.NewReader(jiraDocument(jiraAPITokenConnection(), "")), LoadOptions{Mode: settings.ModeSync})
	require.NoError(t, err, "a sync needs no webhook secret")
}

func TestLoadJiraDocumentErrors(t *testing.T) {
	t.Parallel()

	literalToken := `"` + testTokenValue + `"`
	siteURL := `{"base-url": "` + testJiraSiteURL + `"}`
	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"unknown method": {
			document: jiraDocument(jiraConnection("pat", siteURL, `{"token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be one of 'api-token', 'scoped-token'"},
			},
		},
		"no connection parameters": {
			document: jiraDocument(`{"authMethod": "scoped-token", "secrets": {"token": `+literalToken+`}}`, ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters", Message: "required"},
			},
		},
		"api-token without its email, with a cloud id": {
			document: jiraDocument(jiraConnection("api-token", `{"base-url": "`+testJiraSiteURL+`", "cloud-id": "`+testJiraCloudID+`"}`, `{"token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/cloud-id", Message: "not allowed"},
				{Path: "/source/connection/secrets/email", Message: "required"},
			},
		},
		"scoped-token without its cloud id, with an email": {
			document: jiraDocument(jiraConnection("scoped-token", siteURL, `{"email": "`+testJiraEmail+`", "token": `+literalToken+`}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/cloud-id", Message: "required"},
				{Path: "/source/connection/secrets/email", Message: "not allowed"},
			},
		},
		"no site url and no token": {
			document: jiraDocument(jiraConnection("api-token", `{}`, `{"email": "`+testJiraEmail+`"}`), ""),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/base-url", Message: "required"},
				{Path: "/source/connection/secrets/token", Message: "required"},
			},
		},
		"no project keys": {
			document: `{"version": 1, "source": {"type": "jira", "connection": ` + jiraAPITokenConnection() + `}, "destination": {"type": "stdout"}}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/projectKeys", Message: "required"},
			},
		},
		"schema violations of the settings": {
			document: jiraDocument(
				jiraConnection("scoped-token", `{"base-url": "ftp://my-site.atlassian.net", "cloud-id": "my-site"}`, `{"token": `+literalToken+`}`),
				`"definitions": {"my-critical": "priority = Highest", "open": ""},
				"priorities": [],
				"slaDays": {"High": 0},
				"issues": {"jql": "", "fields": [""]},
				"hours": {"enabled": "yes", "closeDay": 29, "categories": {"Training": "labels = training"}},
				"httpTimeout": "soon",
				"pageSize": 5001,
				"maxConcurrency": 0,
				"retry": {"maxAttempts": 11, "maxWait": "-1s"},
				"webhook": {"path": "jira/webhook", "recomputeDelay": "later"}`,
			),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/base-url", Message: "must be an http or https URL"},
				{Path: "/source/connection/parameters/cloud-id", Message: "must be a valid uuid"},
				{Path: "/source/definitions/open", Message: "must not be empty"},
				{Path: "/source/hours/closeDay", Message: "must be at most 28"},
				{Path: "/source/hours/enabled", Message: "got string, want boolean"},
				{Path: "/source/httpTimeout", Message: "must be a duration such as 30s or 1m30s"},
				{Path: "/source/issues/fields/0", Message: "must not be empty"},
				{Path: "/source/issues/jql", Message: "must not be empty"},
				{Path: "/source/maxConcurrency", Message: "must be at least 1"},
				{Path: "/source/pageSize", Message: "must be at most 5000"},
				{Path: "/source/priorities", Message: "must have at least 1 item"},
				{Path: "/source/retry/maxAttempts", Message: "must be at most 10"},
				{Path: "/source/retry/maxWait", Message: "must be a duration such as 30s or 1m30s"},
				{Path: "/source/slaDays/High", Message: "must be at least 1"},
				{Path: "/source/webhook/path", Message: "must match the pattern ^/"},
				{Path: "/source/webhook/recomputeDelay", Message: "must be a duration such as 30s or 1m30s"},
			},
		},
		"wrong project keys": {
			document: `{"version": 1, "source": {"type": "jira", "connection": ` + jiraAPITokenConnection() + `, "projectKeys": ["PROJ", "ops", "PROJ"]}, "destination": {"type": "stdout"}}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/projectKeys", Message: "items at 0 and 2 are equal"},
				{Path: "/source/projectKeys/1", Message: "must match the pattern ^(\\*|[A-Z][A-Z0-9_]*)$"},
			},
		},
		"rules of the source": {
			document: jiraDocument(
				jiraConnection("api-token", `{"base-url": "http://my-site.atlassian.net"}`, `{"email": "jira:reader@example.com", "token": `+literalToken+`}`),
				`"definitions": {"open": "${bug}", "my-critical": "priority = Highest"}, "slaDays": {"": 2},
				"hours": {"timeZone": "Mars/Olympus_Mons", "categories": {"Training": "labels = training"}},
				"httpTimeout": "0s", "webhook": {"recomputeDelay": "4s"}`,
			),
			mode: settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/email", Message: "must not contain a colon"},
				{Path: "/source/connection/parameters/base-url", Message: "must use the https scheme, or http for a loopback IP address"},
				{Path: "/source/definitions/open", Message: "must not hold a placeholder: definitions cannot use them"},
				{Path: "/source/definitions", Message: "every name must start with a letter and hold only letters and digits"},
				{Path: "/source/slaDays", Message: "every priority name must not be empty"},
				{Path: "/source/hours/timeZone", Message: "must be an IANA time zone"},
				{Path: "/source/hours/categories", Message: "every name must start with a lowercase letter and hold only letters and digits"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
				{Path: "/source/webhook/recomputeDelay", Message: "must be between 5s and 15m"},
			},
		},
		"every project listed with a key": {
			document: `{"version": 1, "source": {"type": "jira", "connection": ` + jiraAPITokenConnection() + `, "projectKeys": ["*", "PROJ"]}, "destination": {"type": "stdout"}}`,
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/projectKeys/0", Message: "* selects every project and must be the only key"},
			},
		},
		"run mode without a webhook secret": {
			document: jiraDocument(jiraAPITokenConnection(), ""),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/webhook/secret", Message: "required in run mode"},
			},
		},
		"empty token": {
			document: jiraDocument(jiraConnection("api-token", siteURL, `{"email": "`+testJiraEmail+`", "token": ""}`), ""),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/token", Message: "required"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
			assert.Equal(t, tc.expectedViolations, settings.FieldErrors(err))
			assert.NotContains(t, err.Error(), testTokenValue, "errors never contain a secret")
			assert.NotContains(t, err.Error(), testJiraEmail, "errors never contain the email")
		})
	}
}
