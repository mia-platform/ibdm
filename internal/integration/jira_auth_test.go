// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestJiraAuthentication covers the authentication methods of ibdm sync with a Jira document, as
// the "Authentication" section of docs/how-to/150_jira-source.md describes them.
func TestJiraAuthentication(t *testing.T) {
	t.Parallel()

	t.Run("the api-token method sends the email and the token with basic authentication", func(t *testing.T) {
		t.Parallel()

		upstream := newFakeUpstream(t, jiraRoutes(t), "Authorization")
		catalog := newFakeCatalog(t)

		run := runIBDM(t, jiraConfig(upstream, catalog).withMappings(include("projects")), "sync")
		require.Equal(t, 0, run.exitCode, "stderr:\n%s", run.stderr)

		items := catalog.received()
		assert.Equal(t, map[string]int{jiraLabel(jiraProjectsFamily): 2}, countItems(items))
		assertNoJiraLeak(t, items, run.stderr)
		assert.NotContains(t, run.stderr, jiraEmail, "the email reached the logs")

		expected := "Basic " + base64.StdEncoding.EncodeToString([]byte(jiraEmail+":"+jiraToken))
		requests := upstream.received()
		require.NotEmpty(t, requests)
		for _, request := range requests {
			assert.Equal(t, expected, request.Header["Authorization"], "%s %s", request.Method, request.Path)
		}
	})

	t.Run("the scoped-token method needs a cloud id, and nothing is read without it", func(t *testing.T) {
		t.Parallel()

		upstream := newFakeUpstream(t, jiraRoutes(t))
		catalog := newFakeCatalog(t)
		doc := jiraConfig(upstream, catalog).withMappings(include("projects"))
		connection := doc.connection()
		connection["authMethod"] = "scoped-token"
		delete(object(connection, "secrets"), "email")
		delete(doc.env, "JIRA_EMAIL")

		run := runIBDM(t, doc, "sync")
		assert.NotZero(t, run.exitCode, "stderr:\n%s", run.stderr)
		assert.Contains(t, run.stderr, "/source/connection/parameters/cloud-id: required")
		assert.NotContains(t, run.stderr, jiraToken, "the token reached the logs")
		assert.Empty(t, upstream.received(), "no request is sent")
		assert.Empty(t, catalog.received())
	})
}
