// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// configEnvNames lists every variable the configuration reads.
var configEnvNames = []string{
	urlEnvName, authMethodEnvName, emailEnvName, cloudIDEnvName, tokenEnvName, projectKeysEnvName, definitionsEnvName, prioritiesEnvName,
	slaDaysEnvName, issuesJQLEnvName, issuesFieldsEnvName, "JIRA_HOURS_ENABLED", hoursTimeZoneEnvName,
	hoursCloseDayEnvName, hoursCategoriesEnvName, webhookPathEnvName, webhookSecretEnvName,
	recomputeDelayEnvName, httpTimeoutEnvName, pageSizeEnvName, maxConcurrencyEnvName,
	retryMaxAttemptsEnvName, retryMaxWaitEnvName,
}

// requiredEnv returns the required variables with fictional values.
func requiredEnv() map[string]string {
	return map[string]string{
		urlEnvName:         testCloudSiteURL,
		emailEnvName:       testEmail,
		tokenEnvName:       testToken,
		projectKeysEnvName: "PROJ",
	}
}

// setConfigEnv clears every variable of the configuration, then sets those of vars. An empty
// value reads as unset.
func setConfigEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	for _, name := range configEnvNames {
		t.Setenv(name, "")
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

// withEnv returns the required variables with overrides applied.
func withEnv(overrides map[string]string) map[string]string {
	vars := requiredEnv()
	maps.Copy(vars, overrides)
	return vars
}

func TestLoadSettingsFromEnvDefaults(t *testing.T) {
	setConfigEnv(t, requiredEnv())

	resolved, err := loadSettingsFromEnv()
	require.NoError(t, err)

	expected := newSettings(testCloudSiteURL, testAuth(), testProjectKey)
	expected.issues.fields = []string{}
	assert.Equal(t, expected, resolved)

	assert.Equal(t, 30*time.Second, resolved.httpTimeout)
	assert.Equal(t, 100, resolved.pageSize)
	assert.Equal(t, 4, resolved.maxConcurrency)
	assert.Equal(t, retrySettings{maxAttempts: 5, maxWait: 60 * time.Second}, resolved.retry)
	assert.Equal(t, defaultDefinitions, resolved.definitions)
	assert.Equal(t, []string{"Highest", "High", "Medium", "Low", "Lowest"}, resolved.priorities)
	assert.Empty(t, resolved.slaDays)
	assert.Equal(t, "issuetype = Story", resolved.issues.jql)
	assert.Empty(t, resolved.issues.fields)
	assert.Equal(t, hoursSettings{closeDay: 5, categories: map[string]string{}}, resolved.hours)
	assert.Equal(t, "/jira/webhook", resolved.webhook.path)
	assert.True(t, resolved.webhook.secret.isEmpty())
	assert.Equal(t, 60*time.Second, resolved.webhook.recomputeDelay)
}

func TestLoadSettingsFromEnvEveryVariable(t *testing.T) {
	setConfigEnv(t, map[string]string{
		urlEnvName:              " https://example.atlassian.net/jira/ ",
		emailEnvName:            " jira-reader@example.com\n",
		tokenEnvName:            " my-token\n",
		projectKeysEnvName:      "PROJ, OPS ,MY_PROJ2",
		definitionsEnvName:      `{"critical": "priority in (Highest, Critical)", "blocker": "priority = Blocker"}`,
		prioritiesEnvName:       "Critical, High,Low",
		slaDaysEnvName:          `{"Critical": 2, "High": 7}`,
		issuesJQLEnvName:        "issuetype in (Story, Task)",
		issuesFieldsEnvName:     "customfield_10010, Story Points",
		"JIRA_HOURS_ENABLED":    "true",
		hoursTimeZoneEnvName:    "Europe/Rome",
		hoursCloseDayEnvName:    "28",
		hoursCategoriesEnvName:  `{"training": "labels = training", "support": "${bug}"}`,
		webhookPathEnvName:      "/hooks/jira",
		webhookSecretEnvName:    "example-secret\n",
		recomputeDelayEnvName:   "2m",
		httpTimeoutEnvName:      "45s",
		pageSizeEnvName:         "5000",
		maxConcurrencyEnvName:   "16",
		retryMaxAttemptsEnvName: "10",
		retryMaxWaitEnvName:     "0s",
	})

	resolved, err := loadSettingsFromEnv()
	require.NoError(t, err)

	assert.Equal(t, settings{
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
			secret:         newCredential("example-secret"),
			recomputeDelay: 2 * time.Minute,
		},
	}, resolved)

	src, err := newSource(resolved)
	require.NoError(t, err, "resolved settings always build a source")
	assert.Equal(t, "example.atlassian.net/jira", src.site.key)
}

func TestLoadSettingsFromEnvBoundsAccepted(t *testing.T) {
	testCases := map[string]map[string]string{
		"smallest page size":           {pageSizeEnvName: "1"},
		"largest page size":            {pageSizeEnvName: "5000"},
		"smallest concurrency":         {maxConcurrencyEnvName: "1"},
		"one attempt":                  {retryMaxAttemptsEnvName: "1"},
		"shortest recompute delay":     {recomputeDelayEnvName: "5s"},
		"longest recompute delay":      {recomputeDelayEnvName: "15m"},
		"first close day":              {hoursCloseDayEnvName: "1"},
		"utc time zone":                {hoursTimeZoneEnvName: "UTC"},
		"empty json objects":           {definitionsEnvName: "{}", slaDaysEnvName: " {} ", hoursCategoriesEnvName: "{}"},
		"hours disabled with timezone": {"JIRA_HOURS_ENABLED": "false", hoursTimeZoneEnvName: "America/New_York"},
	}

	for name, overrides := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(overrides))

			_, err := loadSettingsFromEnv()
			require.NoError(t, err)
		})
	}
}

func TestLoadSettingsFromEnvMissingRequired(t *testing.T) {
	testCases := map[string]struct {
		unset    []string
		expected string
	}{
		"url":          {unset: []string{urlEnvName}, expected: "missing environment variable: JIRA_URL"},
		"token":        {unset: []string{tokenEnvName}, expected: "missing environment variable: JIRA_TOKEN"},
		"project keys": {unset: []string{projectKeysEnvName}, expected: "missing environment variable: JIRA_PROJECT_KEYS"},
		"email":        {unset: []string{emailEnvName}, expected: "missing environment variable: JIRA_EMAIL"},
		"everything": {
			unset:    []string{urlEnvName, tokenEnvName, projectKeysEnvName},
			expected: "missing environment variable: JIRA_URL, JIRA_TOKEN, JIRA_PROJECT_KEYS",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			vars := requiredEnv()
			for _, variable := range test.unset {
				delete(vars, variable)
			}
			setConfigEnv(t, vars)

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrMissingEnvVariable)
			require.EqualError(t, err, test.expected)
		})
	}

	t.Run("blank values count as missing", func(t *testing.T) {
		setConfigEnv(t, map[string]string{urlEnvName: "  ", emailEnvName: " ", tokenEnvName: " \n", projectKeysEnvName: " , "})

		_, err := loadSettingsFromEnv()
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		require.EqualError(t, err, "missing environment variable: JIRA_URL, JIRA_EMAIL, JIRA_TOKEN, JIRA_PROJECT_KEYS")
	})
}

func TestWebhookSecretRequiredOnlyByTheWebhook(t *testing.T) {
	setConfigEnv(t, requiredEnv())

	src, err := NewSource()
	require.NoError(t, err, "a sync needs no webhook secret")

	_, err = src.GetWebhook(t.Context(), nil, make(chan source.Data))
	require.ErrorIs(t, err, ErrJiraSource)
	require.ErrorIs(t, err, ErrMissingEnvVariable)
	require.ErrorContains(t, err, webhookSecretEnvName)

	setConfigEnv(t, withEnv(map[string]string{webhookSecretEnvName: "example-secret"}))
	src, err = NewSource()
	require.NoError(t, err)
	assert.Equal(t, "example-secret", src.webhook.secret.reveal())
}

func TestLoadSettingsFromEnvJSONMaps(t *testing.T) {
	testCases := map[string]struct {
		variable string
		value    string
		expected string
	}{
		"malformed definitions": {
			variable: definitionsEnvName,
			value:    `{"critical": "priority = Highest"`,
			expected: "JIRA_DEFINITIONS is not valid JSON",
		},
		"definitions not an object": {
			variable: definitionsEnvName,
			value:    `["priority = Highest"]`,
			expected: "JIRA_DEFINITIONS must be a JSON object",
		},
		"definitions null": {
			variable: definitionsEnvName,
			value:    `null`,
			expected: "JIRA_DEFINITIONS must be a JSON object",
		},
		"definition not a string": {
			variable: definitionsEnvName,
			value:    `{"critical": 42}`,
			expected: "JIRA_DEFINITIONS: every value of the JSON object must be a string",
		},
		"definition name with a dash": {
			variable: definitionsEnvName,
			value:    `{"my-critical": "priority = Highest"}`,
			expected: "JIRA_DEFINITIONS: every definition name must start with a letter and hold only letters and digits",
		},
		"definition with an empty query": {
			variable: definitionsEnvName,
			value:    `{"critical": "  "}`,
			expected: "JIRA_DEFINITIONS: definition critical has an empty query",
		},
		"definition with a null query": {
			variable: definitionsEnvName,
			value:    `{"critical": null}`,
			expected: "JIRA_DEFINITIONS: definition critical has an empty query",
		},
		"definition with a placeholder": {
			variable: definitionsEnvName,
			value:    `{"critical": "${open} AND priority = Highest"}`,
			expected: "JIRA_DEFINITIONS: definition critical holds a placeholder, which definitions cannot use",
		},
		"malformed sla days": {
			variable: slaDaysEnvName,
			value:    `{"High": 7,}`,
			expected: "JIRA_SLA_DAYS is not valid JSON",
		},
		"sla days as text": {
			variable: slaDaysEnvName,
			value:    `{"High": "7"}`,
			expected: "JIRA_SLA_DAYS: every value of the JSON object must be a whole number",
		},
		"sla days as a fraction": {
			variable: slaDaysEnvName,
			value:    `{"High": 1.5}`,
			expected: "JIRA_SLA_DAYS: every value of the JSON object must be a whole number",
		},
		"sla days zero": {
			variable: slaDaysEnvName,
			value:    `{"High": 0}`,
			expected: "JIRA_SLA_DAYS: every threshold must be at least 1 day",
		},
		"sla days with an empty priority": {
			variable: slaDaysEnvName,
			value:    `{"": 3}`,
			expected: "JIRA_SLA_DAYS: a priority name is empty",
		},
		"malformed categories": {
			variable: hoursCategoriesEnvName,
			value:    `{training: "labels = training"}`,
			expected: "JIRA_HOURS_CATEGORIES is not valid JSON",
		},
		"category not a string": {
			variable: hoursCategoriesEnvName,
			value:    `{"training": ["labels = training"]}`,
			expected: "JIRA_HOURS_CATEGORIES: every value of the JSON object must be a string",
		},
		"category name with an uppercase first letter": {
			variable: hoursCategoriesEnvName,
			value:    `{"Training": "labels = training"}`,
			expected: "JIRA_HOURS_CATEGORIES: every category name must start with a lowercase letter and hold only letters and digits",
		},
		"category with an empty query": {
			variable: hoursCategoriesEnvName,
			value:    `{"training": ""}`,
			expected: "JIRA_HOURS_CATEGORIES: category training has an empty query",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(map[string]string{test.variable: test.value}))

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrInvalidEnvVariable)
			require.EqualError(t, err, "invalid environment value: "+test.expected)
		})
	}

	t.Run("definitions merged over the defaults", func(t *testing.T) {
		setConfigEnv(t, withEnv(map[string]string{definitionsEnvName: `{"critical": "priority in (Highest, Critical)", "regression": "labels = regression"}`}))

		resolved, err := loadSettingsFromEnv()
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			"bug":        "issuetype = Bug",
			"open":       "statusCategory != Done",
			"critical":   "priority in (Highest, Critical)",
			"security":   "labels = security OR level is not EMPTY",
			"regression": "labels = regression",
		}, resolved.definitions)
		assert.Equal(t, "priority = Highest", defaultDefinitions["critical"], "the defaults are never changed")
	})
}

func TestLoadSettingsFromEnvInvalidValues(t *testing.T) {
	testCases := map[string]struct {
		variable string
		value    string
		expected string
	}{
		"url without scheme":       {urlEnvName, "example.atlassian.net", "JIRA_URL: must use https"},
		"url with credentials":     {urlEnvName, "https://someone:hunter2@example.atlassian.net", "JIRA_URL: must not carry credentials"},
		"url with a query":         {urlEnvName, "https://example.atlassian.net/?token=hunter2", "JIRA_URL: must not have a query"},
		"url with a fragment":      {urlEnvName, "https://example.atlassian.net/#hunter2", "JIRA_URL: must not have a fragment"},
		"url without host":         {urlEnvName, "https:///jira", "JIRA_URL: has no host"},
		"url that does not parse":  {urlEnvName, "https://example.atlassian.net/%zz", "JIRA_URL: is not a valid URL"},
		"lowercase project key":    {projectKeysEnvName, "PROJ,ops", "JIRA_PROJECT_KEYS: item 2 is not a project key: an uppercase letter followed by uppercase letters, digits or underscores"},
		"project key with a digit": {projectKeysEnvName, "9PROJ", "JIRA_PROJECT_KEYS: item 1 is not a project key: an uppercase letter followed by uppercase letters, digits or underscores"},
		"empty project key":        {projectKeysEnvName, "PROJ,,OPS", "JIRA_PROJECT_KEYS: item 2 is not a project key: an uppercase letter followed by uppercase letters, digits or underscores"},
		"duplicate project key":    {projectKeysEnvName, "PROJ,OPS, PROJ", "JIRA_PROJECT_KEYS: items 1 and 3 are the same project key"},
		"empty priority":           {prioritiesEnvName, "Highest,,Low", "JIRA_PRIORITIES: item 2 is empty"},
		"blank issues jql":         {issuesJQLEnvName, "   ", "JIRA_ISSUES_JQL must not be blank"},
		"empty issue field":        {issuesFieldsEnvName, "customfield_10010,", "JIRA_ISSUES_FIELDS: item 2 is empty"},
		"close day 0":              {hoursCloseDayEnvName, "0", "JIRA_HOURS_CLOSE_DAY must be between 1 and 28"},
		"close day 29":             {hoursCloseDayEnvName, "29", "JIRA_HOURS_CLOSE_DAY must be between 1 and 28"},
		"unknown time zone":        {hoursTimeZoneEnvName, "Mars/Olympus_Mons", "JIRA_HOURS_TIME_ZONE must be an IANA time zone"},
		"local time zone":          {hoursTimeZoneEnvName, "Local", "JIRA_HOURS_TIME_ZONE must be an IANA time zone"},
		"webhook path":             {webhookPathEnvName, "jira/webhook", "JIRA_WEBHOOK_PATH must start with /"},
		"recompute delay too short": {
			recomputeDelayEnvName, "4s", "JIRA_WEBHOOK_RECOMPUTE_DELAY must be between 5s and 15m0s",
		},
		"recompute delay too long": {
			recomputeDelayEnvName, "16m", "JIRA_WEBHOOK_RECOMPUTE_DELAY must be between 5s and 15m0s",
		},
		"http timeout zero":          {httpTimeoutEnvName, "0s", "JIRA_HTTP_TIMEOUT must be a positive duration"},
		"http timeout negative":      {httpTimeoutEnvName, "-5s", "JIRA_HTTP_TIMEOUT must be a positive duration"},
		"page size 0":                {pageSizeEnvName, "0", "JIRA_PAGE_SIZE must be between 1 and 5000"},
		"page size 5001":             {pageSizeEnvName, "5001", "JIRA_PAGE_SIZE must be between 1 and 5000"},
		"concurrency 0":              {maxConcurrencyEnvName, "0", "JIRA_MAX_CONCURRENCY must be between 1 and 16"},
		"concurrency 17":             {maxConcurrencyEnvName, "17", "JIRA_MAX_CONCURRENCY must be between 1 and 16"},
		"attempts 0":                 {retryMaxAttemptsEnvName, "0", "JIRA_RETRY_MAX_ATTEMPTS must be between 1 and 10"},
		"attempts 11":                {retryMaxAttemptsEnvName, "11", "JIRA_RETRY_MAX_ATTEMPTS must be between 1 and 10"},
		"negative retry wait":        {retryMaxWaitEnvName, "-1s", "JIRA_RETRY_MAX_WAIT must not be negative"},
		"page size not a number":     {pageSizeEnvName, "lots-of-items", "JIRA_PAGE_SIZE cannot be parsed"},
		"timeout not a duration":     {httpTimeoutEnvName, "thirty-seconds", "JIRA_HTTP_TIMEOUT cannot be parsed"},
		"hours enabled not a bool":   {"JIRA_HOURS_ENABLED", "maybe-later", "JIRA_HOURS_ENABLED cannot be parsed"},
		"close day not a number":     {hoursCloseDayEnvName, "fifth-day", "JIRA_HOURS_CLOSE_DAY cannot be parsed"},
		"recompute not a duration":   {recomputeDelayEnvName, "one-minute", "JIRA_WEBHOOK_RECOMPUTE_DELAY cannot be parsed"},
		"retry wait not a duration":  {retryMaxWaitEnvName, "one-minute", "JIRA_RETRY_MAX_WAIT cannot be parsed"},
		"attempts not a number":      {retryMaxAttemptsEnvName, "five-times", "JIRA_RETRY_MAX_ATTEMPTS cannot be parsed"},
		"concurrency not a number":   {maxConcurrencyEnvName, "four-workers", "JIRA_MAX_CONCURRENCY cannot be parsed"},
		"definitions secret in json": {definitionsEnvName, `{"critical": "summary ~ \"hunter2\"", }`, "JIRA_DEFINITIONS is not valid JSON"},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(map[string]string{test.variable: test.value}))

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrInvalidEnvVariable)
			require.EqualError(t, err, "invalid environment value: "+test.expected)
		})
	}

	t.Run("several values that do not parse are all named", func(t *testing.T) {
		setConfigEnv(t, withEnv(map[string]string{pageSizeEnvName: "many", httpTimeoutEnvName: "long"}))

		_, err := loadSettingsFromEnv()
		require.ErrorIs(t, err, ErrInvalidEnvVariable)
		require.EqualError(t, err, "invalid environment value: JIRA_HTTP_TIMEOUT, JIRA_PAGE_SIZE cannot be parsed")
	})
}

func TestConfigErrorsNeverHoldTheValue(t *testing.T) {
	const marker = "LEAKMARKER"

	testCases := map[string]map[string]string{
		"url credentials":         {urlEnvName: "https://" + marker + ":" + marker + "@example.atlassian.net"},
		"url query":               {urlEnvName: "https://example.atlassian.net/?q=" + marker},
		"url that cannot parse":   {urlEnvName: "https://example.atlassian.net/" + marker + "%zz"},
		"url over http":           {urlEnvName: "http://" + marker + ".example.com"},
		"auth method":             {authMethodEnvName: marker},
		"cloud id":                {authMethodEnvName: string(authMethodScopedToken), emailEnvName: "", cloudIDEnvName: marker},
		"cloud id with api token": {cloudIDEnvName: marker},
		"email with scoped token": {authMethodEnvName: string(authMethodScopedToken), emailEnvName: marker, cloudIDEnvName: testCloudID},
		"project key":             {projectKeysEnvName: "PROJ," + marker + "-1"},
		"definitions json":        {definitionsEnvName: `{"critical": "summary ~ ` + marker + `"`},
		"definitions type":        {definitionsEnvName: `{"critical": {"` + marker + `": 1}}`},
		"definition name":         {definitionsEnvName: `{"` + marker + `-x": "labels = a"}`},
		"definition query":        {definitionsEnvName: `{"critical": "${` + marker + `}"}`},
		"sla days":                {slaDaysEnvName: `{"` + marker + `": "` + marker + `"}`},
		"sla days zero":           {slaDaysEnvName: `{"` + marker + `": 0}`},
		"categories":              {hoursCategoriesEnvName: `{"` + marker + `": "labels = a"}`},
		"time zone":               {hoursTimeZoneEnvName: marker},
		"page size":               {pageSizeEnvName: marker},
		"timeout":                 {httpTimeoutEnvName: marker},
		"webhook path":            {webhookPathEnvName: marker},
		"priorities":              {prioritiesEnvName: marker + ",,"},
		"issue fields":            {issuesFieldsEnvName: marker + ", "},
		"missing token":           {tokenEnvName: "", urlEnvName: "https://example.atlassian.net/" + marker},
		"missing email":           {emailEnvName: "", urlEnvName: "https://example.atlassian.net/" + marker},
		"missing cloud id":        {authMethodEnvName: string(authMethodScopedToken), emailEnvName: "", urlEnvName: "https://example.atlassian.net/" + marker},
		"email with a colon":      {emailEnvName: marker + ":" + testEmail},
	}

	for name, overrides := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(overrides))

			_, err := NewSource()
			require.ErrorIs(t, err, ErrJiraSource)
			assert.NotContains(t, err.Error(), marker)
			assert.NotContains(t, err.Error(), testToken)
			assert.NotContains(t, err.Error(), testEmail)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	setConfigEnv(t, withEnv(map[string]string{maxConcurrencyEnvName: "2", pageSizeEnvName: "50"}))

	src, err := NewSource()
	require.NoError(t, err)
	assert.Equal(t, "example.atlassian.net", src.site.key)
	assert.Equal(t, []string{testProjectKey}, src.projectKeys)
	assert.Equal(t, 2, src.maxConcurrency)
	assert.Equal(t, 50, src.client.pageSize)

	setConfigEnv(t, withEnv(map[string]string{pageSizeEnvName: "0"}))
	_, err = NewSource()
	require.ErrorIs(t, err, ErrJiraSource)
	require.ErrorIs(t, err, ErrInvalidEnvVariable)
	require.EqualError(t, err, "jira source: invalid environment value: JIRA_PAGE_SIZE must be between 1 and 5000")
}

func TestConfigNeverPrintsTheCredentials(t *testing.T) {
	setConfigEnv(t, withEnv(map[string]string{webhookSecretEnvName: "example-secret"}))

	cfg, err := loadConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, testToken, cfg.Token.reveal())
	assert.Equal(t, testEmail, cfg.Email.reveal())
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		printed := fmt.Sprintf(verb, cfg)
		assert.NotContains(t, printed, testToken, verb)
		assert.NotContains(t, printed, testEmail, verb)
		assert.NotContains(t, printed, "example-secret", verb)
	}
}
