// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scopedTokenEnv returns the required variables of the scoped-token method with fictional values.
func scopedTokenEnv(overrides map[string]string) map[string]string {
	vars := withEnv(map[string]string{
		authMethodEnvName: string(authMethodScopedToken),
		emailEnvName:      "",
		cloudIDEnvName:    testCloudID,
	})
	maps.Copy(vars, overrides)
	return vars
}

func TestLoadSettingsFromEnvAuthMethod(t *testing.T) {
	testCases := map[string]struct {
		vars            map[string]string
		expectedAuth    authSettings
		expectedAPIRoot string
	}{
		"api token by default": {
			vars:            requiredEnv(),
			expectedAuth:    testAuth(),
			expectedAPIRoot: testCloudSiteURL + "/rest/api/2",
		},
		"api token chosen": {
			vars:            withEnv(map[string]string{authMethodEnvName: "api-token"}),
			expectedAuth:    testAuth(),
			expectedAPIRoot: testCloudSiteURL + "/rest/api/2",
		},
		"scoped token": {
			vars:            scopedTokenEnv(nil),
			expectedAuth:    newScopedTokenAuth(testCloudID, newCredential(testToken)),
			expectedAPIRoot: "https://api.atlassian.com/ex/jira/" + testCloudID + "/rest/api/2",
		},
		"scoped token with surrounding whitespace": {
			vars:            scopedTokenEnv(map[string]string{authMethodEnvName: " scoped-token ", cloudIDEnvName: " " + testCloudID + "\n"}),
			expectedAuth:    newScopedTokenAuth(testCloudID, newCredential(testToken)),
			expectedAPIRoot: "https://api.atlassian.com/ex/jira/" + testCloudID + "/rest/api/2",
		},
		"scoped token with an uppercase cloud id": {
			vars:            scopedTokenEnv(map[string]string{cloudIDEnvName: "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"}),
			expectedAuth:    newScopedTokenAuth("AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE", newCredential(testToken)),
			expectedAPIRoot: "https://api.atlassian.com/ex/jira/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE/rest/api/2",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, test.vars)

			resolved, err := loadSettingsFromEnv()
			require.NoError(t, err)
			assert.Equal(t, test.expectedAuth, resolved.auth)
			assert.Equal(t, test.expectedAPIRoot, resolved.apiRoot())
			assert.Equal(t, testCloudSiteURL, resolved.siteURL, "the site URL is the site URL with both methods")
		})
	}
}

func TestNewSourceFromEnvScopedToken(t *testing.T) {
	setConfigEnv(t, scopedTokenEnv(nil))

	src, err := NewSource()
	require.NoError(t, err)
	assert.Equal(t, "example.atlassian.net", src.site.key, "the site is identified by the site URL, not by the gateway")
	assert.Equal(t, testCloudSiteURL, src.site.url)
}

func TestLoadSettingsFromEnvAuthMethodRefused(t *testing.T) {
	testCases := map[string]string{
		"unknown method":         "oauth",
		"method in another case": "Scoped-Token",
		"method with a typo":     "api_token",
	}

	for name, value := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(map[string]string{authMethodEnvName: value}))

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrInvalidEnvVariable)
			require.EqualError(t, err, "invalid environment value: JIRA_AUTH_METHOD must be api-token or scoped-token")
		})
	}
}

func TestLoadSettingsFromEnvMissingPerAuthMethod(t *testing.T) {
	testCases := map[string]struct {
		vars     map[string]string
		expected string
	}{
		"api token without email": {
			vars:     withEnv(map[string]string{emailEnvName: ""}),
			expected: "missing environment variable: JIRA_EMAIL",
		},
		"api token without anything": {
			vars:     map[string]string{authMethodEnvName: "api-token"},
			expected: "missing environment variable: JIRA_URL, JIRA_EMAIL, JIRA_TOKEN, JIRA_PROJECT_KEYS",
		},
		"scoped token without cloud id": {
			vars:     scopedTokenEnv(map[string]string{cloudIDEnvName: ""}),
			expected: "missing environment variable: JIRA_CLOUD_ID",
		},
		"scoped token with a blank cloud id": {
			vars:     scopedTokenEnv(map[string]string{cloudIDEnvName: "  "}),
			expected: "missing environment variable: JIRA_CLOUD_ID",
		},
		"scoped token without token": {
			vars:     scopedTokenEnv(map[string]string{tokenEnvName: ""}),
			expected: "missing environment variable: JIRA_TOKEN",
		},
		"scoped token without anything": {
			vars:     map[string]string{authMethodEnvName: "scoped-token"},
			expected: "missing environment variable: JIRA_URL, JIRA_CLOUD_ID, JIRA_TOKEN, JIRA_PROJECT_KEYS",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, test.vars)

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrMissingEnvVariable)
			require.EqualError(t, err, test.expected)
		})
	}
}

func TestLoadSettingsFromEnvAuthVariablesRefused(t *testing.T) {
	testCases := map[string]struct {
		vars     map[string]string
		expected string
	}{
		"cloud id with api token": {
			vars:     withEnv(map[string]string{cloudIDEnvName: testCloudID}),
			expected: "JIRA_CLOUD_ID must not be set when JIRA_AUTH_METHOD is api-token",
		},
		"email with scoped token": {
			vars:     scopedTokenEnv(map[string]string{emailEnvName: testEmail}),
			expected: "JIRA_EMAIL must not be set when JIRA_AUTH_METHOD is scoped-token",
		},
		"cloud id that is not a uuid": {
			vars:     scopedTokenEnv(map[string]string{cloudIDEnvName: "my-site"}),
			expected: "JIRA_CLOUD_ID must be a UUID",
		},
		"cloud id without dashes": {
			vars:     scopedTokenEnv(map[string]string{cloudIDEnvName: "11111111222233334444555555555555"}),
			expected: "JIRA_CLOUD_ID must be a UUID",
		},
		"cloud id with a path": {
			vars:     scopedTokenEnv(map[string]string{cloudIDEnvName: testCloudID + "/rest"}),
			expected: "JIRA_CLOUD_ID must be a UUID",
		},
		"email with a colon": {
			vars:     withEnv(map[string]string{emailEnvName: "jira:reader@example.com"}),
			expected: "JIRA_EMAIL must not contain a colon",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, test.vars)

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrInvalidEnvVariable)
			require.EqualError(t, err, "invalid environment value: "+test.expected)
		})
	}
}

func TestLoadSettingsFromEnvSiteURLScheme(t *testing.T) {
	accepted := map[string]string{
		"https":                   "https://example.atlassian.net",
		"https in uppercase":      "HTTPS://example.atlassian.net",
		"trailing slash":          "https://example.atlassian.net/",
		"http on loopback ipv4":   "http://127.0.0.1:8080",
		"http on loopback ipv6":   "http://[::1]:8080",
		"http on loopback subnet": "http://127.0.0.2",
	}
	for name, siteURL := range accepted {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(map[string]string{urlEnvName: siteURL}))

			resolved, err := loadSettingsFromEnv()
			require.NoError(t, err)
			assert.Equal(t, siteURL, resolved.siteURL)
		})
	}

	refused := map[string]string{
		"http":                      "http://example.atlassian.net",
		"http on localhost by name": "http://localhost:8080",
		"http on a private address": "http://10.0.0.1",
		"ftp":                       "ftp://example.atlassian.net",
		"no scheme":                 "example.atlassian.net",
	}
	for name, siteURL := range refused {
		t.Run(name, func(t *testing.T) {
			setConfigEnv(t, withEnv(map[string]string{urlEnvName: siteURL}))

			_, err := loadSettingsFromEnv()
			require.ErrorIs(t, err, ErrInvalidEnvVariable)
			require.EqualError(t, err, "invalid environment value: JIRA_URL: must use https")
		})
	}

	t.Run("refused with the scoped token too", func(t *testing.T) {
		setConfigEnv(t, scopedTokenEnv(map[string]string{urlEnvName: "http://example.atlassian.net"}))

		_, err := loadSettingsFromEnv()
		require.ErrorIs(t, err, ErrInvalidEnvVariable)
		require.EqualError(t, err, "invalid environment value: JIRA_URL: must use https")
	})
}

func TestScopedTokenConfigNeverPrintsTheToken(t *testing.T) {
	setConfigEnv(t, scopedTokenEnv(nil))

	resolved, err := loadSettingsFromEnv()
	require.NoError(t, err)
	assert.Equal(t, testToken, resolved.auth.token.reveal())
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		assert.NotContains(t, fmt.Sprintf(verb, resolved.auth), testToken, verb)
	}
}
