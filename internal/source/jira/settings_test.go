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

		s := newSettings("https://jira.example.com", token)
		printed := fmt.Sprintf("%v %+v %#v", s, s, s)
		assert.NotContains(t, printed, testToken)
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

	s := newSettings("https://jira.example.com", newCredential(testToken), testProjectKey)
	assert.Equal(t, "https://jira.example.com", s.baseURL)
	assert.Equal(t, testToken, s.token.reveal())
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

func TestAPIRoot(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		baseURL  string
		expected string
	}{
		"host":                     {baseURL: "https://jira.example.com", expected: "https://jira.example.com/rest/api/2"},
		"host with trailing slash": {baseURL: "https://jira.example.com/", expected: "https://jira.example.com/rest/api/2"},
		"path":                     {baseURL: "https://example.com/jira", expected: "https://example.com/jira/rest/api/2"},
		"path with trailing slash": {baseURL: "https://example.com/jira/", expected: "https://example.com/jira/rest/api/2"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, apiRoot(tc.baseURL))
		})
	}
}
