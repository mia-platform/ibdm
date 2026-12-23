// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sonarqube

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	testURL           = "https://sonarqube.example.com"
	testTokenValue    = "my-sonarqube-token"
	testWebhookSecret = "my-webhook-secret"
)

// allModes are the modes Validate is checked in when a rule applies to every mode.
var allModes = []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun}

// secretRef returns a secret.Ref holding value, as a plain string in a document decodes to.
func secretRef(t *testing.T, value string) secret.Ref {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	var ref secret.Ref
	require.NoError(t, json.Unmarshal(data, &ref))
	return ref
}

// testConfig returns a configuration with url, the token and the webhook secret, valid in every
// mode.
func testConfig(t *testing.T) Config {
	t.Helper()

	cfg := DefaultConfig()
	cfg.Connection.AuthMethod = AuthMethodToken
	cfg.Connection.Parameters.URL = testURL
	cfg.Connection.Secrets.Token = secretRef(t, testTokenValue)
	cfg.Webhook.Secret = secretRef(t, testWebhookSecret)
	return cfg
}

// decodeConfig decodes document, a source block without its type, over the defaults and resolves
// its secrets, as the configuration loader does.
func decodeConfig(t *testing.T, document string) Config {
	t.Helper()

	cfg := decodeConfigWithoutResolving(t, document)
	require.NoError(t, settings.ResolveSecrets(&cfg))
	return cfg
}

// decodeConfigWithoutResolving decodes document over the defaults without reading its secrets.
func decodeConfigWithoutResolving(t *testing.T, document string) Config {
	t.Helper()

	cfg := DefaultConfig()
	require.NoError(t, settings.DecodeStrict([]byte(document), &cfg))
	return cfg
}

// connectionDocument returns a source block whose connection has parameters as its parameters and
// the test token, with extra fields added to the source block.
func connectionDocument(parameters, extra string) string {
	if extra != "" {
		extra = ", " + extra
	}
	return `{"connection": {
		"authMethod": "token",
		"parameters": ` + parameters + `,
		"secrets": {"token": "` + testTokenValue + `"}
	}` + extra + `}`
}

// defaultAPISettings returns the API settings of a document with url set to testURL and nothing
// else.
func defaultAPISettings() apiSettings {
	return apiSettings{
		URL:           testURL,
		Token:         testTokenValue,
		HTTPTimeout:   30 * time.Second,
		IssueStatuses: "OPEN,CONFIRMED",
		MaxIssues:     20000,
		ProjectKeys:   []string{},
	}
}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		HTTPTimeout:   settings.Duration(30 * time.Second),
		IssueStatuses: []string{"OPEN", "CONFIRMED"},
		MaxIssues:     20000,
		SCM:           SCMConfig{Provider: "auto"},
		Webhook:       WebhookConfig{Path: "/sonarqube/webhook"},
	}, DefaultConfig())

	first := DefaultConfig()
	first.IssueStatuses[0] = "ACCEPTED"
	assert.Equal(t, []string{"OPEN", "CONFIRMED"}, DefaultConfig().IssueStatuses, "every call returns its own list")
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("my-file-token\n"), 0o600))
	tokenFileJSON, err := json.Marshal(tokenFile)
	require.NoError(t, err)

	withAPI := func(change func(*apiSettings)) apiSettings {
		api := defaultAPISettings()
		change(&api)
		return api
	}
	defaultWebhook := webhookSettings{WebhookPath: "/sonarqube/webhook"}
	defaultSCM := scmSettings{provider: providerAuto}

	testCases := map[string]struct {
		document         string
		expectedSettings sourceSettings
	}{
		"defaults": {
			document:         connectionDocument(`{"url": "https://sonarqube.example.com"}`, `"webhook": {"allowUnsigned": true}`),
			expectedSettings: sourceSettings{API: defaultAPISettings(), Webhook: webhookSettings{WebhookPath: "/sonarqube/webhook", AllowUnsigned: true}, SCM: defaultSCM},
		},
		"trailing slashes are trimmed from both urls": {
			document: connectionDocument(`{"url": "https://sonarqube.example.com//", "public-url": "https://sonar.example.com/"}`, ""),
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *apiSettings) { api.PublicURL = "https://sonar.example.com" }),
				Webhook: defaultWebhook,
				SCM:     defaultSCM,
			},
		},
		"context path is kept": {
			document: connectionDocument(`{"url": "http://sonarqube.example.com:9000/sonar/"}`, ""),
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *apiSettings) { api.URL = "http://sonarqube.example.com:9000/sonar" }),
				Webhook: defaultWebhook,
				SCM:     defaultSCM,
			},
		},
		"issue statuses are joined with commas": {
			document: connectionDocument(`{"url": "https://sonarqube.example.com"}`, `"issueStatuses": ["OPEN", "CONFIRMED", "ACCEPTED", "FALSE_POSITIVE"]`),
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *apiSettings) { api.IssueStatuses = "OPEN,CONFIRMED,ACCEPTED,FALSE_POSITIVE" }),
				Webhook: defaultWebhook,
				SCM:     defaultSCM,
			},
		},
		"project keys are trimmed and blank ones dropped": {
			document: connectionDocument(`{"url": "https://sonarqube.example.com"}`, `"projectKeys": [" first", "second ", "  ", "first"]`),
			expectedSettings: sourceSettings{
				API:     withAPI(func(api *apiSettings) { api.ProjectKeys = []string{"first", "second", "first"} }),
				Webhook: defaultWebhook,
				SCM:     defaultSCM,
			},
		},
		"every setting and registry metadata": {
			document: `{
				"connection": {
					"id": "019f1cb8-0000-7000-8000-000000000001",
					"name": "sonarqube-my-org",
					"title": "SonarQube of my-org",
					"description": "The SonarQube server of my-org",
					"template": "019f1cb8-0000-7000-8000-000000000002",
					"authMethod": "token",
					"parameters": {"url": "http://sonarqube.internal.example.com:9000", "public-url": "https://sonarqube.example.com"},
					"secrets": {"token": {"type": "file", "path": ` + string(tokenFileJSON) + `}}
				},
				"httpTimeout": "15s",
				"issueStatuses": ["OPEN", "ACCEPTED"],
				"newCodeOnly": true,
				"maxIssues": 50,
				"projectKeys": ["my-project", "my-other-project"],
				"scm": {"provider": "custom", "urlTemplate": "{repo}/files/{ref}/{path}?highlight={line}"},
				"webhook": {"path": "/webhook/custom", "secret": "my-webhook-secret", "allowUnsigned": true}
			}`,
			expectedSettings: sourceSettings{
				API: apiSettings{
					URL:           "http://sonarqube.internal.example.com:9000",
					PublicURL:     "https://sonarqube.example.com",
					Token:         "my-file-token",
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
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, tc.document)
			for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync} {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}
			assert.Equal(t, tc.expectedSettings, cfg.resolve())
		})
	}
}

func TestConfigResolveSCMProvider(t *testing.T) {
	t.Parallel()

	for name, expected := range map[string]provider{
		"auto":             providerAuto,
		"gitlab":           providerGitLab,
		"github":           providerGitHub,
		"bitbucket":        providerBitbucket,
		"bitbucket-server": providerBitbucketServer,
		"azure-devops":     providerAzureDevOps,
		"custom":           providerCustom,
		"none":             providerNone,
	} {
		cfg := testConfig(t)
		cfg.SCM.Provider = name
		require.NoError(t, cfg.Validate(settings.ModeRun), name)
		assert.Equal(t, expected, cfg.resolve().SCM.provider, name)
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	modify := func(change func(*Config)) Config {
		cfg := testConfig(t)
		change(&cfg)
		return cfg
	}
	urlError := func(path, message string) []settings.FieldError {
		return []settings.FieldError{{Path: "/source/connection/parameters/" + path, Message: message}}
	}
	apiRootError := func(path string) []settings.FieldError {
		return urlError(path, "must be the root URL of the server, not of its Web API")
	}
	withURL := func(rawURL string) Config {
		return modify(func(cfg *Config) { cfg.Connection.Parameters.URL = rawURL })
	}
	withPublicURL := func(rawURL string) Config {
		return modify(func(cfg *Config) { cfg.Connection.Parameters.PublicURL = rawURL })
	}
	timeoutError := []settings.FieldError{{Path: "/source/httpTimeout", Message: "must be a positive duration"}}
	maxIssuesError := []settings.FieldError{{Path: "/source/maxIssues", Message: "must be at least 1"}}
	providerError := []settings.FieldError{{
		Path:    "/source/scm/provider",
		Message: "must be one of auto, gitlab, github, bitbucket, bitbucket-server, azure-devops, custom or none",
	}}

	testCases := map[string]struct {
		config         Config
		expectedErrors []settings.FieldError
	}{
		"valid": {
			config: testConfig(t),
		},
		"nothing set but unsigned deliveries allowed": {
			config: Config{Webhook: WebhookConfig{AllowUnsigned: true}},
			expectedErrors: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "must be token"},
				{Path: "/source/connection/parameters/url", Message: "required"},
				{Path: "/source/connection/secrets/token", Message: "required"},
				{Path: "/source/httpTimeout", Message: "must be a positive duration"},
				{Path: "/source/maxIssues", Message: "must be at least 1"},
			},
		},
		"unknown method": {
			config:         modify(func(cfg *Config) { cfg.Connection.AuthMethod = "pat" }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/authMethod", Message: "must be token"}},
		},
		"missing token": {
			config:         modify(func(cfg *Config) { cfg.Connection.Secrets.Token = secret.Ref{} }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/token", Message: "required"}},
		},
		"empty token": {
			config:         modify(func(cfg *Config) { cfg.Connection.Secrets.Token = secretRef(t, "") }),
			expectedErrors: []settings.FieldError{{Path: "/source/connection/secrets/token", Message: "required"}},
		},
		"url with a context path":           {config: withURL("https://sonarqube.example.com/sonar")},
		"url with an explicit port":         {config: withURL("http://sonarqube.example.com:9000")},
		"url without scheme":                {config: withURL("sonarqube.example.com"), expectedErrors: urlError("url", "must use the http or https scheme")},
		"url with a non-http scheme":        {config: withURL("ftp://sonarqube.example.com"), expectedErrors: urlError("url", "must use the http or https scheme")},
		"url without host":                  {config: withURL("https:///sonar"), expectedErrors: urlError("url", "must include a host")},
		"url with user information":         {config: withURL("https://someone@sonarqube.example.com"), expectedErrors: urlError("url", "must not include user information")},
		"url with a query":                  {config: withURL("https://sonarqube.example.com?a=b"), expectedErrors: urlError("url", "must not include a query or a fragment")},
		"url with a fragment":               {config: withURL("https://sonarqube.example.com#top"), expectedErrors: urlError("url", "must not include a query or a fragment")},
		"unparsable url":                    {config: withURL("https://sonarqube.example.com:port"), expectedErrors: urlError("url", "not a valid URL")},
		"url of the web api":                {config: withURL("https://sonarqube.example.com/api"), expectedErrors: apiRootError("url")},
		"url of the web api with a slash":   {config: withURL("https://sonarqube.example.com/api/"), expectedErrors: apiRootError("url")},
		"url of the web api below a path":   {config: withURL("https://sonarqube.example.com/sonarqube/api"), expectedErrors: apiRootError("url")},
		"url of the web api in upper case":  {config: withURL("https://sonarqube.example.com/API"), expectedErrors: apiRootError("url")},
		"url below the web api":             {config: withURL("https://sonarqube.example.com/api/issues"), expectedErrors: apiRootError("url")},
		"invalid url of the web api":        {config: withURL("https://someone@sonarqube.example.com/api"), expectedErrors: urlError("url", "must not include user information")},
		"url with the sonarqube path":       {config: withURL("https://sonarqube.example.com/sonarqube")},
		"url with a path starting with api": {config: withURL("https://sonarqube.example.com/apis")},
		"url with a path starting with ap":  {config: withURL("https://sonarqube.example.com/application")},
		"public url":                        {config: withPublicURL("https://sonar.example.com/")},
		"public url with a script scheme":   {config: withPublicURL("javascript:alert(1)"), expectedErrors: urlError("public-url", "must use the http or https scheme")},
		"public url without host":           {config: withPublicURL("https://"), expectedErrors: urlError("public-url", "must include a host")},
		"public url with user information":  {config: withPublicURL("https://someone@sonar.example.com"), expectedErrors: urlError("public-url", "must not include user information")},
		"public url with a query":           {config: withPublicURL("https://sonar.example.com?a=b"), expectedErrors: urlError("public-url", "must not include a query or a fragment")},
		"public url of the web api":         {config: withPublicURL("https://sonar.example.com/sonarqube/api/"), expectedErrors: apiRootError("public-url")},
		"public url below the web api":      {config: withPublicURL("https://sonar.example.com/api/issues"), expectedErrors: apiRootError("public-url")},
		"public url with a context path":    {config: withPublicURL("https://sonar.example.com/sonarqube")},
		"unparsable public url":             {config: withPublicURL("https://sonar.example.com:port"), expectedErrors: urlError("public-url", "not a valid URL")},
		"zero http timeout":                 {config: modify(func(cfg *Config) { cfg.HTTPTimeout = 0 }), expectedErrors: timeoutError},
		"negative http timeout":             {config: modify(func(cfg *Config) { cfg.HTTPTimeout = settings.Duration(-time.Second) }), expectedErrors: timeoutError},
		"max issues of 1":                   {config: modify(func(cfg *Config) { cfg.MaxIssues = 1 })},
		"zero max issues":                   {config: modify(func(cfg *Config) { cfg.MaxIssues = 0 }), expectedErrors: maxIssuesError},
		"negative max issues":               {config: modify(func(cfg *Config) { cfg.MaxIssues = -1 }), expectedErrors: maxIssuesError},
		"unknown scm provider":              {config: modify(func(cfg *Config) { cfg.SCM.Provider = "unknown-forge" }), expectedErrors: providerError},
		"forgiving scm provider spelling":   {config: modify(func(cfg *Config) { cfg.SCM.Provider = "Bitbucket_Server" })},
		"empty scm provider means auto":     {config: modify(func(cfg *Config) { cfg.SCM.Provider = "" })},
		"custom provider without template":  {config: modify(func(cfg *Config) { cfg.SCM.Provider = "custom" })},
		"empty issue statuses":              {config: modify(func(cfg *Config) { cfg.IssueStatuses = nil })},
		"webhook path not checked":          {config: modify(func(cfg *Config) { cfg.Webhook.Path = "sonarqube/webhook" })},
		"secret and unsigned allowed":       {config: modify(func(cfg *Config) { cfg.Webhook.AllowUnsigned = true })},
		"no secret but unsigned is allowed": {config: modify(func(cfg *Config) { cfg.Webhook = WebhookConfig{Path: DefaultWebhookPath, AllowUnsigned: true} })},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range allModes {
				err := tc.config.Validate(mode)
				if tc.expectedErrors == nil {
					require.NoError(t, err, "mode %q", mode)
					continue
				}
				require.Error(t, err)
				assert.Equal(t, tc.expectedErrors, settings.FieldErrors(err), "errors name the fields in mode %q", mode)
				assert.NotContains(t, err.Error(), testTokenValue, "errors never contain a secret")
				assert.NotContains(t, err.Error(), "example.com", "errors never contain a value")
			}
		})
	}
}

func TestConfigValidateWebhookSecret(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	cfg.Webhook.Secret = secret.Ref{}

	for _, mode := range []settings.Mode{settings.ModeNone, settings.ModeSync} {
		require.NoError(t, cfg.Validate(mode), "the webhook secret is not needed in mode %q", mode)
	}

	err := cfg.Validate(settings.ModeRun)
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/webhook/secret", Message: "required in run mode unless allowUnsigned is true"},
	}, settings.FieldErrors(err))

	cfg.Webhook.Secret = secretRef(t, "")
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/webhook/secret", Message: "required in run mode unless allowUnsigned is true"},
	}, settings.FieldErrors(cfg.Validate(settings.ModeRun)), "an empty secret is no secret")

	cfg.Webhook.AllowUnsigned = true
	require.NoError(t, cfg.Validate(settings.ModeRun), "unsigned deliveries are allowed")
}

func TestConfigValidateErrorKinds(t *testing.T) {
	t.Parallel()

	missing := DefaultConfig().Validate(settings.ModeSync)
	require.ErrorIs(t, missing, settings.ErrMissingSetting)
	require.ErrorIs(t, missing, settings.ErrInvalidSetting, "an unknown authentication method is an invalid setting")

	cfg := testConfig(t)
	cfg.MaxIssues = 0
	invalid := cfg.Validate(settings.ModeSync)
	require.ErrorIs(t, invalid, settings.ErrInvalidSetting)
	assert.NotErrorIs(t, invalid, settings.ErrMissingSetting)
}

func TestConfigValidateUnresolvedSecret(t *testing.T) {
	t.Parallel()

	cfg := decodeConfigWithoutResolving(t, `{
		"connection": {
			"authMethod": "token",
			"parameters": {"url": "https://sonarqube.example.com"},
			"secrets": {"token": {"type": "file", "path": "/var/run/secrets/ibdm/sonarqube-token"}}
		},
		"webhook": {"secret": {"type": "env", "key": "MY_WEBHOOK_SECRET"}}
	}`)

	err := cfg.Validate(settings.ModeRun)
	assert.Equal(t, []settings.FieldError{
		{Path: "/source/connection/secrets/token", Message: "required"},
		{Path: "/source/webhook/secret", Message: "required in run mode unless allowUnsigned is true"},
	}, settings.FieldErrors(err), "a reference not resolved has no value")
	assert.NotContains(t, err.Error(), "/var/run/secrets", "errors never contain a reference")
	assert.NotContains(t, err.Error(), "MY_WEBHOOK_SECRET", "errors never contain a reference")
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	for _, document := range []string{
		`{"connection": {"authMethod": "token", "parameters": {"base-url": "https://sonarqube.example.com"}}}`,
		`{"connection": {"authMethod": "token", "secrets": {"api-token": "my-sonarqube-token"}}}`,
		`{"scm": {"template": "{repo}"}}`,
		`{"webhook": {"token": "my-webhook-secret"}}`,
		`{"pageSize": 100}`,
	} {
		cfg := DefaultConfig()
		require.Error(t, settings.DecodeStrict([]byte(document), &cfg), document)
	}
}

func TestMissingSecretError(t *testing.T) {
	t.Parallel()

	err := missingSecretError()
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	assert.EqualError(t, err, "missing setting: /source/webhook/secret: required in run mode unless allowUnsigned is true", "a document names the field")
}

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("from a document", func(t *testing.T) {
		t.Parallel()

		cfg := decodeConfig(t, connectionDocument(
			`{"url": "https://sonarqube.example.com/sonar/", "public-url": "https://sonar.example.com/"}`,
			`"httpTimeout": "15s", "issueStatuses": ["OPEN", "ACCEPTED"], "newCodeOnly": true, "maxIssues": 50`,
		))

		src, err := NewSource(cfg)
		require.NoError(t, err)
		assert.Equal(t, "https://sonarqube.example.com/sonar", src.client.baseURL)
		assert.Equal(t, testTokenValue, src.client.token)
		assert.Equal(t, "OPEN,ACCEPTED", src.client.issueStatuses)
		assert.True(t, src.client.newCodeOnly)
		assert.Equal(t, 50, src.client.maxIssues)
		assert.Equal(t, 15*time.Second, src.client.httpClient.Timeout)
		assert.Equal(t, "https://sonar.example.com", src.publicURL("https://ignored.example.com"))

		_, err = src.GetWebhook(t.Context(), issueTypes, nil)
		require.ErrorIs(t, err, ErrSonarQubeSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.EqualError(t, err, "sonarqube source: missing setting: /source/webhook/secret: required in run mode unless allowUnsigned is true")
	})

	t.Run("without a public url the links follow the delivery", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(testConfig(t))
		require.NoError(t, err)
		assert.Equal(t, "https://sonar.example.com", src.publicURL("https://sonar.example.com/"))

		webhook, err := src.GetWebhook(t.Context(), issueTypes, nil)
		require.NoError(t, err)
		assert.Equal(t, "/sonarqube/webhook", webhook.Path)
	})

	t.Run("an invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t)
		cfg.Connection.Parameters.URL = "ftp://sonarqube.example.com"
		src, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrSonarQubeSource)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.EqualError(t, err, "sonarqube source: invalid setting: /source/connection/parameters/url: must use the http or https scheme")
		assert.Nil(t, src)
	})
}
