// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// leakMarker starts the text that replaces every string the source must never pass on.
const leakMarker = "LEAK-"

// markLeaves returns document with every string leaf at a path not in allowed replaced by a
// unique marker. A path joins object keys with dots and writes every array index as [].
func markLeaves(t *testing.T, document string, allowed ...string) string {
	t.Helper()

	var tree any
	require.NoError(t, json.Unmarshal([]byte(document), &tree))

	allowedPaths := make(map[string]bool, len(allowed))
	for _, path := range allowed {
		allowedPaths[path] = true
	}

	count := 0
	var mark func(node any, path string) any
	mark = func(node any, path string) any {
		switch typed := node.(type) {
		case map[string]any:
			for key, value := range typed {
				typed[key] = mark(value, strings.TrimPrefix(path+"."+key, "."))
			}
		case []any:
			for i, value := range typed {
				typed[i] = mark(value, path+"[]")
			}
		case string:
			if !allowedPaths[path] {
				count++
				return fmt.Sprintf("%s%d", leakMarker, count)
			}
		}
		return node
	}

	marked, err := json.Marshal(mark(tree, ""))
	require.NoError(t, err)
	return string(marked)
}

// assertNoMarker asserts that text holds no leak marker.
func assertNoMarker(t *testing.T, text string) {
	t.Helper()

	assert.NotContains(t, text, leakMarker)
}

func TestDecodersDropEveryNotAllowedString(t *testing.T) {
	t.Parallel()

	ctx, logs := contextWithLogger(t)

	// The names of the allowed fields are the keys of fieldsByName: only the names of the
	// denied fields are marked.
	fieldList := markLeaves(t, testFieldList,
		"[].id", "[].name", "[].schema.type", "[].schema.items", "[].schema.custom", "[].schema.system",
	)
	var definitions []fieldDefinition
	require.NoError(t, json.Unmarshal([]byte(fieldList), &definitions))
	for i, definition := range definitions {
		_, system := systemFieldKinds[definition.ID]
		if !system && (!definition.Custom || customFieldKind(definition.Schema) == kindDenied) {
			definitions[i].Name = leakMarker + "name-" + definition.ID
		}
	}
	catalogue := newFieldCatalogue(ctx, definitions)

	var requested []string
	for _, definition := range definitions {
		if _, err := catalogue.selectFields(ctx, []string{definition.ID}); err == nil {
			requested = append(requested, definition.ID)
		}
	}
	require.Contains(t, requested, "customfield_10012")
	selection, err := catalogue.selectFields(ctx, requested)
	require.NoError(t, err)

	issue := markLeaves(t, testFullIssue,
		"id", "key",
		"fields.issuetype.id", "fields.issuetype.name",
		"fields.status.name", "fields.status.statusCategory.key",
		"fields.priority.name", "fields.resolution.name", "fields.securitylevel.name",
		"fields.created", "fields.updated", "fields.resolutiondate", "fields.duedate",
		"fields.labels[]",
		"fields.components[].id", "fields.components[].name",
		"fields.fixVersions[].id", "fields.fixVersions[].name",
		"fields.versions[].id", "fields.versions[].name",
		"fields.parent.id", "fields.parent.key",
		"fields.project.id", "fields.project.key",
		"fields.customfield_10008", "fields.customfield_10011",
		"fields.customfield_10012.id", "fields.customfield_10012.value",
	)
	require.Contains(t, issue, leakMarker)
	record, err := catalogue.decodeIssue(ctx, []byte(issue), selection)
	require.NoError(t, err)
	encoded, err := json.Marshal(record)
	require.NoError(t, err)
	assertNoMarker(t, string(encoded))
	assert.Contains(t, string(encoded), `"epic":{"key":"PROJ-1"}`)

	resources := map[string]struct {
		document string
		allowed  []string
		target   any
	}{
		"project": {
			document: `{"self":"https://jira.example.com/rest/api/2/project/10000","id":"10000","key":"PROJ","name":"My Project",
				"description":"my description","lead":{"name":"my-user","displayName":"My User"},"projectTypeKey":"software",
				"projectCategory":{"id":"10000","name":"Platform","description":"my description"},"archived":false,"url":"https://docs.example.com"}`,
			allowed: []string{"id", "key", "name", "projectTypeKey", "projectCategory.id", "projectCategory.name"},
			target:  &jiraProject{},
		},
		"component": {
			document: `{"id":"10100","name":"api","description":"my description","lead":{"name":"my-user"},"leadUserName":"my-user",
				"assigneeType":"COMPONENT_LEAD","assignee":{"name":"my-user"},"realAssignee":{"name":"my-user"},"project":"PROJ","projectId":10000}`,
			allowed: []string{"id", "name"},
			target:  &jiraComponent{},
		},
		"worklogs": {
			document: `{"startAt":0,"maxResults":20,"total":1,"worklogs":[{"author":{"name":"my-user","displayName":"My User"},
				"updateAuthor":{"name":"my-user"},"comment":"my comment","created":"2026-01-15T10:00:00.000+0000",
				"started":"2026-01-15T09:00:00.000+0100","timeSpent":"1h","timeSpentSeconds":3600,"id":"10600","issueId":"10001",
				"visibility":{"type":"group","value":"my-group"}}]}`,
			allowed: []string{"worklogs[].started"},
			target:  &worklogPage{},
		},
	}
	for name, resource := range resources {
		marked := markLeaves(t, resource.document, resource.allowed...)
		require.Contains(t, marked, leakMarker, name)
		require.NoError(t, json.Unmarshal([]byte(marked), resource.target), name)
		encoded, err := json.Marshal(resource.target)
		require.NoError(t, err, name)
		assertNoMarker(t, string(encoded))
	}

	payloads := map[string]struct {
		document string
		allowed  []string
	}{
		"work item event": {
			document: `{"timestamp":1768471200000,"webhookEvent":"jira:issue_updated","user":{"name":"my-user","displayName":"My User"},
				"issue":{"id":"10001","key":"PROJ-2","fields":{"summary":"my summary","assignee":{"name":"my-user"},"project":{"id":"10000","key":"PROJ"}}},
				"changelog":{"items":[{"field":"summary","fromString":"my old summary","toString":"my summary"}]},"comment":{"body":"my comment"}}`,
			allowed: []string{"webhookEvent", "issue.id"},
		},
		"project event": {
			document: `{"webhookEvent":"project_created","project":{"id":10000,"key":"PROJ","name":"My Project","projectLead":{"name":"my-user"}}}`,
			allowed:  []string{"webhookEvent", "project.key"},
		},
		"worklog event": {
			document: `{"webhookEvent":"worklog_updated","worklog":{"author":{"name":"my-user"},"comment":"my comment","id":"10600","issueId":"10001"}}`,
			allowed:  []string{"webhookEvent", "worklog.issueId"},
		},
	}
	for name, payload := range payloads {
		decoded, err := decodeWebhookPayload([]byte(markLeaves(t, payload.document, payload.allowed...)))
		require.NoError(t, err, name)
		encoded, err := json.Marshal(decoded)
		require.NoError(t, err, name)
		assertNoMarker(t, string(encoded))
	}

	assertNoMarker(t, logs.String())
}

func TestConnectionCheckLeaksNoString(t *testing.T) {
	t.Parallel()

	serverInfo := markLeaves(t, dataCenterServerInfo, "deploymentType", "version", "serverTimeZone")
	fieldList := markLeaves(t, testFieldList, "[].id", "[].schema.type", "[].schema.items", "[].schema.custom", "[].schema.system")
	fake := newFakeJira(connectionRoutes(fakeResponse{body: serverInfo}, fakeResponse{body: fieldList}))
	src, _ := newTestSource(t, fake)

	ctx, logs := contextWithLogger(t)
	require.NoError(t, src.CheckConnection(ctx))
	assertNoMarker(t, logs.String())
	assertNoMarker(t, fmt.Sprintf("%+v", src.server))

	failing := newFakeJira(connectionRoutes(
		fakeResponse{body: serverInfo},
		fakeResponse{status: http.StatusInternalServerError, body: `{"errorMessages":["the field list failed"],"stack":"LEAK-0"}`},
	))
	failingSrc, _ := newTestSource(t, failing)
	err := failingSrc.CheckConnection(ctx)
	require.Error(t, err)
	assertNoMarker(t, err.Error())
	assertNoMarker(t, logs.String())
}
