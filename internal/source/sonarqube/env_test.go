// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sonarqube

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sonarqubeEnvNames are the variables settingsFromEnv reads.
var sonarqubeEnvNames = []string{
	"SONARQUBE_URL",
	"SONARQUBE_PUBLIC_URL",
	"SONARQUBE_TOKEN",
	"SONARQUBE_HTTP_TIMEOUT",
	"SONARQUBE_ISSUE_STATUSES",
	"SONARQUBE_NEW_CODE_ONLY",
	"SONARQUBE_MAX_ISSUES",
	"SONARQUBE_PROJECT_KEYS",
	"SONARQUBE_SCM_PROVIDER",
	"SONARQUBE_SCM_URL_TEMPLATE",
	"SONARQUBE_WEBHOOK_PATH",
	"SONARQUBE_WEBHOOK_SECRET",
	"SONARQUBE_WEBHOOK_ALLOW_UNSIGNED",
}

// missingSecretEnvMessage is the error GetWebhook returns on the environment when neither a
// webhook secret nor unsigned deliveries are configured.
const missingSecretEnvMessage = "missing environment variable: SONARQUBE_WEBHOOK_SECRET (or set SONARQUBE_WEBHOOK_ALLOW_UNSIGNED=true to accept unauthenticated deliveries)"

// setSonarqubeEnv removes the variables settingsFromEnv reads, then sets vars, so that variables
// set outside the test do not change its result. The variables are removed rather than emptied,
// so that each case sets exactly the variables it lists; t.Setenv restores them when the test
// ends.
func setSonarqubeEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range sonarqubeEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

// requiredSonarqubeEnv returns the variables that must be set, with vars added to them.
func requiredSonarqubeEnv(vars map[string]string) map[string]string {
	all := map[string]string{
		"SONARQUBE_URL":   testURL,
		"SONARQUBE_TOKEN": testTokenValue,
	}
	for name, value := range vars {
		all[name] = value
	}
	return all
}

// withoutMissingSecret returns cfg without the error GetWebhook returns when no webhook secret is
// configured, so that settings can be compared with ==.
func withoutMissingSecret(cfg sourceSettings) sourceSettings {
	cfg.Webhook.missingSecret = nil
	return cfg
}

func TestSettingsFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	withAPI := func(change func(*apiSettings)) apiSettings {
		api := defaultAPISettings()
		change(&api)
		return api
	}
	defaultWebhook := webhookSettings{WebhookPath: "/sonarqube/webhook"}
	defaultSCM := scmSettings{provider: providerAuto}
	defaults := sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook, SCM: defaultSCM}

	testCases := map[string]struct {
		envVars          map[string]string
		expectedSettings sourceSettings
	}{
		"required variables use the defaults": {
			envVars:          requiredSonarqubeEnv(nil),
			expectedSettings: defaults,
		},
		"every variable set": {
			envVars: requiredSonarqubeEnv(map[string]string{
				"SONARQUBE_URL":                    "http://sonarqube.internal.example.com:9000/",
				"SONARQUBE_PUBLIC_URL":             "https://sonarqube.example.com/",
				"SONARQUBE_HTTP_TIMEOUT":           "15s",
				"SONARQUBE_ISSUE_STATUSES":         "OPEN,ACCEPTED",
				"SONARQUBE_NEW_CODE_ONLY":          "true",
				"SONARQUBE_MAX_ISSUES":             "50",
				"SONARQUBE_PROJECT_KEYS":           "my-project, my-other-project,,",
				"SONARQUBE_SCM_PROVIDER":           "custom",
				"SONARQUBE_SCM_URL_TEMPLATE":       "{repo}/files/{ref}/{path}?highlight={line}",
				"SONARQUBE_WEBHOOK_PATH":           "/webhook/custom",
				"SONARQUBE_WEBHOOK_SECRET":         testWebhookSecret,
				"SONARQUBE_WEBHOOK_ALLOW_UNSIGNED": "true",
			}),
			expectedSettings: sourceSettings{
				API: apiSettings{
					URL:           "http://sonarqube.internal.example.com:9000",
					PublicURL:     "https://sonarqube.example.com",
					Token:         testTokenValue,
					HTTPTimeout:   15 * time.Second,
					IssueStatuses: "OPEN,ACCEPTED",
					NewCodeOnly:   true,
					MaxIssues:     50,
					ProjectKeys:   []string{"my-project", "my-other-project"},
				},
				Webhook: webhookSettings{WebhookPath: "/webhook/custom", WebhookSecret: testWebhookSecret, AllowUnsigned: true},
				SCM:     scmSettings{provider: providerCustom, urlTemplate: "{repo}/files/{ref}/{path}?highlight={line}"},
			},
		},
		"issue statuses are passed as they are": {
			envVars:          requiredSonarqubeEnv(map[string]string{"SONARQUBE_ISSUE_STATUSES": " OPEN,,CONFIRMED"}),
			expectedSettings: sourceSettings{API: withAPI(func(api *apiSettings) { api.IssueStatuses = " OPEN,,CONFIRMED" }), Webhook: defaultWebhook, SCM: defaultSCM},
		},
		"empty issue statuses use the default": {
			envVars:          requiredSonarqubeEnv(map[string]string{"SONARQUBE_ISSUE_STATUSES": ""}),
			expectedSettings: defaults,
		},
		"duplicate project keys are kept": {
			envVars:          requiredSonarqubeEnv(map[string]string{"SONARQUBE_PROJECT_KEYS": "first,first"}),
			expectedSettings: sourceSettings{API: withAPI(func(api *apiSettings) { api.ProjectKeys = []string{"first", "first"} }), Webhook: defaultWebhook, SCM: defaultSCM},
		},
		"forgiving scm provider spelling": {
			envVars:          requiredSonarqubeEnv(map[string]string{"SONARQUBE_SCM_PROVIDER": "Bitbucket_Server"}),
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: defaultWebhook, SCM: scmSettings{provider: providerBitbucketServer}},
		},
		"url with user information and a query is accepted": {
			envVars:          requiredSonarqubeEnv(map[string]string{"SONARQUBE_URL": "https://someone@sonarqube.example.com?a=b"}),
			expectedSettings: sourceSettings{API: withAPI(func(api *apiSettings) { api.URL = "https://someone@sonarqube.example.com?a=b" }), Webhook: defaultWebhook, SCM: defaultSCM},
		},
		"zero http timeout is accepted": {
			envVars:          requiredSonarqubeEnv(map[string]string{"SONARQUBE_HTTP_TIMEOUT": "0s"}),
			expectedSettings: sourceSettings{API: withAPI(func(api *apiSettings) { api.HTTPTimeout = 0 }), Webhook: defaultWebhook, SCM: defaultSCM},
		},
		"webhook path without leading slash is accepted": {
			envVars:          requiredSonarqubeEnv(map[string]string{"SONARQUBE_WEBHOOK_PATH": "sonarqube/webhook"}),
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: webhookSettings{WebhookPath: "sonarqube/webhook"}, SCM: defaultSCM},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setSonarqubeEnv(t, tc.envVars)

			cfg, err := settingsFromEnv()
			require.NoError(t, err)
			assert.Equal(t, tc.expectedSettings, withoutMissingSecret(cfg))
			require.ErrorIs(t, cfg.Webhook.missingSecretError(), ErrMissingEnvVariable)
			assert.EqualError(t, cfg.Webhook.missingSecretError(), missingSecretEnvMessage)
		})
	}
}

func TestSettingsFromEnvErrors(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		envVars     map[string]string
		expectedErr error
		expectedMsg string
	}{
		"nothing set returns every missing variable": {
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: SONARQUBE_URL, SONARQUBE_TOKEN",
		},
		"missing SONARQUBE_URL": {
			envVars:     map[string]string{"SONARQUBE_TOKEN": testTokenValue},
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: SONARQUBE_URL",
		},
		"empty SONARQUBE_TOKEN": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_TOKEN": ""}),
			expectedErr: ErrMissingEnvVariable,
			expectedMsg: "missing environment variable: SONARQUBE_TOKEN",
		},
		"url without scheme": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_URL": "sonarqube.example.com"}),
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: `invalid environment value: SONARQUBE_URL must be an absolute http or https URL, got "sonarqube.example.com"`,
		},
		"url with a non-http scheme": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_URL": "ftp://sonarqube.example.com"}),
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: `invalid environment value: SONARQUBE_URL must be an absolute http or https URL, got "ftp://sonarqube.example.com"`,
		},
		"unparsable url": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_URL": "https://sonarqube.example.com:port"}),
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: `invalid environment value: SONARQUBE_URL is not a valid URL: parse "https://sonarqube.example.com:port": invalid port ":port" after host`,
		},
		"invalid public url": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_PUBLIC_URL": "javascript:alert(1)"}),
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: `invalid environment value: SONARQUBE_PUBLIC_URL must be an absolute http or https URL, got "javascript:alert(1)"`,
		},
		"max issues too small": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_MAX_ISSUES": "0"}),
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: "invalid environment value: SONARQUBE_MAX_ISSUES must be at least 1, got 0",
		},
		"unknown scm provider": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_SCM_PROVIDER": "unknown-forge"}),
			expectedErr: ErrInvalidEnvVariable,
			expectedMsg: `invalid environment value: SONARQUBE_SCM_PROVIDER "unknown-forge" is not one of auto, gitlab, github, bitbucket, bitbucket-server, azure-devops, custom, none`,
		},
		"unparsable timeout": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_HTTP_TIMEOUT": "soon"}),
			expectedMsg: `env: parse error on field "HTTPTimeout" of type "time.Duration": unable to parse duration: time: invalid duration "soon"`,
		},
		"unparsable allow unsigned": {
			envVars:     requiredSonarqubeEnv(map[string]string{"SONARQUBE_WEBHOOK_ALLOW_UNSIGNED": "maybe"}),
			expectedMsg: `env: parse error on field "AllowUnsigned" of type "bool": strconv.ParseBool: parsing "maybe": invalid syntax`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setSonarqubeEnv(t, tc.envVars)

			_, err := settingsFromEnv()
			require.Error(t, err)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
			}
			assert.EqualError(t, err, tc.expectedMsg)
			assert.NotContains(t, err.Error(), testTokenValue)
		})
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("valid configuration", func(t *testing.T) {
		setSonarqubeEnv(t, requiredSonarqubeEnv(map[string]string{
			"SONARQUBE_URL":          "https://sonarqube.example.com/sonar/",
			"SONARQUBE_HTTP_TIMEOUT": "15s",
		}))

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, "https://sonarqube.example.com/sonar", src.client.baseURL)
		assert.Equal(t, 15*time.Second, src.client.httpClient.Timeout)

		_, err = src.GetWebhook(t.Context(), issueTypes, nil)
		require.ErrorIs(t, err, ErrSonarQubeSource)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		assert.EqualError(t, err, "sonarqube source: "+missingSecretEnvMessage)
	})

	t.Run("unsigned deliveries allowed", func(t *testing.T) {
		setSonarqubeEnv(t, requiredSonarqubeEnv(map[string]string{"SONARQUBE_WEBHOOK_ALLOW_UNSIGNED": "true"}))

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		webhook, err := src.GetWebhook(t.Context(), issueTypes, nil)
		require.NoError(t, err)
		assert.Equal(t, "/sonarqube/webhook", webhook.Path)
	})

	t.Run("missing variables", func(t *testing.T) {
		setSonarqubeEnv(t, nil)

		src, err := NewSourceFromEnv()
		require.ErrorIs(t, err, ErrSonarQubeSource)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		assert.EqualError(t, err, "sonarqube source: missing environment variable: SONARQUBE_URL, SONARQUBE_TOKEN")
		assert.Nil(t, src)
	})

	t.Run("invalid variable", func(t *testing.T) {
		setSonarqubeEnv(t, requiredSonarqubeEnv(map[string]string{"SONARQUBE_MAX_ISSUES": "-1"}))

		src, err := NewSourceFromEnv()
		require.ErrorIs(t, err, ErrSonarQubeSource)
		require.ErrorIs(t, err, ErrInvalidEnvVariable)
		assert.EqualError(t, err, "sonarqube source: invalid environment value: SONARQUBE_MAX_ISSUES must be at least 1, got -1")
		assert.Nil(t, src)
	})
}

// TestDocumentMatchesEnv checks that a document holding the values of the variables gives the
// source the same settings, so that items and their links do not change.
func TestDocumentMatchesEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	setSonarqubeEnv(t, map[string]string{
		"SONARQUBE_URL":                    "http://sonarqube.internal.example.com:9000/sonar/",
		"SONARQUBE_PUBLIC_URL":             "https://sonarqube.example.com/sonar/",
		"SONARQUBE_TOKEN":                  testTokenValue,
		"SONARQUBE_HTTP_TIMEOUT":           "15s",
		"SONARQUBE_ISSUE_STATUSES":         "OPEN,CONFIRMED,ACCEPTED",
		"SONARQUBE_NEW_CODE_ONLY":          "true",
		"SONARQUBE_MAX_ISSUES":             "50",
		"SONARQUBE_PROJECT_KEYS":           "my-project, my-other-project",
		"SONARQUBE_SCM_PROVIDER":           "gitlab",
		"SONARQUBE_SCM_URL_TEMPLATE":       "{repo}/-/blob/{ref}/{path}#L{line}",
		"SONARQUBE_WEBHOOK_PATH":           "/webhook/custom",
		"SONARQUBE_WEBHOOK_SECRET":         testWebhookSecret,
		"SONARQUBE_WEBHOOK_ALLOW_UNSIGNED": "false",
	})
	fromEnv, err := settingsFromEnv()
	require.NoError(t, err)

	fromDocument := decodeConfig(t, `{
		"connection": {
			"authMethod": "token",
			"parameters": {"url": "http://sonarqube.internal.example.com:9000/sonar/", "public-url": "https://sonarqube.example.com/sonar/"},
			"secrets": {"token": "`+testTokenValue+`"}
		},
		"httpTimeout": "15s",
		"issueStatuses": ["OPEN", "CONFIRMED", "ACCEPTED"],
		"newCodeOnly": true,
		"maxIssues": 50,
		"projectKeys": ["my-project", "my-other-project"],
		"scm": {"provider": "gitlab", "urlTemplate": "{repo}/-/blob/{ref}/{path}#L{line}"},
		"webhook": {"path": "/webhook/custom", "secret": "`+testWebhookSecret+`", "allowUnsigned": false}
	}`)

	assert.Equal(t, withoutMissingSecret(fromEnv), fromDocument.resolve())
}
