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
	// testEpicLinkID is the id of the Epic Link field of testFieldList: the source does not use it
	// to tell the epic of a work item, which is its parent.
	testEpicLinkID = "customfield_10008"
	// testRequestTypeID is the id of the Request Type field of testFieldList, a Jira Service
	// Management field.
	testRequestTypeID = "customfield_10030"
)

// testFieldList is a field list of a fictional site: system fields, custom fields of every kind,
// among them the Epic Link field, a user picker, a text field and a Jira Service Management
// field, and two custom fields sharing the name Team.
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
	{"id":"customfield_10021","name":"Team","custom":true,"schema":{"type":"number","custom":"com.atlassian.jira.plugin.system.customfieldtypes:float","customId":10021}},
	{"id":"customfield_10030","name":"Request Type","custom":true,"schema":{"type":"sd-customerrequesttype","custom":"com.atlassian.servicedesk:vp-origin","customId":10030}}
]`

// newTestCatalogue returns the catalogue of testFieldList.
func newTestCatalogue(t *testing.T) *fieldCatalogue {
	t.Helper()

	var definitions []fieldDefinition
	require.NoError(t, json.Unmarshal([]byte(testFieldList), &definitions))
	return newFieldCatalogue(definitions)
}

func TestNewFieldCatalogue(t *testing.T) {
	t.Parallel()

	t.Run("entries without id and repeated ids are skipped", func(t *testing.T) {
		t.Parallel()

		catalogue := newFieldCatalogue([]fieldDefinition{
			{Name: "No Id"},
			{ID: "customfield_10010", Name: "Story Points"},
			{ID: "customfield_10010", Name: "Story Points"},
		})
		assert.Len(t, catalogue.byID, 1)
		assert.Equal(t, []string{"customfield_10010"}, catalogue.idsByName["Story Points"])
	})
}

func TestSelectFields(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		definitions string
		requested   []string
		expected    []selectedField
	}{
		"nothing requested": {
			requested: nil,
			expected:  []selectedField{},
		},
		"system fields by id": {
			requested: []string{"labels", "summary", "issuetype"},
			expected: []selectedField{
				{id: "issuetype", name: "Issue Type"},
				{id: "labels", name: "Labels"},
				{id: "summary", name: "Summary"},
			},
		},
		"system fields by name": {
			requested: []string{"Fix Version/s", "Parent", "Description", "Assignee"},
			expected: []selectedField{
				{id: "assignee", name: "Assignee"},
				{id: "description", name: "Description"},
				{id: "fixVersions", name: "Fix Version/s"},
				{id: "parent", name: "Parent"},
			},
		},
		"custom fields of every type, by id and by name": {
			requested: []string{"customfield_10011", "Story Points", "Reviewer", "Notes", "Epic Link", "Request Type"},
			expected: []selectedField{
				{id: "customfield_10008", name: "Epic Link"},
				{id: "customfield_10010", name: "Story Points"},
				{id: "customfield_10011", name: "Target Date"},
				{id: "customfield_10013", name: "Reviewer"},
				{id: "customfield_10014", name: "Notes"},
				{id: testRequestTypeID, name: "Request Type"},
			},
		},
		"the same field by id and by name is selected once": {
			requested: []string{"customfield_10010", "Story Points"},
			expected:  []selectedField{{id: "customfield_10010", name: "Story Points"}},
		},
		"a system field always read, on a site whose field list does not describe it": {
			definitions: `[]`,
			requested:   []string{"status"},
			expected:    []selectedField{{id: "status"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			definitions := tc.definitions
			if definitions == "" {
				definitions = testFieldList
			}
			var list []fieldDefinition
			require.NoError(t, json.Unmarshal([]byte(definitions), &list))

			selection, err := newFieldCatalogue(list).selectFields(t.Context(), tc.requested)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, selection.fields)
		})
	}
}

func TestSelectFieldsInvalid(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		requested []string
		expected  []string
	}{
		"system field missing from the field list": {
			requested: []string{"reporter"},
			expected:  []string{`field "reporter" is unknown to the site`},
		},
		"field id missing from the field list": {
			requested: []string{"customfield_99999"},
			expected:  []string{`field "customfield_99999" is unknown to the site`},
		},
		"name shared by two fields": {
			requested: []string{"Team"},
			expected:  []string{`field name "Team" is shared by fields customfield_10020, customfield_10021`},
		},
		"every invalid entry is reported": {
			requested: []string{"labels", "reporter", "customfield_99999"},
			expected:  []string{`field "reporter" is unknown to the site`, `field "customfield_99999" is unknown to the site`},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			selection, err := newTestCatalogue(t).selectFields(t.Context(), tc.requested)
			require.ErrorIs(t, err, errInvalidField)
			for _, expected := range tc.expected {
				assert.ErrorContains(t, err, expected)
			}
			assert.Empty(t, selection.fields)
		})
	}
}

func TestSelectFieldsNameCollision(t *testing.T) {
	t.Parallel()

	ctx, logs := contextWithLogger(t)
	selection, err := newTestCatalogue(t).selectFields(ctx, []string{"customfield_10020", "customfield_10021", "Story Points"})
	require.NoError(t, err)

	assert.Equal(t, []selectedField{
		{id: "customfield_10010", name: "Story Points"},
		{id: "customfield_10020"},
		{id: "customfield_10021"},
	}, selection.fields)

	output := logs.String()
	assert.Contains(t, output, "a field name is shared by several fields, the field is left out of fieldsByName")
	assert.Contains(t, output, "customfield_10020, customfield_10021")
	assert.NotContains(t, output, "Team")
}

func TestRequestFields(t *testing.T) {
	t.Parallel()

	catalogue := newTestCatalogue(t)
	selection, err := catalogue.selectFields(t.Context(), []string{"Story Points", "labels", "Summary", "Reviewer"})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"components", "created", "customfield_10010", "customfield_10013", "duedate", "fixVersions", "issuetype",
		"labels", "parent", "priority", "project", "resolution", "resolutiondate", "security", "status",
		"summary", "updated", "versions",
	}, catalogue.requestFields(selection), "the fixed fields and the selected ones, each once")

	fixed := catalogue.requestFields(fieldSelection{})
	assert.Equal(t, testIssueFields, fixed, "with no selection only the fixed fields are asked for")
	assert.Contains(t, fixed, "summary", "the summary is a fixed field")
	assert.NotContains(t, fixed, testEpicLinkID)
	assert.NotContains(t, fixed, "*all")
}

func TestCheckConnectionReadsTheFieldCatalogue(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(connectionRoutes(fakeResponse{body: testServerInfo}, fakeResponse{body: testFieldList}))
	src, _ := newTestSource(t, fake)

	require.NoError(t, src.CheckConnection(t.Context()))
	require.NotNil(t, src.fields)
	assert.Contains(t, src.fields.byID, "customfield_10010")
}
