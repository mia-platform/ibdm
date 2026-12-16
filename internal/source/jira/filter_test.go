// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testFullIssue is a work item with every system field filled, people and free text included,
// plus allowed and denied custom fields.
const testFullIssue = `{
	"id": "10001",
	"key": "PROJ-2",
	"self": "https://jira.example.com/rest/api/2/issue/10001",
	"expand": "renderedFields,names,schema",
	"fields": {
		"summary": "my summary",
		"description": "my description",
		"environment": "my environment",
		"assignee": {"name": "my-user", "displayName": "My User", "emailAddress": "my-user@example.com"},
		"reporter": {"name": "my-user", "displayName": "My User"},
		"creator": {"name": "my-user", "displayName": "My User"},
		"comment": {"comments": [{"body": "my comment", "author": {"name": "my-user"}}]},
		"worklog": {"worklogs": [{"comment": "my worklog", "author": {"name": "my-user"}}]},
		"attachment": [{"filename": "my-file.txt", "author": {"name": "my-user"}}],
		"watches": {"watchCount": 1},
		"votes": {"votes": 0},
		"timetracking": {"timeSpent": "1h"},
		"issuelinks": [{"outwardIssue": {"key": "PROJ-3", "fields": {"summary": "my linked summary"}}}],
		"subtasks": [{"key": "PROJ-4", "fields": {"summary": "my sub-task summary"}}],
		"lastViewed": "2026-01-15T10:00:00.000+0000",
		"issuetype": {"id": "10002", "name": "Bug", "description": "my type description", "iconUrl": "https://jira.example.com/icon.png"},
		"status": {"id": "3", "name": "In Progress", "description": "my status description", "statusCategory": {"id": 4, "key": "indeterminate", "name": "In Progress"}},
		"priority": {"id": "2", "name": "High", "iconUrl": "https://jira.example.com/high.png"},
		"resolution": {"id": "1", "name": "Done", "description": "my resolution description"},
		"created": "2026-01-10T09:30:00.000+0100",
		"updated": "2026-01-15T10:00:00.000+0000",
		"resolutiondate": "2026-01-14T18:00:00.000-0500",
		"duedate": "2026-02-01",
		"labels": ["backend", "my-label"],
		"components": [{"id": "10100", "name": "api", "description": "my component description", "lead": {"name": "my-user"}}],
		"fixVersions": [{"id": "10200", "name": "1.0.0", "description": "my version description", "released": false}],
		"versions": [{"id": "10201", "name": "0.9.0", "description": "my version description"}],
		"security": {"self": "https://jira.example.com/rest/api/2/securitylevel/10300", "id": "10300", "name": "Internal", "description": "my level description"},
		"parent": {"id": "10000", "key": "PROJ-1", "self": "https://jira.example.com/rest/api/2/issue/10000", "fields": {
			"summary": "my parent summary", "assignee": {"name": "my-user"},
			"status": {"id": "3", "name": "my parent status", "description": "my parent status description", "statusCategory": {"id": 4, "key": "indeterminate", "name": "my parent category"}},
			"priority": {"id": "2", "name": "my parent priority", "iconUrl": "https://jira.example.com/high.png"},
			"issuetype": {"id": "10000", "name": "Epic", "description": "my epic type description", "subtask": false, "hierarchyLevel": 1}
		}},
		"project": {"id": "10000", "key": "PROJ", "name": "My Project", "projectCategory": {"name": "my category"}},
		"customfield_10008": "PROJ-1",
		"customfield_10010": 5,
		"customfield_10011": "2026-03-01",
		"customfield_10012": {"self": "https://jira.example.com/rest/api/2/customFieldOption/10400", "id": "10400", "value": "staging", "disabled": false},
		"customfield_10013": {"name": "my-user", "displayName": "My User"},
		"customfield_10014": "my notes"
	}
}`

func TestDecodeIssue(t *testing.T) {
	t.Parallel()

	ctx, logs := contextWithLogger(t)
	catalogue := newTestCatalogue(t)
	selection, err := catalogue.selectFields(ctx, []string{"Story Points", "customfield_10011", "Environment Kind", "labels"})
	require.NoError(t, err)

	record, err := catalogue.decodeIssue(ctx, []byte(testFullIssue), selection)
	require.NoError(t, err)

	assertTime(t, time.Date(2026, time.January, 10, 8, 30, 0, 0, time.UTC), record.Issue.Created)
	assertTime(t, time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC), record.Issue.Updated)
	assertTime(t, time.Date(2026, time.January, 14, 23, 0, 0, 0, time.UTC), record.Issue.Resolved)
	assertTime(t, time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC), record.Issue.Due)
	record.Issue.Created, record.Issue.Updated, record.Issue.Resolved, record.Issue.Due = nil, nil, nil, nil
	assert.Equal(t, issueValues{
		ID:            "10001",
		Key:           "PROJ-2",
		IssueType:     &idName{ID: "10002", Name: "Bug"},
		Status:        &issueStatus{Name: "In Progress", Category: "indeterminate"},
		Priority:      &nameRef{Name: "High"},
		Resolution:    &nameRef{Name: "Done"},
		Labels:        []string{"backend", "my-label"},
		Components:    []idName{{ID: "10100", Name: "api"}},
		FixVersions:   []idName{{ID: "10200", Name: "1.0.0"}},
		Versions:      []idName{{ID: "10201", Name: "0.9.0"}},
		SecurityLevel: &nameRef{Name: "Internal"},
		Parent:        &idKey{ID: "10000", Key: "PROJ-1"},
		Epic:          &keyRef{Key: "PROJ-1"},
	}, record.Issue)
	assert.Equal(t, &idKey{ID: "10000", Key: "PROJ"}, record.Project)

	encoded, err := json.Marshal(issueRecordFrom(t, testFullIssue, catalogue, selection))
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"issue": {
			"id": "10001",
			"key": "PROJ-2",
			"summary": null,
			"issueType": {"id": "10002", "name": "Bug"},
			"status": {"name": "In Progress", "category": "indeterminate"},
			"priority": {"name": "High"},
			"resolution": {"name": "Done"},
			"created": "2026-01-10T08:30:00Z",
			"updated": "2026-01-15T10:00:00Z",
			"resolved": "2026-01-14T23:00:00Z",
			"due": "2026-02-01T00:00:00Z",
			"labels": ["backend", "my-label"],
			"components": [{"id": "10100", "name": "api"}],
			"fixVersions": [{"id": "10200", "name": "1.0.0"}],
			"versions": [{"id": "10201", "name": "0.9.0"}],
			"securityLevel": {"name": "Internal"},
			"parent": {"id": "10000", "key": "PROJ-1"},
			"epic": {"key": "PROJ-1"}
		},
		"project": {"id": "10000", "key": "PROJ"},
		"fields": {
			"customfield_10010": 5,
			"customfield_10011": "2026-03-01T00:00:00Z",
			"customfield_10012": {"id": "10400", "value": "staging"},
			"labels": ["backend", "my-label"]
		},
		"fieldsByName": {
			"Story Points": 5,
			"Target Date": "2026-03-01T00:00:00Z",
			"Environment Kind": {"id": "10400", "value": "staging"},
			"Labels": ["backend", "my-label"]
		}
	}`, string(encoded))

	output := logs.String()
	assert.Contains(t, output, "fields of a work item are not allowed and were dropped")
	assert.Contains(t, output, "assignee, attachment, comment, creator, customfield_10008, customfield_10013, customfield_10014, description, environment, "+
		"issuelinks, lastViewed, reporter, subtasks, summary, timetracking, votes, watches, worklog")
	for _, text := range []string{
		"my summary", "my-user", "My User", "my notes", "my parent summary", "my parent status", "my parent priority",
		"my parent category", "Epic", "hierarchyLevel", "my comment", "description\":",
	} {
		assert.NotContains(t, string(encoded), text)
		assert.NotContains(t, output, text)
	}
}

func TestDecodeIssueEmptyValues(t *testing.T) {
	t.Parallel()

	catalogue := newTestCatalogue(t)
	selection, err := catalogue.selectFields(t.Context(), []string{"Story Points"})
	require.NoError(t, err)

	issue := `{"id":"10001","key":"PROJ-2","fields":{"priority":null,"labels":[],"customfield_10008":null,"status":null}}`
	record, err := catalogue.decodeIssue(t.Context(), []byte(issue), selection)
	require.NoError(t, err)

	encoded, err := json.Marshal(record)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"issue": {
			"id": "10001", "key": "PROJ-2", "summary": null, "issueType": null, "status": null, "priority": null, "resolution": null,
			"created": null, "updated": null, "resolved": null, "due": null, "labels": [], "components": [],
			"fixVersions": [], "versions": [], "securityLevel": null, "parent": null, "epic": null
		},
		"project": null,
		"fields": {"customfield_10010": null},
		"fieldsByName": {"Story Points": null}
	}`, string(encoded))
}

func TestDecodeIssueParentAndEpic(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		parent         string
		expectedParent *idKey
		expectedEpic   *keyRef
	}{
		"an epic is the parent and the epic": {
			parent:         `{"id":"10009","key":"PROJ-9","fields":{"summary":"my summary","issuetype":{"name":"Epic","hierarchyLevel":1}}}`,
			expectedParent: &idKey{ID: "10009", Key: "PROJ-9"},
			expectedEpic:   &keyRef{Key: "PROJ-9"},
		},
		"a standard work item is the parent of a sub-task, not its epic": {
			parent:         `{"id":"10003","key":"PROJ-3","fields":{"summary":"my summary","issuetype":{"name":"Story","hierarchyLevel":0}}}`,
			expectedParent: &idKey{ID: "10003", Key: "PROJ-3"},
		},
		"a sub-task level on a parent is not an epic": {
			parent:         `{"id":"10004","key":"PROJ-4","fields":{"issuetype":{"name":"Sub-task","hierarchyLevel":-1}}}`,
			expectedParent: &idKey{ID: "10004", Key: "PROJ-4"},
		},
		"a level above the epic is not an epic": {
			parent:         `{"id":"10005","key":"PROJ-5","fields":{"issuetype":{"name":"Initiative","hierarchyLevel":2}}}`,
			expectedParent: &idKey{ID: "10005", Key: "PROJ-5"},
		},
		"a parent without hierarchy level is not an epic": {
			parent:         `{"id":"10006","key":"PROJ-6","fields":{"issuetype":{"name":"Epic"}}}`,
			expectedParent: &idKey{ID: "10006", Key: "PROJ-6"},
		},
		"a parent without fields is not an epic": {
			parent:         `{"id":"10007","key":"PROJ-7"}`,
			expectedParent: &idKey{ID: "10007", Key: "PROJ-7"},
		},
		"a parent with a null issue type is not an epic": {
			parent:         `{"id":"10008","key":"PROJ-8","fields":{"issuetype":null}}`,
			expectedParent: &idKey{ID: "10008", Key: "PROJ-8"},
		},
		"no parent": {
			parent: `null`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			issue := `{"id":"10001","key":"PROJ-1","fields":{"parent":` + tc.parent + `}}`
			record, err := newTestCatalogue(t).decodeIssue(t.Context(), []byte(issue), fieldSelection{})
			require.NoError(t, err)
			assert.Equal(t, tc.expectedParent, record.Issue.Parent)
			assert.Equal(t, tc.expectedEpic, record.Issue.Epic)

			encoded, err := json.Marshal(record)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "hierarchyLevel")
			assert.NotContains(t, string(encoded), "my summary")
		})
	}
}

func TestDecodeIssueIgnoresTheEpicLinkField(t *testing.T) {
	t.Parallel()

	ctx, logs := contextWithLogger(t)
	record, err := newTestCatalogue(t).decodeIssue(ctx, []byte(`{"id":"10001","key":"PROJ-2","fields":{"customfield_10008":"PROJ-1"}}`), fieldSelection{})
	require.NoError(t, err)
	assert.Nil(t, record.Issue.Epic)
	assert.Contains(t, logs.String(), "fields of a work item are not allowed and were dropped")
	assert.Contains(t, logs.String(), testEpicLinkID)
}

func TestDecodeIssueUndecodableSelectedField(t *testing.T) {
	t.Parallel()

	ctx, logs := contextWithLogger(t)
	catalogue := newTestCatalogue(t)
	selection, err := catalogue.selectFields(ctx, []string{"Story Points", "Environment Kind"})
	require.NoError(t, err)

	issue := `{"id":"10001","key":"PROJ-2","fields":{"customfield_10010":"not a number","customfield_10012":{"id":"10400","value":"staging"}}}`
	record, err := catalogue.decodeIssue(ctx, []byte(issue), selection)
	require.NoError(t, err)

	assert.Nil(t, record.Fields["customfield_10010"])
	assert.Equal(t, option{ID: "10400", Value: "staging"}, record.Fields["customfield_10012"])
	output := logs.String()
	assert.Contains(t, output, "a field of a work item cannot be decoded, it is left empty")
	assert.Contains(t, output, "customfield_10010")
	assert.NotContains(t, output, "not a number")
}

func TestDecodeIssueErrors(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		issue    string
		expected string
	}{
		"not a work item":     {issue: `["my summary"]`, expected: "failed to decode a work item"},
		"invalid system date": {issue: `{"id":"10001","fields":{"created":"my secret words"}}`, expected: "failed to decode field created of work item 10001"},
		"invalid status":      {issue: `{"id":"10001","fields":{"status":"my secret words"}}`, expected: "failed to decode field status of work item 10001"},
		"invalid parent":      {issue: `{"id":"10001","fields":{"parent":"my secret words"}}`, expected: "failed to decode field parent of work item 10001"},
		"invalid parent level": {
			issue:    `{"id":"10001","fields":{"parent":{"id":"10009","key":"PROJ-9","fields":{"issuetype":{"name":"my secret words","hierarchyLevel":"1"}}}}}`,
			expected: "failed to decode field parent of work item 10001",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := newTestCatalogue(t).decodeIssue(t.Context(), []byte(tc.issue), fieldSelection{})
			require.EqualError(t, err, tc.expected)
			assert.NotContains(t, err.Error(), "my secret words")
			assert.NotContains(t, err.Error(), "my summary")
		})
	}
}

func TestDecodeValue(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		kind     valueKind
		raw      string
		expected string
	}{
		"number":            {kind: kindNumber, raw: `3.5`, expected: `3.5`},
		"date":              {kind: kindTime, raw: `"2026-03-01"`, expected: `"2026-03-01T00:00:00Z"`},
		"datetime":          {kind: kindTime, raw: `"2026-03-01T12:00:00.000+0200"`, expected: `"2026-03-01T10:00:00Z"`},
		"datetime rfc 3339": {kind: kindTime, raw: `"2026-03-01T12:00:00+02:00"`, expected: `"2026-03-01T10:00:00Z"`},
		"url":               {kind: kindString, raw: `"https://docs.example.com/proj"`, expected: `"https://docs.example.com/proj"`},
		"option": {
			kind:     kindOption,
			raw:      `{"self":"https://jira.example.com/option/10400","id":"10400","value":"staging","disabled":false}`,
			expected: `{"id":"10400","value":"staging"}`,
		},
		"option with child": {
			kind:     kindOptionWithChild,
			raw:      `{"id":"10500","value":"europe","self":"x","child":{"id":"10501","value":"italy","self":"y"}}`,
			expected: `{"id":"10500","value":"europe","child":{"id":"10501","value":"italy"}}`,
		},
		"option without child": {
			kind:     kindOptionWithChild,
			raw:      `{"id":"10500","value":"europe"}`,
			expected: `{"id":"10500","value":"europe","child":null}`,
		},
		"array of options": {
			kind:     kindOptionList,
			raw:      `[{"id":"10400","value":"staging","self":"x"},{"id":"10401","value":"production"}]`,
			expected: `[{"id":"10400","value":"staging"},{"id":"10401","value":"production"}]`,
		},
		"labels": {kind: kindStringList, raw: `["one","two"]`, expected: `["one","two"]`},
		"version": {
			kind:     kindIDName,
			raw:      `{"id":"10200","name":"1.0.0","description":"my description","releaseDate":"2026-01-01"}`,
			expected: `{"id":"10200","name":"1.0.0"}`,
		},
		"array of versions":   {kind: kindIDNameList, raw: `[{"id":"10200","name":"1.0.0","archived":false}]`, expected: `[{"id":"10200","name":"1.0.0"}]`},
		"array of components": {kind: kindIDNameList, raw: `[{"id":"10100","name":"api","lead":{"name":"my-user"}}]`, expected: `[{"id":"10100","name":"api"}]`},
		"project": {
			kind:     kindIDKey,
			raw:      `{"id":"10000","key":"PROJ","name":"My Project","lead":{"name":"my-user"}}`,
			expected: `{"id":"10000","key":"PROJ"}`,
		},
		"numeric id":    {kind: kindIDKey, raw: `{"id":10000,"key":"PROJ"}`, expected: `{"id":"10000","key":"PROJ"}`},
		"name":          {kind: kindName, raw: `{"id":"2","name":"High","iconUrl":"x"}`, expected: `{"name":"High"}`},
		"status":        {kind: kindStatus, raw: `{"name":"Done","description":"d","statusCategory":{"id":3,"key":"done","name":"Done"}}`, expected: `{"name":"Done","category":"done"}`},
		"null":          {kind: kindOption, raw: `null`, expected: `null`},
		"missing value": {kind: kindNumber, raw: ``, expected: `null`},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			value, err := decodeValue(tc.kind, json.RawMessage(tc.raw))
			require.NoError(t, err)
			encoded, err := json.Marshal(value)
			require.NoError(t, err)
			assert.JSONEq(t, tc.expected, string(encoded))
		})
	}
}

func TestDecodeValueErrors(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		kind valueKind
		raw  string
	}{
		"denied kind":       {kind: kindDenied, raw: `"my secret words"`},
		"number as string":  {kind: kindNumber, raw: `"my secret words"`},
		"invalid time":      {kind: kindTime, raw: `"my secret words"`},
		"time not a string": {kind: kindTime, raw: `12`},
		"status as string":  {kind: kindStatus, raw: `"my secret words"`},
		"id as object":      {kind: kindIDName, raw: `{"id":{"value":"my secret words"},"name":"x"}`},
		"invalid json id":   {kind: kindIDName, raw: `{"id":tru,"name":"x"}`},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := decodeValue(tc.kind, json.RawMessage(tc.raw))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "my secret words")
		})
	}
}

func TestFlexibleID(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		raw      string
		expected flexibleID
	}{
		"string":     {raw: `"10000"`, expected: "10000"},
		"number":     {raw: `10000`, expected: "10000"},
		"big number": {raw: `12345678901234567890`, expected: "12345678901234567890"},
		"null":       {raw: `null`, expected: ""},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var id flexibleID
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &id))
			assert.Equal(t, tc.expected, id)
		})
	}

	var id flexibleID
	require.ErrorIs(t, id.UnmarshalJSON([]byte(`[1]`)), errInvalidID)
	require.ErrorIs(t, id.UnmarshalJSON([]byte(`{`)), errInvalidID)
}

func TestDecodeProject(t *testing.T) {
	t.Parallel()

	body := `{
		"expand": "description,lead,issueTypes,url,projectKeys,permissions,insight",
		"self": "https://jira.example.com/rest/api/2/project/10000",
		"id": "10000",
		"key": "PROJ",
		"name": "My Project",
		"description": "my project description",
		"lead": {"name": "my-user", "displayName": "My User", "emailAddress": "my-user@example.com"},
		"projectTypeKey": "software",
		"projectCategory": {"self": "https://jira.example.com/rest/api/2/projectCategory/10000", "id": "10000", "name": "Platform", "description": "my category description"},
		"archived": false,
		"archivedBy": {"accountId": "my-account-id", "displayName": "My User"},
		"deleted": true,
		"deletedBy": {"accountId": "my-account-id", "displayName": "My User"},
		"deletedDate": "2026-01-10T09:30:00.000+0100",
		"retentionTillDate": "2026-03-11T09:30:00.000+0100",
		"url": "https://docs.example.com",
		"assigneeType": "PROJECT_LEAD",
		"roles": {"Developers": "https://jira.example.com/rest/api/2/project/10000/role/10001"}
	}`

	var decoded jiraProject
	require.NoError(t, json.Unmarshal([]byte(body), &decoded))
	assert.Equal(t, jiraProject{
		ID:              "10000",
		Key:             "PROJ",
		Name:            "My Project",
		ProjectTypeKey:  "software",
		ProjectCategory: &idName{ID: "10000", Name: "Platform"},
		Deleted:         true,
	}, decoded)

	encoded, err := json.Marshal(decoded)
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"10000","key":"PROJ","name":"My Project","projectTypeKey":"software",
		"projectCategory":{"id":"10000","name":"Platform"},"archived":false,"deleted":true}`, string(encoded))
}

func TestDecodeComponent(t *testing.T) {
	t.Parallel()

	body := `{
		"self": "https://jira.example.com/rest/api/2/component/10100",
		"id": "10100",
		"name": "api",
		"description": "my component description",
		"lead": {"name": "my-user", "displayName": "My User"},
		"leadUserName": "my-user",
		"assigneeType": "COMPONENT_LEAD",
		"assignee": {"name": "my-user"},
		"realAssigneeType": "COMPONENT_LEAD",
		"realAssignee": {"name": "my-user"},
		"isAssigneeTypeValid": true,
		"project": "PROJ",
		"projectId": 10000,
		"issueCount": 3,
		"ari": "ari:cloud:compass:11111111-2222-3333-4444-555555555555:component/my-component",
		"metadata": {"key": "my metadata"}
	}`

	var decoded jiraComponent
	require.NoError(t, json.Unmarshal([]byte(body), &decoded))
	assert.Equal(t, jiraComponent{ID: "10100", Name: "api", ProjectID: "10000"}, decoded)

	encoded, err := json.Marshal(decoded)
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"10100","name":"api","projectId":"10000"}`, string(encoded))
}

func TestDecodeWorklogs(t *testing.T) {
	t.Parallel()

	body := `{
		"startAt": 0, "maxResults": 20, "total": 1,
		"worklogs": [{
			"self": "https://jira.example.com/rest/api/2/issue/10001/worklog/10600",
			"author": {"name": "my-user", "displayName": "My User"},
			"updateAuthor": {"name": "my-user", "displayName": "My User"},
			"comment": "my worklog comment",
			"created": "2026-01-15T10:00:00.000+0000",
			"updated": "2026-01-15T10:00:00.000+0000",
			"visibility": {"type": "group", "value": "my-group"},
			"started": "2026-01-15T09:00:00.000+0100",
			"timeSpent": "1h",
			"timeSpentSeconds": 3600,
			"id": "10600",
			"issueId": "10001"
		}]
	}`

	var decoded worklogPage
	require.NoError(t, json.Unmarshal([]byte(body), &decoded))
	assert.Equal(t, 1, decoded.Total)
	require.Len(t, decoded.Worklogs, 1)
	assertTime(t, time.Date(2026, time.January, 15, 8, 0, 0, 0, time.UTC), decoded.Worklogs[0].Started)
	assert.Equal(t, int64(3600), decoded.Worklogs[0].TimeSpentSeconds)

	encoded, err := json.Marshal(decoded.Worklogs)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"started":"2026-01-15T08:00:00Z","timeSpentSeconds":3600}]`, string(encoded))
}

func TestDecodeWebhookPayload(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		body     string
		expected string
	}{
		"work item event": {
			body: `{
				"timestamp": 1768471200000,
				"webhookEvent": "jira:issue_updated",
				"issue_event_type_name": "issue_generic",
				"user": {"name": "my-user", "displayName": "My User", "emailAddress": "my-user@example.com"},
				"issue": {"id": "10001", "self": "https://jira.example.com/rest/api/2/issue/10001", "key": "PROJ-2",
					"fields": {"summary": "my summary", "project": {"id": "10000", "key": "PROJ"}, "assignee": {"name": "my-user"}}},
				"changelog": {"items": [{"field": "summary", "fromString": "my old summary", "toString": "my summary"}]},
				"comment": {"body": "my comment"}
			}`,
			expected: `{"webhookEvent":"jira:issue_updated","issue":{"id":"10001","fields":{"project":{"id":"10000","key":"PROJ"}}},"project":null,"worklog":null,"changelog":{"items":[{"field":"summary","fieldId":""}]}}`,
		},
		"project event": {
			body: `{
				"timestamp": 1768471200000,
				"webhookEvent": "project_updated",
				"project": {"self": "https://jira.example.com/rest/api/2/project/10000", "id": 10000, "key": "PROJ",
					"name": "My Project", "projectLead": {"name": "my-user", "displayName": "My User"}, "assigneeType": "admin.assignee.type.unassigned"}
			}`,
			expected: `{"webhookEvent":"project_updated","issue":null,"project":{"id":"10000","key":"PROJ"},"worklog":null,"changelog":null}`,
		},
		"worklog event": {
			body: `{
				"timestamp": 1768471200000,
				"webhookEvent": "worklog_created",
				"worklog": {"self": "https://jira.example.com/rest/api/2/issue/10001/worklog/10600", "author": {"name": "my-user"},
					"comment": "my worklog comment", "started": "2026-01-15T09:00:00.000+0100", "timeSpentSeconds": 3600,
					"id": "10600", "issueId": "10001"}
			}`,
			expected: `{"webhookEvent":"worklog_created","issue":null,"project":null,"worklog":{"issueId":"10001","started":"2026-01-15T08:00:00Z"},"changelog":null}`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			payload, err := decodeWebhookPayload([]byte(tc.body))
			require.NoError(t, err)

			encoded, err := json.Marshal(payload)
			require.NoError(t, err)
			assert.JSONEq(t, tc.expected, string(encoded))
		})
	}

	t.Run("invalid payload", func(t *testing.T) {
		t.Parallel()

		_, err := decodeWebhookPayload([]byte(`{"webhookEvent": "my secret words`))
		require.EqualError(t, err, "failed to decode the webhook payload")
	})
}

func TestJiraTime(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		raw      string
		expected string
	}{
		"jira date and time":        {raw: `"2026-01-15T10:00:00.000+0100"`, expected: `"2026-01-15T09:00:00Z"`},
		"rfc 3339":                  {raw: `"2026-01-15T10:00:00Z"`, expected: `"2026-01-15T10:00:00Z"`},
		"rfc 3339 with fraction":    {raw: `"2026-01-15T10:00:00.123-02:00"`, expected: `"2026-01-15T12:00:00Z"`},
		"date alone":                {raw: `"2026-01-15"`, expected: `"2026-01-15T00:00:00Z"`},
		"jira time across the year": {raw: `"2026-01-01T00:30:00.000+0100"`, expected: `"2025-12-31T23:30:00Z"`},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var value jiraTime
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &value))
			encoded, err := json.Marshal(value)
			require.NoError(t, err)
			assert.JSONEq(t, tc.expected, string(encoded))
		})
	}
}

// assertTime asserts that actual is set and is the same instant as expected.
func assertTime(t *testing.T, expected time.Time, actual *jiraTime) {
	t.Helper()

	require.NotNil(t, actual)
	assert.True(t, expected.Equal(actual.Time), "expected %s, got %s", expected, actual.Time)
}

// issueRecordFrom decodes issue with catalogue and selection.
func issueRecordFrom(t *testing.T, issue string, catalogue *fieldCatalogue, selection fieldSelection) issueRecord {
	t.Helper()

	record, err := catalogue.decodeIssue(t.Context(), []byte(issue), selection)
	require.NoError(t, err)
	return record
}
