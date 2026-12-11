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

	src, err := newSource(newSettings("HTTPS://Jira.Example.com:443/jira/", newCredential(testToken), testProjectKey, testOtherKey, testProjectKey))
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

func TestNewSourceDeduplicatesThePriorities(t *testing.T) {
	t.Parallel()

	s := newSettings("https://jira.example.com", newCredential(testToken), testProjectKey)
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

	valid := func() settings {
		return newSettings("https://jira.example.com", newCredential(testToken), testProjectKey)
	}

	testCases := map[string]func(*settings){
		"base URL with user and password": func(s *settings) { s.baseURL = "https://my-user:my-password@jira.example.com" },
		"base URL with user only":         func(s *settings) { s.baseURL = "https://my-password@jira.example.com" },
		"base URL with another scheme":    func(s *settings) { s.baseURL = "ftp://jira.example.com" },
		"base URL without scheme":         func(s *settings) { s.baseURL = "jira.example.com" },
		"base URL without host":           func(s *settings) { s.baseURL = "https:///jira" },
		"base URL with a query":           func(s *settings) { s.baseURL = "https://jira.example.com?my-password=1" },
		"base URL with an empty query":    func(s *settings) { s.baseURL = "https://jira.example.com?" },
		"base URL with a fragment":        func(s *settings) { s.baseURL = "https://jira.example.com#my-password" },
		"base URL not parsable":           func(s *settings) { s.baseURL = "https://jira.example.com/%zz-my-password" },
		"empty base URL":                  func(s *settings) { s.baseURL = "" },
		"empty token":                     func(s *settings) { s.token = newCredential("") },
		"missing token":                   func(s *settings) { s.token = credential{} },
		"zero timeout":                    func(s *settings) { s.httpTimeout = 0 },
		"zero page size":                  func(s *settings) { s.pageSize = 0 },
		"zero concurrency":                func(s *settings) { s.maxConcurrency = 0 },
		"zero attempts":                   func(s *settings) { s.retry.maxAttempts = 0 },
		"negative maximum wait":           func(s *settings) { s.retry.maxWait = -time.Second },
		"no project key":                  func(s *settings) { s.projectKeys = nil },
		"empty project key":               func(s *settings) { s.projectKeys = []string{testProjectKey, ""} },
		"definition name not a word":      func(s *settings) { s.definitions = map[string]string{"my-password": "labels = x"} },
		"empty definition":                func(s *settings) { s.definitions = map[string]string{"bug": " "} },
		"definition with a placeholder":   func(s *settings) { s.definitions = map[string]string{"bug": "${open} AND my-password"} },
		"empty priority":                  func(s *settings) { s.priorities = []string{"High", ""} },
		"threshold of an empty priority":  func(s *settings) { s.slaDays = map[string]int{"": 2} },
		"threshold below one day":         func(s *settings) { s.slaDays = map[string]int{"High": 2, "Low": 0} },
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
