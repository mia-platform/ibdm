// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewSource(t *testing.T) {
	t.Parallel()

	src, err := newSource(newSettings("HTTPS://Jira.Example.com:443/jira/", testAuth(), testProjectKey, testOtherKey, testProjectKey))
	require.NoError(t, err)
	assert.Equal(t, "jira.example.com/jira", src.site.key)
	assert.Equal(t, "HTTPS://Jira.Example.com:443/jira", src.site.url)
	assert.Equal(t, "HTTPS://Jira.Example.com:443/jira/rest/api/2", src.client.apiRoot)
	assert.Equal(t, defaultHTTPTimeout, src.client.httpClient.Timeout)
	assert.Equal(t, defaultMaxConcurrency, cap(src.client.slots))
	assert.Equal(t, defaultPageSize, src.client.pageSize)
	assert.Equal(t, defaultRetryMaxAttempts, src.client.retry.maxAttempts)
	assert.Equal(t, defaultRetryMaxWait, src.client.retry.maxWait)
	assert.Equal(t, []string{testOtherKey, testProjectKey}, src.projectKeys)
	assert.Equal(t, defaultDefinitions, src.definitions)
	assert.Equal(t, issueSettings{jql: defaultIssuesJQL}, src.issues)
	assert.Equal(t, defaultMaxConcurrency, src.maxConcurrency)
	assert.Equal(t, defaultPriorities, src.priorities)
	assert.Empty(t, src.slaDays)
}

func TestNewSourceSiteFromTheSiteURL(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		auth            authSettings
		expectedAPIRoot string
	}{
		"api token": {
			auth:            testAuth(),
			expectedAPIRoot: "https://Example.atlassian.net/rest/api/2",
		},
		"scoped token": {
			auth:            newScopedTokenAuth(testCloudID, newCredential(testToken)),
			expectedAPIRoot: "https://api.atlassian.com/ex/jira/" + testCloudID + "/rest/api/2",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, err := newSource(newSettings("https://Example.atlassian.net/", tc.auth, testProjectKey))
			require.NoError(t, err)
			assert.Equal(t, siteRef{key: "example.atlassian.net", url: "https://Example.atlassian.net"}, src.site)
			assert.Equal(t, tc.expectedAPIRoot, src.client.apiRoot)
			assert.Equal(t, tc.auth.method, src.client.authMethod)
		})
	}
}

func TestNewSourceDeduplicatesThePriorities(t *testing.T) {
	t.Parallel()

	s := newSettings("https://jira.example.com", testAuth(), testProjectKey)
	s.priorities = []string{"Critical", "High", "Critical", "Low"}
	s.slaDays = map[string]int{"Critical": 1}
	src, err := newSource(s)
	require.NoError(t, err)
	assert.Equal(t, []string{"Critical", "High", "Low"}, src.priorities)
	assert.Equal(t, map[string]int{"Critical": 1}, src.slaDays)

	s.slaDays["Critical"] = 5
	assert.Equal(t, 1, src.slaDays["Critical"], "the thresholds are copied, never shared")
}

func TestNewSourceInvalidSettings(t *testing.T) {
	t.Parallel()

	valid := func() sourceSettings {
		return newSettings("https://jira.example.com", testAuth(), testProjectKey)
	}

	testCases := map[string]func(*sourceSettings){
		"site URL with user and password": func(s *sourceSettings) { s.siteURL = "https://my-user:my-password@jira.example.com" },
		"site URL with user only":         func(s *sourceSettings) { s.siteURL = "https://my-password@jira.example.com" },
		"site URL with another scheme":    func(s *sourceSettings) { s.siteURL = "ftp://jira.example.com" },
		"site URL without scheme":         func(s *sourceSettings) { s.siteURL = "jira.example.com" },
		"site URL without host":           func(s *sourceSettings) { s.siteURL = "https:///jira" },
		"site URL with a query":           func(s *sourceSettings) { s.siteURL = "https://jira.example.com?my-password=1" },
		"site URL with an empty query":    func(s *sourceSettings) { s.siteURL = "https://jira.example.com?" },
		"site URL with a fragment":        func(s *sourceSettings) { s.siteURL = "https://jira.example.com#my-password" },
		"site URL not parsable":           func(s *sourceSettings) { s.siteURL = "https://jira.example.com/%zz-my-password" },
		"empty site URL":                  func(s *sourceSettings) { s.siteURL = "" },
		"empty token":                     func(s *sourceSettings) { s.auth.token = newCredential("") },
		"missing token":                   func(s *sourceSettings) { s.auth.token = credential{} },
		"missing email":                   func(s *sourceSettings) { s.auth.email = credential{} },
		"scoped token without cloud id":   func(s *sourceSettings) { s.auth = newScopedTokenAuth("", newCredential(testToken)) },
		"gateway URL with credentials": func(s *sourceSettings) {
			s.auth = newScopedTokenAuth(testCloudID, newCredential(testToken))
			s.gatewayURL = "https://my-user:my-password@api.example.com"
		},
		"zero timeout":                   func(s *sourceSettings) { s.httpTimeout = 0 },
		"zero page size":                 func(s *sourceSettings) { s.pageSize = 0 },
		"zero concurrency":               func(s *sourceSettings) { s.maxConcurrency = 0 },
		"zero attempts":                  func(s *sourceSettings) { s.retry.maxAttempts = 0 },
		"negative maximum wait":          func(s *sourceSettings) { s.retry.maxWait = -time.Second },
		"no project key":                 func(s *sourceSettings) { s.projectKeys = nil },
		"empty project key":              func(s *sourceSettings) { s.projectKeys = []string{testProjectKey, ""} },
		"definition name not a word":     func(s *sourceSettings) { s.definitions = map[string]string{"my-password": "labels = x"} },
		"empty definition":               func(s *sourceSettings) { s.definitions = map[string]string{"bug": " "} },
		"definition with a placeholder":  func(s *sourceSettings) { s.definitions = map[string]string{"bug": "${open} AND my-password"} },
		"empty priority":                 func(s *sourceSettings) { s.priorities = []string{"High", ""} },
		"threshold of an empty priority": func(s *sourceSettings) { s.slaDays = map[string]int{"": 2} },
		"threshold below one day":        func(s *sourceSettings) { s.slaDays = map[string]int{"High": 2, "Low": 0} },
	}

	for name, change := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := valid()
			change(&s)
			src, err := newSource(s)
			require.ErrorIs(t, err, ErrJiraSource)
			require.ErrorIs(t, err, ErrInvalidSettings)
			assert.Nil(t, src)
			assert.NotContains(t, err.Error(), "my-password")
			assert.NotContains(t, err.Error(), "my-user")
		})
	}
}

func TestHandleErr(t *testing.T) {
	t.Parallel()

	failure := errors.New("my failure")

	testCases := map[string]struct {
		err       error
		expectNil bool
	}{
		"nil":                        {err: nil, expectNil: true},
		"cancellation":               {err: context.Canceled, expectNil: true},
		"wrapped cancellation":       {err: fmt.Errorf("waiting: %w", context.Canceled), expectNil: true},
		"joined cancellations":       {err: errors.Join(context.Canceled, context.Canceled), expectNil: true},
		"cancellation and a failure": {err: errors.Join(context.Canceled, failure)},
		"deadline":                   {err: context.DeadlineExceeded},
		"failure":                    {err: failure},
		"rate limited":               {err: fmt.Errorf("%w: my-path", ErrRateLimited)},
		"joined failure":             {err: errors.Join(failure)},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := handleErr(tc.err)
			if tc.expectNil {
				assert.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrJiraSource)
			require.ErrorIs(t, err, tc.err)
		})
	}
}
