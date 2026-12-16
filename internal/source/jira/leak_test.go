// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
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

// allowedIssuePaths returns the paths of the strings of testFullIssue the source may pass on,
// each starting with prefix.
func allowedIssuePaths(prefix string) []string {
	paths := []string{
		"id", "key",
		"fields.issuetype.id", "fields.issuetype.name",
		"fields.status.name", "fields.status.statusCategory.key",
		"fields.priority.name", "fields.resolution.name", "fields.security.name",
		"fields.created", "fields.updated", "fields.resolutiondate", "fields.duedate",
		"fields.labels[]",
		"fields.components[].id", "fields.components[].name",
		"fields.fixVersions[].id", "fields.fixVersions[].name",
		"fields.versions[].id", "fields.versions[].name",
		"fields.parent.id", "fields.parent.key",
		"fields.project.id", "fields.project.key",
		"fields.customfield_10011",
		"fields.customfield_10012.id", "fields.customfield_10012.value",
	}
	for i, path := range paths {
		paths[i] = prefix + path
	}
	return paths
}

// markedFieldList returns testFieldList with every string marked but the ids and schemas, and
// the names of the allowed fields, which are the keys of fieldsByName.
func markedFieldList(t *testing.T) string {
	t.Helper()

	fieldList := markLeaves(t, testFieldList,
		"[].id", "[].name", "[].schema.type", "[].schema.items", "[].schema.custom", "[].schema.system",
	)
	var definitions []map[string]any
	require.NoError(t, json.Unmarshal([]byte(fieldList), &definitions))
	for _, definition := range definitions {
		id, _ := definition["id"].(string)
		custom, _ := definition["custom"].(bool)
		schema, _ := definition["schema"].(map[string]any)
		customType, _ := schema["custom"].(string)
		schemaType, _ := schema["type"].(string)
		items, _ := schema["items"].(string)
		_, system := systemFieldKinds[id]
		if !system && (!custom || customFieldKind(fieldSchema{Type: schemaType, Items: items, Custom: customType}) == kindDenied) {
			definition["name"] = leakMarker + "name-" + id
		}
	}
	marked, err := json.Marshal(definitions)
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

	var definitions []fieldDefinition
	require.NoError(t, json.Unmarshal([]byte(markedFieldList(t)), &definitions))
	catalogue := newFieldCatalogue(definitions)

	var requested []string
	for _, definition := range definitions {
		// The summary is passed on when a mapping asks for it: TestSummaryLeaksNowhereElse covers it.
		if definition.ID == fieldSummary {
			continue
		}
		if _, err := catalogue.selectFields(ctx, []string{definition.ID}); err == nil {
			requested = append(requested, definition.ID)
		}
	}
	require.Contains(t, requested, "customfield_10012")
	selection, err := catalogue.selectFields(ctx, requested)
	require.NoError(t, err)

	issue := markLeaves(t, testFullIssue, allowedIssuePaths("")...)
	require.Contains(t, issue, leakMarker)
	record, err := catalogue.decodeIssue(ctx, []byte(issue), selection)
	require.NoError(t, err)
	encoded, err := json.Marshal(record)
	require.NoError(t, err)
	assertNoMarker(t, string(encoded))
	assert.Contains(t, string(encoded), `"parent":{"id":"10000","key":"PROJ-1"}`)
	assert.Contains(t, string(encoded), `"epic":{"key":"PROJ-1"}`, "the parent is an epic: its hierarchy level is read, never passed on")
	assert.NotContains(t, string(encoded), "hierarchyLevel")

	resources := map[string]struct {
		document string
		allowed  []string
		target   any
	}{
		"project": {
			document: `{"self":"https://jira.example.com/rest/api/2/project/10000","id":"10000","key":"PROJ","name":"My Project",
				"description":"my description","lead":{"name":"my-user","displayName":"My User"},"projectTypeKey":"software",
				"projectCategory":{"id":"10000","name":"Platform","description":"my description"},"archived":true,"url":"https://docs.example.com",
				"archivedBy":{"accountId":"my-account-id","displayName":"My User"},"archivedDate":"2026-01-10T09:30:00.000+0100",
				"deleted":true,"deletedBy":{"accountId":"my-account-id","displayName":"My User"},"deletedDate":"2026-01-11T09:30:00.000+0100",
				"retentionTillDate":"2026-03-11T09:30:00.000+0100"}`,
			allowed: []string{"id", "key", "name", "projectTypeKey", "projectCategory.id", "projectCategory.name"},
			target:  &jiraProject{},
		},
		"component": {
			document: `{"id":"10100","name":"api","description":"my description","lead":{"accountId":"my-account-id","displayName":"My User"},
				"assigneeType":"COMPONENT_LEAD","assignee":{"accountId":"my-account-id"},"realAssignee":{"accountId":"my-account-id"},
				"project":"PROJ","projectId":10000,"ari":"ari:cloud:compass:my-site:component/my-component","metadata":{"key":"my metadata"}}`,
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
			allowed: []string{"webhookEvent", "issue.id", "issue.fields.project.id", "issue.fields.project.key", "changelog.items[].field"},
		},
		"project event": {
			document: `{"webhookEvent":"project_created","project":{"id":10000,"key":"PROJ","name":"My Project","projectLead":{"name":"my-user"}}}`,
			allowed:  []string{"webhookEvent", "project.key"},
		},
		"worklog event": {
			document: `{"webhookEvent":"worklog_updated","worklog":{"author":{"name":"my-user"},"comment":"my comment","id":"10600","issueId":"10001",
				"started":"2026-01-15T09:00:00.000+0100"}}`,
			allowed: []string{"webhookEvent", "worklog.issueId", "worklog.started"},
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

	serverInfo := markLeaves(t, testServerInfo, "deploymentType", "serverTimeZone")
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

func TestSyncLeaksNoString(t *testing.T) {
	t.Parallel()

	const secretDefinition = `labels = "LEAK-jql"`

	issuePage := markLeaves(t, `{"isLast":true,"names":{"summary":"Summary"},"issues":[`+testFullIssue+`]}`,
		allowedIssuePaths("issues[].")...)
	project := markLeaves(t, testProjectBody, "id", "key", "name", "projectTypeKey", "projectCategory.id", "projectCategory.name")
	otherProject := markLeaves(t, `{"id":"10001","key":"OPS","name":"Operations","projectTypeKey":"business","archived":false,
		"description":"my description","lead":{"name":"my-user","emailAddress":"my-user@example.com"}}`, "id", "key", "name", "projectTypeKey")
	components := markLeaves(t, testProjectComponentsBody, "values[].id", "values[].name")
	secretQuery := "(" + secretDefinition + ") AND (" + defaultDefinitions["bug"] + ")"
	for _, document := range []string{issuePage, project, otherProject, components} {
		require.Contains(t, document, leakMarker)
	}

	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/serverInfo", nil):   {{status: http.StatusUnauthorized, body: `{"errorMessages":["You are not authenticated."],"details":"LEAK-401"}`}},
		getRoute("/field", nil):        {{body: markedFieldList(t)}},
		getRoute("/project/PROJ", nil): {{body: project}},
		getRoute("/project/OPS", nil):  {{body: otherProject}},
		getRoute("/project/PROJ/component", nil): {
			{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "1"}, body: `{"message":"LEAK-429"}`},
			{body: components},
		},
		getRoute("/project/OPS/component", nil): {
			{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"],"stack":"LEAK-500"}`},
		},
		queryOutcomeRoute(secretQuery): {
			{body: `{"errors":["The value 'LEAK-400' does not exist for the field 'labels'."],"warnings":["LEAK-warning"]}`},
		},
		http.MethodGet + " " + testAPIRoot + searchPath: {{body: issuePage}},
	})
	src, _ := newTestSource(t, fake, withProjects(testProjectKey, testOtherKey), func(s *settings) {
		s.definitions["secret"] = secretDefinition
	})

	everyAllowedField := []any{
		"issuetype", "status", "priority", "resolution", "created", "updated", "resolutiondate", "duedate", "labels",
		"components", "fixVersions", "versions", "parent", "project", "security",
		"customfield_10010", "customfield_10011", "customfield_10012", "customfield_10020", "customfield_10021",
	}
	typesToSync := map[string]source.MappingExtras{
		projectType:   {"projects": {}},
		componentType: {"components": {}},
		issueType: {
			"every-field":    {"fields": everyAllowedField},
			"secret-listing": {"jql": "${secret}"},
			"secret-invalid": {"jql": "${secret} AND ${bug}"},
		},
	}

	ctx, logs := contextWithLogger(t)
	results := make(chan source.Data, 100)
	err := src.StartSyncProcess(ctx, typesToSync, results)
	close(results)

	require.ErrorIs(t, err, ErrJiraSource)
	assert.ErrorContains(t, err, "mapping secret-invalid: the query is invalid")
	assert.ErrorContains(t, err, "project OPS: component")
	assertNoMarker(t, err.Error())
	assert.NotContains(t, err.Error(), testToken)

	sentSecret := false
	for _, request := range fake.recorded() {
		if strings.Contains(request.query.Get("jql"), leakMarker) {
			sentSecret = true
		}
	}
	assert.True(t, sentSecret, "a listing sends the query holding the marked definition")

	data := collectData(t, results)
	assert.Equal(t, map[string]int{projectType: 2, componentType: 2, issueType: 4}, countByType(data))
	for _, d := range data {
		encoded, marshalErr := json.Marshal(d)
		require.NoError(t, marshalErr)
		assertNoMarker(t, string(encoded))
	}
	issue := findData(t, data, issueType, "issue.id", "10001")
	assert.NotEmpty(t, issue.Values["fields"], "the work items carry the allowed fields")

	assert.Contains(t, logs.String(), "jira is rate limiting the requests, retrying")
	assertNoMarker(t, logs.String())
	assert.NotContains(t, logs.String(), testToken)

	printed := fmt.Sprintf("%v %+v %#v", src, src, src)
	assert.NotContains(t, printed, testToken)
}

func TestSignalsLeakNoString(t *testing.T) {
	t.Parallel()

	const secretDefinition = `labels = "LEAK-jql"`

	issuePage := markLeaves(t, `{"isLast":true,"issues":[`+testFullIssue+`]}`,
		allowedIssuePaths("issues[].")...)
	project := markLeaves(t, testProjectBody, "id", "key", "name", "projectTypeKey", "projectCategory.id", "projectCategory.name")
	components := markLeaves(t, testProjectComponentsBody, "values[].id", "values[].name")
	for _, document := range []string{issuePage, project, components} {
		require.Contains(t, document, leakMarker)
	}

	secretInvalid := "(" + secretDefinition + ") AND (" + defaultDefinitions["bug"] + ")"
	failing := projectQuery(testProjectID, "("+secretDefinition+") AND labels = failing")
	fake := newFakeJira(map[string][]fakeResponse{
		getRoute("/serverInfo", nil):             {{body: testServerInfo}},
		getRoute("/field", nil):                  {{body: markedFieldList(t)}},
		getRoute("/project/PROJ", nil):           {{body: project}},
		getRoute("/project/PROJ/component", nil): {{body: components}},
		queryOutcomeRoute(secretInvalid): {
			{body: `{"errors":["The value 'LEAK-400' does not exist for the field 'labels'."],"warnings":["LEAK-warning"]}`},
		},
		idRoute(failing, ""): {
			{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"],"stack":"LEAK-500"}`},
		},
		http.MethodGet + " " + testAPIRoot + searchPath: {{body: issuePage}},
	})
	src, _ := newTestSource(t, fake, func(s *settings) {
		s.definitions["secret"] = secretDefinition
		s.slaDays = map[string]int{"High": 1}
	})

	metric := func(name, aggregation string, extra map[string]any) any {
		definition := map[string]any{"name": name, "jql": "${secret}", "aggregation": aggregation}
		maps.Copy(definition, extra)
		return definition
	}
	everyKind := make([]any, 0, len(groupByNames)+7)
	everyKind = append(everyKind,
		metric("total", "count", nil),
		metric("oldest", "oldest", nil),
		metric("latest", "lastUpdated", nil),
		metric("olderThanDays", "countOlderThan", map[string]any{"days": 1}),
		metric("outOfSla", "countOlderThan", map[string]any{"groupBy": "priority"}),
		metric("created", "countInWindow", map[string]any{"field": "created", "days": 30, "groupBy": "label"}),
		metric("resolution", "averageResolutionDays", map[string]any{"days": 30}),
	)
	for _, groupBy := range groupByNames {
		everyKind = append(everyKind, metric("by"+strings.ToUpper(groupBy[:1])+groupBy[1:], "count", map[string]any{"groupBy": groupBy}))
	}
	typesToSync := map[string]source.MappingExtras{
		issueAggregateType: {
			"every-kind": {"maxGroups": 1, "metrics": everyKind},
			"failing":    {"metrics": []any{map[string]any{"name": "failing", "jql": "${secret} AND labels = failing", "aggregation": "count"}}},
		},
		qualitySignalsType:  {"per-component": {"scope": "component", "metrics": []any{metric("total", "count", map[string]any{"groupBy": "component"})}}},
		securitySignalsType: {"secret-invalid": {"metrics": []any{map[string]any{"name": "invalid", "jql": "${secret} AND ${bug}", "aggregation": "count"}}}},
	}

	ctx, logs := contextWithLogger(t)
	results := make(chan source.Data, 100)
	err := src.StartSyncProcess(ctx, typesToSync, results)
	close(results)

	require.ErrorIs(t, err, ErrJiraSource)
	assert.ErrorContains(t, err, "mapping secret-invalid: metric invalid: the query is invalid")
	assert.ErrorContains(t, err, "project PROJ: issueAggregate: metric failing: jira API returned status 500")
	assertNoMarker(t, err.Error())

	sentSecret := false
	for _, request := range fake.recorded() {
		if strings.Contains(request.query.Get("jql"), leakMarker) {
			sentSecret = true
		}
	}
	assert.True(t, sentSecret, "the reads send the query holding the marked definition")

	data := collectData(t, results)
	assert.Equal(t, map[string]int{issueAggregateType: 1, qualitySignalsType: 2}, countByType(data))
	for _, d := range data {
		encoded, marshalErr := json.Marshal(d)
		require.NoError(t, marshalErr)
		assertNoMarker(t, string(encoded))
	}
	aggregate := byType(data, issueAggregateType)[0]
	assert.Len(t, metricsOf(t, aggregate), len(everyKind), "every metric is computed")

	assert.Contains(t, logs.String(), "a signals item cannot be computed, it is withheld")
	assert.Contains(t, logs.String(), "a metric has more groups than its bound")
	assertNoMarker(t, logs.String())
}

func TestHoursLeakNoString(t *testing.T) {
	t.Parallel()

	const secretDefinition = `labels = "LEAK-jql"`

	selection := markLeaves(t, summaryPage("", 10001), "issues[].id")
	worklogs := markLeaves(t, worklogsBody(
		testWorklog{started: "2026-01-02T09:00:00.000+0100", seconds: 3600},
		testWorklog{started: "2025-11-02T09:00:00.000+0100", seconds: 60},
	), "worklogs[].started")
	project := markLeaves(t, testProjectBody, "id", "key", "name", "projectTypeKey", "projectCategory.id", "projectCategory.name")
	for _, document := range []string{selection, worklogs, project} {
		require.Contains(t, document, leakMarker)
	}

	secretInvalid := "(" + secretDefinition + ") AND (" + defaultDefinitions["bug"] + ")"
	fake := newFakeJira(withRoutes(syncRoutes(), map[string][]fakeResponse{
		getRoute("/project/PROJ", nil): {{body: project}},
		queryOutcomeRoute(secretInvalid): {
			{body: `{"errors":["The value 'LEAK-400' does not exist for the field 'labels'."],"warnings":["LEAK-warning"]}`},
		},
		http.MethodGet + " " + testAPIRoot + searchPath: {{body: selection}},
		worklogRouteKey(10001): {
			{body: worklogs},
			{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"],"stack":"LEAK-500"}`},
		},
	}))
	src, _ := newTestSource(t, fake, withProjects(testProjectKey, testOtherKey), withConcurrency(1),
		withHours(defaultHoursCloseDay, map[string]string{"secret": "${secret}"}),
		func(s *settings) { s.definitions["secret"] = secretDefinition })

	typesToSync := map[string]source.MappingExtras{worklogTotalType: {
		"configured": {},
		"invalid":    {"categories": map[string]any{"invalid": "${secret} AND ${bug}"}},
	}}

	ctx, logs := contextWithLogger(t)
	results := make(chan source.Data, 100)
	err := src.StartSyncProcess(ctx, typesToSync, results)
	close(results)

	require.ErrorIs(t, err, ErrJiraSource)
	assert.ErrorContains(t, err, "mapping invalid: category invalid: the query is invalid")
	assert.ErrorContains(t, err, "worklogTotal: month 2026-01: work item 10001: jira API returned status 500")
	assertNoMarker(t, err.Error())

	sentSecret := false
	for _, request := range fake.recorded() {
		if strings.Contains(request.query.Get("jql"), leakMarker) {
			sentSecret = true
		}
	}
	assert.True(t, sentSecret, "the selections send the category query holding the marked definition")

	data := collectData(t, results)
	assert.Equal(t, map[string]int{worklogTotalType: 1}, countByType(data))
	for _, d := range data {
		encoded, marshalErr := json.Marshal(d)
		require.NoError(t, marshalErr)
		assertNoMarker(t, string(encoded))
	}
	assert.Equal(t, int64(3600), valueAt(t, data[0], "totalSeconds"))

	assert.Contains(t, logs.String(), "an hours item cannot be computed, it is withheld")
	assertNoMarker(t, logs.String())
	assert.NotContains(t, logs.String(), "10600", "no worklog id is logged")
}

func TestWebhookLeaksNoString(t *testing.T) {
	t.Parallel()

	const secretDefinition = `labels = "LEAK-jql"`

	fullIssue := markLeaves(t, testFullIssue, allowedIssuePaths("")...)
	issuePage := markLeaves(t, `{"isLast":true,"issues":[`+testFullIssue+`]}`,
		allowedIssuePaths("issues[].")...)
	project := markLeaves(t, testProjectBody, "id", "key", "name", "projectTypeKey", "projectCategory.id", "projectCategory.name")
	worklogs := markLeaves(t, worklogsBody(testWorklog{started: "2026-01-12T09:00:00.000+0100", seconds: 3600}), "worklogs[].started")
	for _, document := range []string{fullIssue, issuePage, project, worklogs} {
		require.Contains(t, document, leakMarker)
	}

	secretInvalid := "(" + secretDefinition + ") AND (" + defaultDefinitions["bug"] + ")"
	everyAllowedField := []any{
		"issuetype", "status", "priority", "resolution", "created", "updated", "resolutiondate", "duedate", "labels",
		"components", "fixVersions", "versions", "parent", "project", "security",
		"customfield_10010", "customfield_10011", "customfield_10012", "customfield_10020", "customfield_10021",
	}

	routes := map[string][]fakeResponse{
		getRoute("/serverInfo", nil):   {{status: http.StatusUnauthorized, body: `{"errorMessages":["You are not authenticated."],"details":"LEAK-401"}`}},
		getRoute("/field", nil):        {{body: markedFieldList(t)}},
		getRoute("/project/PROJ", nil): {{body: project}},
		getRoute("/project/OPS", nil): {
			{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"],"stack":"LEAK-500"}`},
		},
		getRoute(projectSearchPath, projectSearchValues(testOtherKey)): {
			{status: http.StatusInternalServerError, body: `{"errorMessages":["Internal server error"],"stack":"LEAK-500"}`},
		},
		queryOutcomeRoute(secretInvalid): {
			{body: `{"errors":["The value 'LEAK-400' does not exist for the field 'labels'."],"warnings":["LEAK-warning"]}`},
		},
		http.MethodGet + " " + testAPIRoot + searchPath:     {{body: issuePage}},
		http.MethodGet + " " + testAPIRoot + "/issue/10001": {{body: fullIssue}},
		worklogRouteKey(10001): {
			{status: http.StatusTooManyRequests, headers: map[string]string{"Retry-After": "1"}, body: `{"message":"LEAK-429"}`},
			{body: worklogs},
		},
	}
	typesToStream := map[string]source.MappingExtras{
		projectType: {"projects": {}},
		issueType: {
			"every-field":    {"fields": everyAllowedField},
			"secret-listing": {"jql": "${secret}"},
			"secret-invalid": {"jql": "${secret} AND ${bug}"},
		},
		qualitySignalsType: {"quality": {"metrics": []any{map[string]any{"name": "secret", "jql": "${secret}", "aggregation": "count", "groupBy": "label"}}}},
		worklogTotalType:   {"hours": {}},
	}
	h := newWebhookHarness(t, routes, typesToStream, func(s *settings) {
		s.definitions["secret"] = secretDefinition
		s.hours.timeZone = testTimeZone
	})

	issuePaths := []string{"webhookEvent", "issue.id", "issue.fields.project.id", "issue.fields.project.key"}
	deliveries := []string{
		markLeaves(t, projectEvent(eventProjectCreated, testProjectID, testProjectKey), "webhookEvent", "project.key"),
		markLeaves(t, projectEvent(eventProjectUpdated, testOtherProjectID, testOtherKey), "webhookEvent", "project.key"),
		markLeaves(t, issueEvent(eventIssueCreated, 10001, testProjectID, testProjectKey), issuePaths...),
		markLeaves(t, issueEvent(eventIssueUpdated, 10001, testProjectID, testProjectKey), issuePaths...),
		markLeaves(t, issueEvent(eventIssueDeleted, 10001, testProjectID, testProjectKey), issuePaths...),
		markLeaves(t, worklogEvent(eventWorklogCreated, 10001, "2026-01-12T09:00:00.000+0100"), "webhookEvent", "worklog.issueId", "worklog.started"),
		markLeaves(t, worklogEvent(eventWorklogUpdated, 10001, "2026-01-12T09:00:00.000+0100"), "webhookEvent", "worklog.issueId", "worklog.started"),
		markLeaves(t, worklogEvent(eventWorklogDeleted, 10001, "2026-01-12T09:00:00.000+0100"), "webhookEvent", "worklog.issueId", "worklog.started"),
		markLeaves(t, movedEvent("10009", "OTHER", true),
			"webhookEvent", "issue.id", "issue.fields.project.id", "issue.fields.project.key", "changelog.items[].field"),
	}
	for _, body := range deliveries {
		require.Contains(t, body, leakMarker)
		h.deliver(body)
	}
	h.fire()
	h.deliver(markLeaves(t, projectEvent(eventProjectDeleted, testProjectID, testProjectKey), "webhookEvent", "project.key"))

	refused := markLeaves(t, issueEvent(eventIssueUpdated, 10001, testProjectID, testProjectKey), issuePaths...)
	errs := []error{
		h.stream.handle(h.handlerCtx, http.Header{signatureHeader: {"sha256=LEAK-signature"}}, []byte(refused)),
		h.stream.handle(h.handlerCtx, sign(`{"webhookEvent":"LEAK-body`), []byte(`{"webhookEvent":"LEAK-body`)),
	}
	for _, err := range errs {
		require.Error(t, err)
		assertNoMarker(t, err.Error())
		assert.NotContains(t, err.Error(), testWebhookSecret)
	}

	data := h.emitted()
	counts := countByType(data)
	assert.Positive(t, counts[projectType])
	assert.Positive(t, counts[issueType])
	assert.Positive(t, counts[qualitySignalsType])
	assert.Positive(t, counts[worklogTotalType])
	for _, d := range data {
		encoded, err := json.Marshal(d)
		require.NoError(t, err)
		assertNoMarker(t, string(encoded))
	}
	issue := findData(t, data, issueType, "issue.id", "10001")
	assert.NotNil(t, issue.Values["fields"])

	logs := h.logs.String()
	assert.Contains(t, logs, "a mapping is invalid, it is skipped")
	assert.Contains(t, logs, "the project cannot be read, it is not emitted")
	assert.Contains(t, logs, "jira is rate limiting the requests, retrying")
	assertNoMarker(t, logs)
	assert.NotContains(t, logs, testToken)
	assert.NotContains(t, logs, testWebhookSecret)

	printed := fmt.Sprintf("%v %+v %#v %v %+v %#v", h.src, h.src, h.src, h.stream, h.stream, h.stream)
	assert.NotContains(t, printed, testToken)
	assert.NotContains(t, printed, testWebhookSecret)
	encoded, err := json.Marshal(h.src.webhook.secret)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), testWebhookSecret)
}
