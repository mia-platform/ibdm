// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCredentialIsRedacted(t *testing.T) {
	t.Parallel()

	token := newCredential(testToken)

	formats := []string{"%s", "%v", "%+v", "%#v", "%q", "%x", "%X", "%d", "%10s", "%-10v"}
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			printed := fmt.Sprintf(format, token)
			assert.NotContains(t, printed, testToken)
			assert.Contains(t, printed, redactedText)
		})
	}

	t.Run("methods", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, redactedText, token.String())
		assert.Equal(t, redactedText, token.GoString())
		assert.Equal(t, redactedText, fmt.Sprint(token))
		assert.Equal(t, redactedText+"\n", fmt.Sprintln(token))
		assert.Equal(t, testToken, token.reveal())
	})

	t.Run("pointer", func(t *testing.T) {
		t.Parallel()

		assert.NotContains(t, fmt.Sprintf("%v %+v %#v", &token, &token, &token), testToken)
	})

	t.Run("json", func(t *testing.T) {
		t.Parallel()

		marshaled, err := json.Marshal(token)
		require.NoError(t, err)
		assert.JSONEq(t, `"[redacted]"`, string(marshaled))

		marshaled, err = json.Marshal(struct {
			Token credential `json:"token"`
		}{Token: token})
		require.NoError(t, err)
		assert.JSONEq(t, `{"token":"[redacted]"}`, string(marshaled))
	})

	t.Run("inside the settings", func(t *testing.T) {
		t.Parallel()

		for _, auth := range []authSettings{testAuth(), newScopedTokenAuth(testCloudID, token)} {
			s := newSettings(testCloudSiteURL, auth)
			printed := fmt.Sprintf("%v %+v %#v", s, s, s)
			assert.NotContains(t, printed, testToken)
			assert.NotContains(t, printed, testEmail)

			marshaled, err := json.Marshal(auth.token)
			require.NoError(t, err)
			assert.NotContains(t, string(marshaled), testToken)
			marshaled, err = json.Marshal(auth.email)
			require.NoError(t, err)
			assert.NotContains(t, string(marshaled), testEmail)
		}
	})

	t.Run("an email", func(t *testing.T) {
		t.Parallel()

		email := newCredential(testEmail)
		for _, format := range formats {
			assert.NotContains(t, fmt.Sprintf(format, email), testEmail, format)
		}
		assert.Equal(t, testEmail, email.reveal())
	})

	t.Run("inside an exported field", func(t *testing.T) {
		t.Parallel()

		printed := fmt.Sprintf("%v %+v %#v", struct{ Token credential }{Token: token}, struct{ Token credential }{Token: token}, struct{ Token credential }{Token: token})
		assert.NotContains(t, printed, testToken)
		assert.Contains(t, printed, redactedText)
	})
}

func TestCredentialIsEmpty(t *testing.T) {
	t.Parallel()

	assert.True(t, credential{}.isEmpty())
	assert.Empty(t, credential{}.reveal())
	assert.True(t, newCredential("").isEmpty())
	assert.False(t, newCredential(testToken).isEmpty())
}

func TestNewSettingsDefaults(t *testing.T) {
	t.Parallel()

	s := newSettings(testCloudSiteURL, testAuth(), testProjectKey)
	assert.Equal(t, testCloudSiteURL, s.siteURL)
	assert.Equal(t, defaultGatewayURL, s.gatewayURL)
	assert.Equal(t, authMethodAPIToken, s.auth.method)
	assert.Equal(t, testEmail, s.auth.email.reveal())
	assert.Equal(t, testToken, s.auth.token.reveal())
	assert.Equal(t, defaultHTTPTimeout, s.httpTimeout)
	assert.Equal(t, defaultPageSize, s.pageSize)
	assert.Equal(t, defaultMaxConcurrency, s.maxConcurrency)
	assert.Equal(t, retrySettings{maxAttempts: defaultRetryMaxAttempts, maxWait: defaultRetryMaxWait}, s.retry)
	assert.Equal(t, []string{testProjectKey}, s.projectKeys)
	assert.Equal(t, defaultDefinitions, s.definitions)
	assert.Equal(t, issueSettings{jql: defaultIssuesJQL}, s.issues)
	assert.Equal(t, []string{"Highest", "High", "Medium", "Low", "Lowest"}, s.priorities)
	assert.Empty(t, s.slaDays)
	require.NoError(t, s.validate())

	s.definitions["bug"] = "issuetype = Defect"
	assert.Equal(t, "issuetype = Bug", defaultDefinitions["bug"], "the defaults are copied, never shared")
}

func TestAuthConstructors(t *testing.T) {
	t.Parallel()

	apiToken := newAPITokenAuth(newCredential(testEmail), newCredential(testToken))
	assert.Equal(t, authMethodAPIToken, apiToken.method)
	assert.Equal(t, testEmail, apiToken.email.reveal())
	assert.Equal(t, testToken, apiToken.token.reveal())
	assert.Empty(t, apiToken.cloudID)

	scoped := newScopedTokenAuth(testCloudID, newCredential(testToken))
	assert.Equal(t, authMethodScopedToken, scoped.method)
	assert.Equal(t, testCloudID, scoped.cloudID)
	assert.Equal(t, testToken, scoped.token.reveal())
	assert.True(t, scoped.email.isEmpty())
}

func TestAPIRoot(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		siteURL    string
		gatewayURL string
		auth       authSettings
		expected   string
	}{
		"api token on the site": {
			siteURL:  testCloudSiteURL,
			auth:     testAuth(),
			expected: "https://example.atlassian.net/rest/api/2",
		},
		"api token on the site with trailing slash": {
			siteURL:  testCloudSiteURL + "/",
			auth:     testAuth(),
			expected: "https://example.atlassian.net/rest/api/2",
		},
		"scoped token on the gateway": {
			siteURL:    testCloudSiteURL,
			gatewayURL: defaultGatewayURL,
			auth:       newScopedTokenAuth(testCloudID, newCredential(testToken)),
			expected:   "https://api.atlassian.com/ex/jira/" + testCloudID + "/rest/api/2",
		},
		"scoped token on a gateway with trailing slash": {
			siteURL:    testCloudSiteURL,
			gatewayURL: "https://gateway.example.com/",
			auth:       newScopedTokenAuth(testCloudID, newCredential(testToken)),
			expected:   "https://gateway.example.com/ex/jira/" + testCloudID + "/rest/api/2",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newSettings(tc.siteURL, tc.auth, testProjectKey)
			if tc.gatewayURL != "" {
				s.gatewayURL = tc.gatewayURL
			}
			assert.Equal(t, tc.expected, s.apiRoot())
		})
	}
}

func TestAuthSettingsValidate(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		auth     authSettings
		expected string
	}{
		"api token without email":    {auth: newAPITokenAuth(credential{}, newCredential(testToken)), expected: "the email is empty"},
		"api token with empty email": {auth: newAPITokenAuth(newCredential(""), newCredential(testToken)), expected: "the email is empty"},
		"email with a colon": {
			auth:     newAPITokenAuth(newCredential("my-password:"+testEmail), newCredential(testToken)),
			expected: "the email must not contain a colon",
		},
		"api token without token":    {auth: newAPITokenAuth(newCredential(testEmail), credential{}), expected: "the API token is empty"},
		"scoped token without token": {auth: newScopedTokenAuth(testCloudID, newCredential("")), expected: "the API token is empty"},
		"scoped token without cloud id": {
			auth:     newScopedTokenAuth("", newCredential(testToken)),
			expected: "the cloud id must be a UUID",
		},
		"scoped token with a cloud id that is not a uuid": {
			auth:     newScopedTokenAuth("../my-password", newCredential(testToken)),
			expected: "the cloud id must be a UUID",
		},
		"unknown method": {
			auth:     authSettings{method: "my-password", token: newCredential(testToken)},
			expected: "the authentication method must be api-token or scoped-token",
		},
		"no method": {
			auth:     authSettings{token: newCredential(testToken)},
			expected: "the authentication method must be api-token or scoped-token",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.auth.validate()
			require.ErrorIs(t, err, ErrInvalidSettings)
			assert.Contains(t, err.Error(), tc.expected)
			assert.NotContains(t, err.Error(), testToken)
			assert.NotContains(t, err.Error(), testEmail)
			assert.NotContains(t, err.Error(), "my-password")
		})
	}

	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, testAuth().validate())
		require.NoError(t, newScopedTokenAuth(testCloudID, newCredential(testToken)).validate())
		require.NoError(t, newScopedTokenAuth("11111111-2222-3333-4444-55555555555A", newCredential(testToken)).validate(), "uppercase hex digits")
	})
}
