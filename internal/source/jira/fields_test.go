// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testEpicLinkID = "customfield_10008"
	testTypePrefix = "com.atlassian.jira.plugin.system.customfieldtypes:"
)

// testFieldList is a field list of a fictional site: system fields, allowed and denied custom
// fields, and two custom fields sharing the name Team.
const testFieldList = `[
	{"id":"summary","name":"Summary","custom":false,"schema":{"type":"string","system":"summary"}},
	{"id":"description","name":"Description","custom":false,"schema":{"type":"string","system":"description"}},
	{"id":"assignee","name":"Assignee","custom":false,"schema":{"type":"user","system":"assignee"}},
	{"id":"issuetype","name":"Issue Type","custom":false,"schema":{"type":"issuetype","system":"issuetype"}},
	{"id":"labels","name":"Labels","custom":false,"schema":{"type":"array","items":"string","system":"labels"}},
	{"id":"fixVersions","name":"Fix Version/s","custom":false,"schema":{"type":"array","items":"version","system":"fixVersions"}},
	{"id":"parent","name":"Parent","custom":false,"schema":{"type":"issuelink","system":"parent"}},
	{"id":"customfield_10008","name":"Epic Link","custom":true,"schema":{"type":"any","custom":"com.pyxis.greenhopper.jira:gh-epic-link","customId":10008}},
	{"id":"customfield_10010","name":"Story Points","custom":true,"schema":{"type":"number","custom":"com.atlassian.jira.plugin.system.customfieldtypes:float","customId":10010}},
	{"id":"customfield_10011","name":"Target Date","custom":true,"schema":{"type":"date","custom":"com.atlassian.jira.plugin.system.customfieldtypes:datepicker","customId":10011}},
	{"id":"customfield_10012","name":"Environment Kind","custom":true,"schema":{"type":"option","custom":"com.atlassian.jira.plugin.system.customfieldtypes:select","customId":10012}},
	{"id":"customfield_10013","name":"Reviewer","custom":true,"schema":{"type":"user","custom":"com.atlassian.jira.plugin.system.customfieldtypes:userpicker","customId":10013}},
	{"id":"customfield_10014","name":"Notes","custom":true,"schema":{"type":"string","custom":"com.atlassian.jira.plugin.system.customfieldtypes:textfield","customId":10014}},
	{"id":"customfield_10020","name":"Team","custom":true,"schema":{"type":"option","custom":"com.atlassian.jira.plugin.system.customfieldtypes:select","customId":10020}},
	{"id":"customfield_10021","name":"Team","custom":true,"schema":{"type":"number","custom":"com.atlassian.jira.plugin.system.customfieldtypes:float","customId":10021}}
]`

// newTestCatalogue returns the catalogue of testFieldList.
func newTestCatalogue(t *testing.T) *fieldCatalogue {
	t.Helper()

	var definitions []fieldDefinition
	require.NoError(t, json.Unmarshal([]byte(testFieldList), &definitions))
	return newFieldCatalogue(t.Context(), definitions)
}

func TestCustomFieldKind(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		schema   fieldSchema
		expected valueKind
	}{
		"number":                         {schema: fieldSchema{Type: "number", Custom: testTypePrefix + "float"}, expected: kindNumber},
		"number of any custom type":      {schema: fieldSchema{Type: "number", Custom: "com.example.app:score"}, expected: kindNumber},
		"date":                           {schema: fieldSchema{Type: "date", Custom: testTypePrefix + "datepicker"}, expected: kindTime},
		"datetime":                       {schema: fieldSchema{Type: "datetime", Custom: testTypePrefix + "datetime"}, expected: kindTime},
		"url string":                     {schema: fieldSchema{Type: "string", Custom: testTypePrefix + "url"}, expected: kindString},
		"option":                         {schema: fieldSchema{Type: "option", Custom: testTypePrefix + "select"}, expected: kindOption},
		"option with child":              {schema: fieldSchema{Type: "option-with-child", Custom: testTypePrefix + "cascadingselect"}, expected: kindOptionWithChild},
		"array of options":               {schema: fieldSchema{Type: "array", Items: "option", Custom: testTypePrefix + "multiselect"}, expected: kindOptionList},
		"array of labels":                {schema: fieldSchema{Type: "array", Items: "string", Custom: testTypePrefix + "labels"}, expected: kindStringList},
		"version":                        {schema: fieldSchema{Type: "version", Custom: testTypePrefix + "version"}, expected: kindIDName},
		"array of versions":              {schema: fieldSchema{Type: "array", Items: "version", Custom: testTypePrefix + "multiversion"}, expected: kindIDNameList},
		"array of components":            {schema: fieldSchema{Type: "array", Items: "component", Custom: "com.example.app:components"}, expected: kindIDNameList},
		"project":                        {schema: fieldSchema{Type: "project", Custom: testTypePrefix + "project"}, expected: kindIDKey},
		"epic link":                      {schema: fieldSchema{Type: "any", Custom: epicLinkCustomType}, expected: kindEpicLink},
		"denied single-line text":        {schema: fieldSchema{Type: "string", Custom: testTypePrefix + "textfield"}, expected: kindDenied},
		"denied multi-line text":         {schema: fieldSchema{Type: "string", Custom: testTypePrefix + "textarea"}, expected: kindDenied},
		"denied url of another app":      {schema: fieldSchema{Type: "string", Custom: "com.example.app:url"}, expected: kindDenied},
		"denied user":                    {schema: fieldSchema{Type: "user", Custom: testTypePrefix + "userpicker"}, expected: kindDenied},
		"denied array of users":          {schema: fieldSchema{Type: "array", Items: "user", Custom: testTypePrefix + "multiuserpicker"}, expected: kindDenied},
		"denied group":                   {schema: fieldSchema{Type: "group", Custom: testTypePrefix + "grouppicker"}, expected: kindDenied},
		"denied array of groups":         {schema: fieldSchema{Type: "array", Items: "group", Custom: testTypePrefix + "multigrouppicker"}, expected: kindDenied},
		"denied array of strings":        {schema: fieldSchema{Type: "array", Items: "string", Custom: "com.example.app:tags"}, expected: kindDenied},
		"denied service management type": {schema: fieldSchema{Type: "sd-approvals", Custom: "com.atlassian.servicedesk.approvals-plugin:sd-approvals"}, expected: kindDenied},
		"denied service management option": {
			schema:   fieldSchema{Type: "option", Custom: "com.atlassian.servicedesk:sd-request-feedback"},
			expected: kindDenied,
		},
		"denied service management marker": {schema: fieldSchema{Type: "number", Custom: "com.example.app:sd-sla-field"}, expected: kindDenied},
		"denied any without epic link":     {schema: fieldSchema{Type: "any", Custom: "com.example.app:anything"}, expected: kindDenied},
		"denied unknown type":              {schema: fieldSchema{Type: "sprint-like", Custom: "com.example.app:sprint"}, expected: kindDenied},
		"denied array of unknown items":    {schema: fieldSchema{Type: "array", Items: "attachment", Custom: "com.example.app:files"}, expected: kindDenied},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.expected, customFieldKind(tc.schema))
		})
	}
}

func TestNewFieldCatalogueEpicLink(t *testing.T) {
	t.Parallel()

	t.Run("one epic link field is resolved by its custom type", func(t *testing.T) {
		t.Parallel()

		catalogue := newTestCatalogue(t)
		assert.Equal(t, testEpicLinkID, catalogue.epicLinkID)
	})

	t.Run("no epic link field", func(t *testing.T) {
		t.Parallel()

		ctx, logs := contextWithLogger(t)
		catalogue := newFieldCatalogue(ctx, []fieldDefinition{
			{ID: "customfield_10008", Name: "Epic Link", Custom: true, Schema: fieldSchema{Type: "string", Custom: testTypePrefix + "textfield"}},
		})
		assert.Empty(t, catalogue.epicLinkID)
		assert.Contains(t, logs.String(), "the site has no epic link field")
	})

	t.Run("several epic link fields leave the epic unresolved", func(t *testing.T) {
		t.Parallel()

		ctx, logs := contextWithLogger(t)
		catalogue := newFieldCatalogue(ctx, []fieldDefinition{
			{ID: "customfield_10009", Name: "Epic Link", Custom: true, Schema: fieldSchema{Type: "any", Custom: epicLinkCustomType}},
			{ID: "customfield_10008", Name: "Epic", Custom: true, Schema: fieldSchema{Type: "any", Custom: epicLinkCustomType}},
		})
		assert.Empty(t, catalogue.epicLinkID)
		output := logs.String()
		assert.Contains(t, output, "the site has several epic link fields")
		assert.Contains(t, output, "customfield_10008, customfield_10009")
	})

	t.Run("entries without id and repeated ids are skipped", func(t *testing.T) {
		t.Parallel()

		catalogue := newFieldCatalogue(t.Context(), []fieldDefinition{
			{Name: "No Id"},
			{ID: "customfield_10010", Name: "Story Points", Custom: true, Schema: fieldSchema{Type: "number"}},
			{ID: "customfield_10010", Name: "Story Points", Custom: true, Schema: fieldSchema{Type: "number"}},
		})
		assert.Len(t, catalogue.byID, 1)
		assert.Equal(t, []string{"customfield_10010"}, catalogue.idsByName["Story Points"])
	})
}

func TestSelectFields(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		requested []string
		expected  []selectedField
	}{
		"nothing requested": {
			requested: nil,
			expected:  []selectedField{},
		},
		"allowed system fields by id": {
			requested: []string{"labels", "duedate", "issuetype"},
			expected: []selectedField{
				{id: "duedate", kind: kindTime},
				{id: "issuetype", name: "Issue Type", kind: kindIDName},
				{id: "labels", name: "Labels", kind: kindStringList},
			},
		},
		"allowed system fields by name": {
			requested: []string{"Fix Version/s", "Parent"},
			expected: []selectedField{
				{id: "fixVersions", name: "Fix Version/s", kind: kindIDNameList},
				{id: "parent", name: "Parent", kind: kindIDKey},
			},
		},
		"custom fields by id and by name": {
			requested: []string{"customfield_10011", "Story Points", "Environment Kind", "Epic Link"},
			expected: []selectedField{
				{id: "customfield_10008", name: "Epic Link", kind: kindEpicLink},
				{id: "customfield_10010", name: "Story Points", kind: kindNumber},
				{id: "customfield_10011", name: "Target Date", kind: kindTime},
				{id: "customfield_10012", name: "Environment Kind", kind: kindOption},
			},
		},
		"the same field by id and by name is selected once": {
			requested: []string{"customfield_10010", "Story Points"},
			expected:  []selectedField{{id: "customfield_10010", name: "Story Points", kind: kindNumber}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			selection, err := newTestCatalogue(t).selectFields(t.Context(), tc.requested)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, selection.fields)
		})
	}
}

func TestSelectFieldsDenied(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		requested []string
		expected  []string
	}{
		"denied system field by id":   {requested: []string{"summary"}, expected: []string{`field "summary" can hold personal data`}},
		"denied system field by name": {requested: []string{"Assignee"}, expected: []string{`field "Assignee" can hold personal data`}},
		"denied system field missing from the field list": {
			requested: []string{"reporter"},
			expected:  []string{`field "reporter" is unknown to the site`},
		},
		"custom user picker":      {requested: []string{"customfield_10013"}, expected: []string{`field "customfield_10013" has a type the source does not read`}},
		"custom single-line text": {requested: []string{"Notes"}, expected: []string{`field "Notes" has a type the source does not read`}},
		"field id missing from the field list": {
			requested: []string{"customfield_99999"},
			expected:  []string{`field "customfield_99999" is unknown to the site`},
		},
		"name shared by two fields": {
			requested: []string{"Team"},
			expected:  []string{`field name "Team" is shared by fields customfield_10020, customfield_10021`},
		},
		"every invalid entry is reported": {
			requested: []string{"labels", "description", "customfield_99999"},
			expected:  []string{`field "description" can hold personal data`, `field "customfield_99999" is unknown to the site`},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			selection, err := newTestCatalogue(t).selectFields(t.Context(), tc.requested)
			require.ErrorIs(t, err, errFieldNotAllowed)
			for _, expected := range tc.expected {
				assert.ErrorContains(t, err, expected)
			}
			assert.Empty(t, selection.fields)
		})
	}

	t.Run("every denied system field", func(t *testing.T) {
		t.Parallel()

		denied := []string{
			"summary", "description", "environment", "assignee", "reporter", "creator", "comment", "worklog",
			"attachment", "watches", "votes", "timetracking", "issuelinks", "subtasks", "lastViewed",
		}
		definitions := make([]fieldDefinition, 0, len(denied))
		for _, id := range denied {
			definitions = append(definitions, fieldDefinition{ID: id, Name: id, Schema: fieldSchema{Type: "string", System: id}})
		}
		catalogue := newFieldCatalogue(t.Context(), definitions)

		for _, id := range denied {
			_, err := catalogue.selectFields(t.Context(), []string{id})
			require.ErrorIs(t, err, errFieldNotAllowed, id)
			assert.ErrorContains(t, err, "can hold personal data", id)
		}
	})
}

func TestSelectFieldsNameCollision(t *testing.T) {
	t.Parallel()

	ctx, logs := contextWithLogger(t)
	selection, err := newTestCatalogue(t).selectFields(ctx, []string{"customfield_10020", "customfield_10021", "Story Points"})
	require.NoError(t, err)

	assert.Equal(t, []selectedField{
		{id: "customfield_10010", name: "Story Points", kind: kindNumber},
		{id: "customfield_10020", kind: kindOption},
		{id: "customfield_10021", kind: kindNumber},
	}, selection.fields)

	output := logs.String()
	assert.Contains(t, output, "a field name is shared by several fields, the field is left out of fieldsByName")
	assert.Contains(t, output, "customfield_10020, customfield_10021")
	assert.NotContains(t, output, "Team")
}

func TestRequestFields(t *testing.T) {
	t.Parallel()

	catalogue := newTestCatalogue(t)
	selection, err := catalogue.selectFields(t.Context(), []string{"Story Points", "labels"})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"components", "created", "customfield_10008", "customfield_10010", "duedate", "fixVersions", "issuetype",
		"labels", "parent", "priority", "project", "resolution", "resolutiondate", "securitylevel", "status",
		"updated", "versions",
	}, catalogue.requestFields(selection))

	withoutEpic := newFieldCatalogue(t.Context(), nil)
	assert.NotContains(t, withoutEpic.requestFields(fieldSelection{}), "")
	assert.Len(t, withoutEpic.requestFields(fieldSelection{}), len(systemFieldKinds))
}

func TestCheckConnectionReadsTheFieldCatalogue(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(connectionRoutes(fakeResponse{body: dataCenterServerInfo}, fakeResponse{body: testFieldList}))
	src, _ := newTestSource(t, fake)

	require.NoError(t, src.CheckConnection(t.Context()))
	require.NotNil(t, src.fields)
	assert.Equal(t, testEpicLinkID, src.fields.epicLinkID)
	assert.Contains(t, src.fields.byID, "customfield_10010")
}
