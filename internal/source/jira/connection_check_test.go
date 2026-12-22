// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testServerInfo = `{"baseUrl":"https://example.atlassian.net","version":"1001.0.0-SNAPSHOT","buildNumber":100300,"deploymentType":"Cloud","serverTime":"2026-01-15T11:00:00.000+0100","serverTimeZone":"Europe/Rome","serverTitle":"Jira"}`
	fieldsBody     = `[{"id":"summary","name":"Summary","custom":false,"schema":{"type":"string","system":"summary"}}]`
)

// connectionRoutes returns the routes of the connection check answering serverInfo and field.
func connectionRoutes(serverInfo, field fakeResponse) map[string][]fakeResponse {
	return map[string][]fakeResponse{
		getRoute("/serverInfo", nil): {serverInfo},
		getRoute("/field", nil):      {field},
	}
}

func TestCheckConnection(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(connectionRoutes(fakeResponse{body: testServerInfo}, fakeResponse{body: fieldsBody}))
	src, _ := newTestSource(t, fake)

	require.NoError(t, src.CheckConnection(t.Context()))
	assert.Equal(t, serverDetails{timeZone: "Europe/Rome"}, src.server)
	assert.Equal(t, []string{"/rest/api/2/serverInfo", "/rest/api/2/field"}, fake.paths())
}

func TestCheckConnectionCloudServerInfo(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		serverInfo   string
		expectedZone string
	}{
		"cloud with a time zone":         {serverInfo: testServerInfo, expectedZone: "Europe/Rome"},
		"cloud in lowercase":             {serverInfo: `{"deploymentType":"cloud","serverTimeZone":"UTC"}`, expectedZone: "UTC"},
		"cloud without a time zone":      {serverInfo: `{"deploymentType":"Cloud"}`},
		"time zone that is not a string": {serverInfo: `{"deploymentType":"Cloud","serverTimeZone":{"id":"UTC"}}`},
		"any version is accepted":        {serverInfo: `{"deploymentType":"Cloud","version":"1.0.0","versionNumbers":[1,0,0]}`},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(connectionRoutes(fakeResponse{body: tc.serverInfo}, fakeResponse{body: fieldsBody}))
			src, _ := newTestSource(t, fake)

			require.NoError(t, src.CheckConnection(t.Context()))
			assert.Equal(t, tc.expectedZone, src.server.timeZone)
		})
	}
}

func TestCheckConnectionUnsupportedServer(t *testing.T) {
	t.Parallel()

	testCases := map[string]string{
		"server":                  `{"deploymentType":"Server","version":"11.0.1","versionNumbers":[11,0,1]}`,
		"data center":             `{"deploymentType":"DataCenter","version":"11.3.0"}`,
		"no deployment type":      `{"version":"1001.0.0-SNAPSHOT"}`,
		"empty deployment type":   `{"deploymentType":""}`,
		"unknown deployment type": `{"deploymentType":"LEAK-deployment"}`,
	}

	for name, serverInfo := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(connectionRoutes(fakeResponse{body: serverInfo}, fakeResponse{body: fieldsBody}))
			src, _ := newTestSource(t, fake)

			err := src.CheckConnection(t.Context())
			require.ErrorIs(t, err, ErrJiraSource)
			require.ErrorIs(t, err, ErrUnsupportedServer)
			assert.Contains(t, err.Error(), "the site is not jira cloud")
			assert.NotContains(t, err.Error(), "LEAK-", "the deployment type is never echoed")
			assert.Equal(t, []string{"/rest/api/2/serverInfo"}, fake.paths(), "nothing else is read")
		})
	}
}

func TestCheckConnectionServerInfoNotReadable(t *testing.T) {
	t.Parallel()

	testCases := map[string]int{
		"401": http.StatusUnauthorized,
		"403": http.StatusForbidden,
		"404": http.StatusNotFound,
	}

	for name, status := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(connectionRoutes(fakeResponse{status: status}, fakeResponse{body: fieldsBody}))
			src, _ := newTestSource(t, fake)
			ctx, logs := contextWithLogger(t)

			require.NoError(t, src.CheckConnection(ctx))
			assert.Equal(t, serverDetails{}, src.server)
			assert.Equal(t, []string{"/rest/api/2/serverInfo", "/rest/api/2/field"}, fake.paths())

			output := logs.String()
			assert.Contains(t, output, `"@level":"warn"`)
			assert.Contains(t, output, "the deployment type is not checked")
			assert.Contains(t, output, `"@module":"ibdm:source:jira"`)
			assert.NotContains(t, output, testToken)
			assert.NotContains(t, output, testEmail)
		})
	}
}

func TestCheckConnectionThroughTheGateway(t *testing.T) {
	t.Parallel()

	t.Run("server information refused by the gateway", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(connectionRoutes(fakeResponse{status: http.StatusForbidden}, fakeResponse{body: fieldsBody}))
		src, _ := newTestSource(t, http.StripPrefix(testGatewayPrefix, fake), withScopedToken)
		ctx, logs := contextWithLogger(t)

		require.NoError(t, src.CheckConnection(ctx))
		assert.Equal(t, serverDetails{}, src.server, "the server time zone is unknown")
		assert.Equal(t, []string{"/rest/api/2/serverInfo", "/rest/api/2/field"}, fake.paths())
		assert.Contains(t, logs.String(), `"@level":"warn"`)
		assert.Contains(t, logs.String(), "the server time zone is unknown")
		for _, request := range fake.recorded() {
			assert.Equal(t, "Bearer "+testToken, request.header.Get("Authorization"))
		}
	})

	t.Run("server information read through the gateway", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(connectionRoutes(fakeResponse{body: testServerInfo}, fakeResponse{body: fieldsBody}))
		src, _ := newTestSource(t, http.StripPrefix(testGatewayPrefix, fake), withScopedToken)

		require.NoError(t, src.CheckConnection(t.Context()))
		assert.Equal(t, serverDetails{timeZone: "Europe/Rome"}, src.server)
	})

	t.Run("refused scoped token", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(connectionRoutes(fakeResponse{status: http.StatusForbidden}, fakeResponse{status: http.StatusUnauthorized}))
		src, _ := newTestSource(t, http.StripPrefix(testGatewayPrefix, fake), withScopedToken)

		err := src.CheckConnection(t.Context())
		require.ErrorIs(t, err, ErrJiraSource)
		assert.Contains(t, err.Error(), "the scoped API token in /source/connection/secrets/token cannot read jira")
		assert.NotContains(t, err.Error(), testToken)
	})
}

func TestCheckConnectionFailures(t *testing.T) {
	t.Parallel()

	const refusedCredentials = "the API token in /source/connection/secrets/token with the email in /source/connection/secrets/email cannot read jira"

	testCases := map[string]struct {
		serverInfo fakeResponse
		field      fakeResponse
		status     int
		expected   string
		paths      []string
	}{
		"field answers 401": {
			serverInfo: fakeResponse{body: testServerInfo},
			field:      fakeResponse{status: http.StatusUnauthorized, body: `{"errorMessages":["You are not authenticated."]}`},
			status:     http.StatusUnauthorized,
			expected:   refusedCredentials,
			paths:      []string{"/rest/api/2/serverInfo", "/rest/api/2/field"},
		},
		"field answers 403": {
			serverInfo: fakeResponse{body: testServerInfo},
			field:      fakeResponse{status: http.StatusForbidden},
			status:     http.StatusForbidden,
			expected:   refusedCredentials,
			paths:      []string{"/rest/api/2/serverInfo", "/rest/api/2/field"},
		},
		"both answer 401": {
			serverInfo: fakeResponse{status: http.StatusUnauthorized},
			field:      fakeResponse{status: http.StatusUnauthorized},
			status:     http.StatusUnauthorized,
			expected:   refusedCredentials,
			paths:      []string{"/rest/api/2/serverInfo", "/rest/api/2/field"},
		},
		"field answers 500": {
			serverInfo: fakeResponse{body: testServerInfo},
			field:      fakeResponse{status: http.StatusInternalServerError},
			status:     http.StatusInternalServerError,
			expected:   "status 500 for /field",
			paths:      []string{"/rest/api/2/serverInfo", "/rest/api/2/field"},
		},
		"server info answers 500": {
			serverInfo: fakeResponse{status: http.StatusInternalServerError},
			field:      fakeResponse{body: fieldsBody},
			status:     http.StatusInternalServerError,
			expected:   "status 500 for /serverInfo",
			paths:      []string{"/rest/api/2/serverInfo"},
		},
		"server info is not json": {
			serverInfo: fakeResponse{body: `<html></html>`},
			field:      fakeResponse{body: fieldsBody},
			expected:   "failed to decode the response of /serverInfo",
			paths:      []string{"/rest/api/2/serverInfo"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(connectionRoutes(tc.serverInfo, tc.field))
			src, _ := newTestSource(t, fake)

			err := src.CheckConnection(t.Context())
			require.ErrorIs(t, err, ErrJiraSource)
			assert.Contains(t, err.Error(), tc.expected)
			assert.NotContains(t, err.Error(), testToken)
			assert.NotContains(t, err.Error(), testEmail)
			if tc.status != 0 {
				code, ok := statusCode(err)
				require.True(t, ok)
				assert.Equal(t, tc.status, code)
			}
			assert.Equal(t, tc.paths, fake.paths())
		})
	}
}

func TestCheckConnectionCancelled(t *testing.T) {
	t.Parallel()

	src, _ := newTestSource(t, newFakeJira(nil))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.NoError(t, src.CheckConnection(ctx))
}
