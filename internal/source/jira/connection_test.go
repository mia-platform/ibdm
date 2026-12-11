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
	dataCenterServerInfo = `{"baseUrl":"https://jira.example.com","version":"11.0.1","versionNumbers":[11,0,1],"deploymentType":"Server","buildNumber":110001,"serverTimeZone":"Europe/Rome"}`
	fieldsBody           = `[{"id":"summary","name":"Summary","custom":false,"schema":{"type":"string","system":"summary"}}]`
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

	fake := newFakeJira(connectionRoutes(fakeResponse{body: dataCenterServerInfo}, fakeResponse{body: fieldsBody}))
	src, _ := newTestSource(t, fake)

	require.NoError(t, src.CheckConnection(t.Context()))
	assert.Equal(t, serverDetails{version: "11.0.1", timeZone: "Europe/Rome"}, src.server)
	assert.Equal(t, []string{"/rest/api/2/serverInfo", "/rest/api/2/field"}, fake.paths())
}

func TestCheckConnectionSupportedVersions(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		serverInfo      string
		expectedVersion string
		expectedZone    string
	}{
		"newer major":                       {serverInfo: `{"deploymentType":"Server","versionNumbers":[12,1,0]}`, expectedVersion: "12.1.0"},
		"newer minor":                       {serverInfo: `{"deploymentType":"Server","versionNumbers":[11,3,0]}`, expectedVersion: "11.3.0"},
		"only the minimum major and minor":  {serverInfo: `{"deploymentType":"Server","versionNumbers":[11,0]}`, expectedVersion: "11.0"},
		"version text without numbers":      {serverInfo: `{"deploymentType":"Server","version":"11.2.0"}`, expectedVersion: "11.2.0"},
		"version text with a suffix":        {serverInfo: `{"deploymentType":"Server","version":"11.1.0-m0003"}`, expectedVersion: "11.1"},
		"time zone that is not a string":    {serverInfo: `{"deploymentType":"Server","versionNumbers":[11,0,0],"serverTimeZone":{"id":"UTC"}}`, expectedVersion: "11.0.0"},
		"time zone in server info":          {serverInfo: dataCenterServerInfo, expectedVersion: "11.0.1", expectedZone: "Europe/Rome"},
		"data center deployment type names": {serverInfo: `{"deploymentType":"DataCenter","versionNumbers":[11,0,0]}`, expectedVersion: "11.0.0"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(connectionRoutes(fakeResponse{body: tc.serverInfo}, fakeResponse{body: fieldsBody}))
			src, _ := newTestSource(t, fake)

			require.NoError(t, src.CheckConnection(t.Context()))
			assert.Equal(t, tc.expectedVersion, src.server.version)
			assert.Equal(t, tc.expectedZone, src.server.timeZone)
		})
	}
}

func TestCheckConnectionUnsupportedServer(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		serverInfo string
		expected   string
	}{
		"jira cloud": {
			serverInfo: `{"deploymentType":"Cloud","version":"1001.0.0-SNAPSHOT","versionNumbers":[1001,0,0]}`,
			expected:   "jira cloud is not supported",
		},
		"jira cloud in lowercase": {
			serverInfo: `{"deploymentType":"cloud","versionNumbers":[1001,0,0]}`,
			expected:   "jira cloud is not supported",
		},
		"version 10.7": {
			serverInfo: `{"deploymentType":"Server","version":"10.7.0","versionNumbers":[10,7,0]}`,
			expected:   "jira version 10.7.0 is older than the minimum supported version 11.0",
		},
		"version text 9.12": {
			serverInfo: `{"deploymentType":"Server","version":"9.12.4"}`,
			expected:   "jira version 9.12.4 is older",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeJira(connectionRoutes(fakeResponse{body: tc.serverInfo}, fakeResponse{body: fieldsBody}))
			src, _ := newTestSource(t, fake)

			err := src.CheckConnection(t.Context())
			require.ErrorIs(t, err, ErrJiraSource)
			require.ErrorIs(t, err, ErrUnsupportedServer)
			assert.Contains(t, err.Error(), tc.expected)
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
			assert.Contains(t, output, "the jira version is not checked")
			assert.Contains(t, output, `"@module":"ibdm:source:jira"`)
			assert.NotContains(t, output, testToken)
		})
	}
}

func TestCheckConnectionServerInfoWithoutVersion(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(connectionRoutes(fakeResponse{body: `{"deploymentType":"Server"}`}, fakeResponse{body: fieldsBody}))
	src, _ := newTestSource(t, fake)
	ctx, logs := contextWithLogger(t)

	require.NoError(t, src.CheckConnection(ctx))
	assert.Contains(t, logs.String(), "the server information has no version")
	assert.Empty(t, src.server.version)
}

func TestCheckConnectionFailures(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		serverInfo fakeResponse
		field      fakeResponse
		status     int
		expected   string
		paths      []string
	}{
		"field answers 401": {
			serverInfo: fakeResponse{body: dataCenterServerInfo},
			field:      fakeResponse{status: http.StatusUnauthorized, body: `{"errorMessages":["You are not authenticated."]}`},
			status:     http.StatusUnauthorized,
			expected:   "the personal access token in JIRA_TOKEN cannot read jira",
			paths:      []string{"/rest/api/2/serverInfo", "/rest/api/2/field"},
		},
		"field answers 403": {
			serverInfo: fakeResponse{body: dataCenterServerInfo},
			field:      fakeResponse{status: http.StatusForbidden},
			status:     http.StatusForbidden,
			expected:   "the personal access token in JIRA_TOKEN cannot read jira",
			paths:      []string{"/rest/api/2/serverInfo", "/rest/api/2/field"},
		},
		"both answer 401": {
			serverInfo: fakeResponse{status: http.StatusUnauthorized},
			field:      fakeResponse{status: http.StatusUnauthorized},
			status:     http.StatusUnauthorized,
			expected:   "the personal access token in JIRA_TOKEN cannot read jira",
			paths:      []string{"/rest/api/2/serverInfo", "/rest/api/2/field"},
		},
		"field answers 500": {
			serverInfo: fakeResponse{body: dataCenterServerInfo},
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

func TestCompareVersions(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		a, b     []int
		expected int
	}{
		"equal":                 {a: []int{11, 0}, b: []int{11, 0}, expected: 0},
		"missing counts as 0":   {a: []int{11}, b: []int{11, 0, 0}, expected: 0},
		"older minor":           {a: []int{10, 7, 0}, b: []int{11, 0}, expected: -1},
		"newer patch":           {a: []int{11, 0, 1}, b: []int{11, 0}, expected: 1},
		"newer major":           {a: []int{12}, b: []int{11, 9}, expected: 1},
		"older with more parts": {a: []int{10, 99, 99, 99}, b: []int{11}, expected: -1},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := compareVersions(tc.a, tc.b)
			switch {
			case tc.expected < 0:
				assert.Negative(t, result)
			case tc.expected > 0:
				assert.Positive(t, result)
			default:
				assert.Zero(t, result)
			}
		})
	}
}

func TestParseVersion(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []int{11, 0, 1}, parseVersion("11.0.1"))
	assert.Equal(t, []int{11, 1}, parseVersion("11.1.0-m0003"))
	assert.Nil(t, parseVersion(""))
	assert.Nil(t, parseVersion("unknown"))
}
