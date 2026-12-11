// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteKey(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		rawURL   string
		expected string
	}{
		"https host":                     {rawURL: "https://jira.example.com", expected: "jira.example.com"},
		"http host":                      {rawURL: "http://jira.example.com", expected: "jira.example.com"},
		"uppercase scheme":               {rawURL: "HTTPS://jira.example.com", expected: "jira.example.com"},
		"mixed case host":                {rawURL: "https://Jira.Example.com", expected: "jira.example.com"},
		"https default port":             {rawURL: "https://jira.example.com:443", expected: "jira.example.com"},
		"http default port":              {rawURL: "http://jira.example.com:80", expected: "jira.example.com"},
		"uppercase scheme default port":  {rawURL: "HTTPS://jira.example.com:443", expected: "jira.example.com"},
		"https with the http port":       {rawURL: "https://jira.example.com:80", expected: "jira.example.com:80"},
		"http with the https port":       {rawURL: "http://jira.example.com:443", expected: "jira.example.com:443"},
		"non default port":               {rawURL: "https://jira.example.com:8443", expected: "jira.example.com:8443"},
		"empty port":                     {rawURL: "https://jira.example.com:", expected: "jira.example.com"},
		"path":                           {rawURL: "https://example.com/jira", expected: "example.com/jira"},
		"path case is kept":              {rawURL: "https://example.com/Jira", expected: "example.com/Jira"},
		"nested path":                    {rawURL: "https://example.com/tools/jira", expected: "example.com/tools/jira"},
		"escaped path":                   {rawURL: "https://example.com/my%20jira", expected: "example.com/my%20jira"},
		"trailing slash":                 {rawURL: "https://jira.example.com/", expected: "jira.example.com"},
		"path with trailing slash":       {rawURL: "https://example.com/jira/", expected: "example.com/jira"},
		"every normalisation":            {rawURL: "HTTPS://Jira.Example.com:443/jira/", expected: "jira.example.com/jira"},
		"ip address with port":           {rawURL: "http://192.0.2.10:8080", expected: "192.0.2.10:8080"},
		"ipv6 address":                   {rawURL: "https://[2001:DB8::1]", expected: "[2001:db8::1]"},
		"ipv6 address with default port": {rawURL: "https://[2001:db8::1]:443/jira", expected: "[2001:db8::1]/jira"},
		"ipv6 address with port":         {rawURL: "http://[2001:db8::1]:8080", expected: "[2001:db8::1]:8080"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			key, err := siteKey(tc.rawURL)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, key)
		})
	}
}

func TestSiteKeyInvalidURL(t *testing.T) {
	t.Parallel()

	_, err := siteKey("https://jira.example.com/%zz")
	require.ErrorIs(t, err, ErrInvalidSettings)

	_, err = newSiteRef("https://jira.example.com/%zz")
	require.ErrorIs(t, err, ErrInvalidSettings)
}

func TestNewSiteRef(t *testing.T) {
	t.Parallel()

	site, err := newSiteRef("HTTPS://Jira.Example.com:443/jira/")
	require.NoError(t, err)
	assert.Equal(t, siteRef{key: "jira.example.com/jira", url: "HTTPS://Jira.Example.com:443/jira"}, site,
		"the url is the configured one without trailing slash")
}
