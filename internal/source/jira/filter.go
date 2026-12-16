// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The resources below are decoded into structs holding what the source computes with and what
// builds the normalized values of the data types. Projects and components also keep the object
// as Jira returns it, and work items the fields a mapping asks for, as Jira returns them: what a
// mapping sends on is up to the mapping. No value read reaches a log line or an error.

// jiraTimeLayouts are the layouts of the dates and times Jira returns, tried in order: a date
// and time with milliseconds and a numeric zone, RFC 3339, and a date alone.
var jiraTimeLayouts = []string{
	"2006-01-02T15:04:05.000-0700",
	time.RFC3339Nano,
	time.DateOnly,
}

// errInvalidTime is returned for a date or time in none of jiraTimeLayouts. It never carries
// the text that failed to parse.
var errInvalidTime = errors.New("invalid jira date or time")

// errInvalidID is returned for an id that is neither a string nor a number.
var errInvalidID = errors.New("invalid jira id")

// jiraTime is a date or a date and time read from Jira. A date alone is midnight UTC. It is
// written as an RFC 3339 UTC string.
type jiraTime struct {
	time.Time
}

// UnmarshalJSON implements json.Unmarshaler.
func (t *jiraTime) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return errInvalidTime
	}
	for _, layout := range jiraTimeLayouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			t.Time = parsed
			return nil
		}
	}
	return errInvalidTime
}

// MarshalJSON implements json.Marshaler.
func (t jiraTime) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.UTC().Format(time.RFC3339))
}

// flexibleID is a Jira id, which some resources give as a string and others as a number. It is
// always written as a string.
type flexibleID string

// UnmarshalJSON implements json.Unmarshaler.
func (id *flexibleID) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return errInvalidID
	}
	switch typed := value.(type) {
	case string:
		*id = flexibleID(typed)
	case json.Number:
		*id = flexibleID(typed.String())
	case nil:
		*id = ""
	default:
		return errInvalidID
	}
	return nil
}

// idName is the id and the name of an object: an issue type, a component or a version.
type idName struct {
	ID   flexibleID `json:"id"`
	Name string     `json:"name"`
}

// idKey is the id and the key of a project or a work item.
type idKey struct {
	ID  flexibleID `json:"id"`
	Key string     `json:"key"`
}

// nameRef is the name of an object: a priority, a resolution or a security level.
type nameRef struct {
	Name string `json:"name"`
}

// keyRef is the key of a work item.
type keyRef struct {
	Key string `json:"key"`
}

// issueStatus is the name of a work item status and the key of its category.
type issueStatus struct {
	Name     string `json:"name"`
	Category string `json:"category"`
}

// jiraStatus is the part of a status as Jira returns it that issueStatus keeps.
type jiraStatus struct {
	Name           string `json:"name"`
	StatusCategory struct {
		Key string `json:"key"`
	} `json:"statusCategory"`
}

// jiraProject is a project: the parts of it that build the normalized project values, and the
// whole object as Jira returns it. Deleted tells a project in the recycle bin.
type jiraProject struct {
	ID              flexibleID `json:"id"`
	Key             string     `json:"key"`
	Name            string     `json:"name"`
	ProjectTypeKey  string     `json:"projectTypeKey"`
	ProjectCategory *idName    `json:"projectCategory"`
	Archived        bool       `json:"archived"`
	Deleted         bool       `json:"deleted"`
	// Raw is the project as Jira returns it, nil for a project built from a reference.
	Raw map[string]any `json:"-"`
}

// UnmarshalJSON implements json.Unmarshaler, keeping the decoded object in Raw.
func (p *jiraProject) UnmarshalJSON(data []byte) error {
	type plain jiraProject
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	raw, err := decodeObject(data)
	if err != nil {
		return err
	}
	*p = jiraProject(decoded)
	p.Raw = raw
	return nil
}

// jiraComponent is a component: the parts of it that build the normalized component values, and
// the whole object as Jira returns it.
type jiraComponent struct {
	ID        flexibleID `json:"id"`
	Name      string     `json:"name"`
	ProjectID flexibleID `json:"projectId"`
	// Raw is the component as Jira returns it.
	Raw map[string]any `json:"-"`
}

// UnmarshalJSON implements json.Unmarshaler, keeping the decoded object in Raw.
func (c *jiraComponent) UnmarshalJSON(data []byte) error {
	type plain jiraComponent
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	raw, err := decodeObject(data)
	if err != nil {
		return err
	}
	*c = jiraComponent(decoded)
	c.Raw = raw
	return nil
}

// decodeObject decodes data, a JSON object, into the generic form the mapping templates read:
// maps keyed by the JSON names, numbers as float64 and null as nil.
func decodeObject(data []byte) (map[string]any, error) {
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	return object, nil
}

// epicHierarchyLevel is the hierarchy level of the issue type of an epic.
const epicHierarchyLevel = 1

// jiraParent is the part of the parent of a work item the source reads: its id, its key and the
// hierarchy level of its issue type, which tells an epic. The hierarchy level is not emitted.
type jiraParent struct {
	ID     flexibleID `json:"id"`
	Key    string     `json:"key"`
	Fields struct {
		IssueType *struct {
			HierarchyLevel *int `json:"hierarchyLevel"`
		} `json:"issuetype"` //nolint:tagliatelle // Jira names the field issuetype
	} `json:"fields"`
}

// isEpic reports whether the parent is an epic.
func (p jiraParent) isEpic() bool {
	issueType := p.Fields.IssueType
	return issueType != nil && issueType.HierarchyLevel != nil && *issueType.HierarchyLevel == epicHierarchyLevel
}

// jiraWorklog is the part of a worklog the hours totals need: when it started and how long it
// lasted. No data type carries single worklogs, so nothing else of them is read.
type jiraWorklog struct {
	Started          *jiraTime `json:"started"`
	TimeSpentSeconds int64     `json:"timeSpentSeconds"`
}

// worklogPage is a page of the worklogs of a work item.
type worklogPage struct {
	pageInfo

	Worklogs []jiraWorklog `json:"worklogs"`
}

// webhookPayload is the part of a webhook delivery that tells the source what to read again: the
// event name and the ids of what changed, plus the start time of a worklog, which tells the month
// it counts in, and the names of the fields a work item change touched. The source reads the
// current state from Jira rather than from the delivery, so nothing else of it is decoded.
type webhookPayload struct {
	WebhookEvent string `json:"webhookEvent"`
	Issue        *struct {
		ID     flexibleID `json:"id"`
		Fields struct {
			Project *idKey `json:"project"`
		} `json:"fields"`
	} `json:"issue"`
	Project *idKey `json:"project"`
	Worklog *struct {
		IssueID flexibleID `json:"issueId"`
		Started *jiraTime  `json:"started"`
	} `json:"worklog"`
	// Changelog keeps the names and ids of the fields a change touched, which tell a move to
	// another project.
	Changelog *struct {
		Items []changelogField `json:"items"`
	} `json:"changelog"`
}

// changelogField is the field an item of the change log of a work item event changed.
type changelogField struct {
	Field   string `json:"field"`
	FieldID string `json:"fieldId"`
}

// changesProject reports whether the change log of the event shows a change of the project of
// the work item, that is a move to another project.
func (p webhookPayload) changesProject() bool {
	if p.Changelog == nil {
		return false
	}
	for _, item := range p.Changelog.Items {
		if strings.EqualFold(item.Field, fieldProject) || item.FieldID == fieldProject {
			return true
		}
	}
	return false
}

// decodeWebhookPayload decodes a webhook delivery. The error never carries the body.
func decodeWebhookPayload(body []byte) (webhookPayload, error) {
	var payload webhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return webhookPayload{}, errors.New("failed to decode the webhook payload")
	}
	return payload, nil
}

// issueValues is the normalized form of the system fields of a work item the source always
// reads, and its epic, its parent when the parent is an epic. Absent values are null and absent
// lists are empty, so every key is always present. A blank summary, or one that is not a string,
// is null.
type issueValues struct {
	ID            flexibleID   `json:"id"`
	Key           string       `json:"key"`
	Summary       *string      `json:"summary"`
	IssueType     *idName      `json:"issueType"`
	Status        *issueStatus `json:"status"`
	Priority      *nameRef     `json:"priority"`
	Resolution    *nameRef     `json:"resolution"`
	Created       *jiraTime    `json:"created"`
	Updated       *jiraTime    `json:"updated"`
	Resolved      *jiraTime    `json:"resolved"`
	Due           *jiraTime    `json:"due"`
	Labels        []string     `json:"labels"`
	Components    []idName     `json:"components"`
	FixVersions   []idName     `json:"fixVersions"`
	Versions      []idName     `json:"versions"`
	SecurityLevel *nameRef     `json:"securityLevel"`
	Parent        *idKey       `json:"parent"`
	Epic          *keyRef      `json:"epic"`
}

// issueRecord is a decoded work item: its normalized system fields, its project, and the fields
// a mapping selected, keyed by id and by name, as Jira returns them.
type issueRecord struct {
	Issue        issueValues    `json:"issue"`
	Project      *idKey         `json:"project"`
	Fields       map[string]any `json:"fields"`
	FieldsByName map[string]any `json:"fieldsByName"`
}

// rawIssue is a work item as Jira returns it, its fields not decoded yet.
type rawIssue struct {
	ID     flexibleID                 `json:"id"`
	Key    string                     `json:"key"`
	Fields map[string]json.RawMessage `json:"fields"`
}

// decodeIssue decodes a work item of a search or of a single read: the system fields the source
// always reads, its epic, and the fields of selection, whose values are kept as Jira returns
// them, null when Jira returns none. The errors name field and work item ids only.
func (c *fieldCatalogue) decodeIssue(data []byte, selection fieldSelection) (issueRecord, error) {
	var raw rawIssue
	if err := json.Unmarshal(data, &raw); err != nil {
		return issueRecord{}, errors.New("failed to decode a work item")
	}

	values, project, err := decodeSystemFields(raw)
	if err != nil {
		return issueRecord{}, err
	}

	record := issueRecord{
		Issue:        values,
		Project:      project,
		Fields:       make(map[string]any, len(selection.fields)),
		FieldsByName: make(map[string]any, len(selection.fields)),
	}

	for _, field := range selection.fields {
		var value any
		if err := decodeField(raw.Fields[field.id], &value); err != nil {
			return issueRecord{}, fmt.Errorf("failed to decode field %s of work item %s", field.id, raw.ID)
		}
		record.Fields[field.id] = value
		if field.name != "" {
			record.FieldsByName[field.name] = value
		}
	}

	return record, nil
}

// decodeSystemFields decodes the system fields the source always reads and the epic of raw. The parent keeps its
// id and key, and is also the epic when its issue type is an epic.
func decodeSystemFields(raw rawIssue) (issueValues, *idKey, error) {
	values := issueValues{ID: raw.ID, Key: raw.Key}
	var project *idKey
	var parent *jiraParent
	var status *jiraStatus

	targets := []struct {
		id     string
		target any
	}{
		{fieldIssueType, &values.IssueType},
		{fieldPriority, &values.Priority},
		{fieldResolution, &values.Resolution},
		{fieldCreated, &values.Created},
		{fieldUpdated, &values.Updated},
		{fieldResolved, &values.Resolved},
		{fieldDue, &values.Due},
		{fieldLabels, &values.Labels},
		{fieldComponents, &values.Components},
		{fieldFixVersions, &values.FixVersions},
		{fieldVersions, &values.Versions},
		{fieldSecurityLevel, &values.SecurityLevel},
		{fieldStatus, &status},
		{fieldParent, &parent},
		{fieldProject, &project},
	}
	for _, target := range targets {
		if err := decodeField(raw.Fields[target.id], target.target); err != nil {
			return issueValues{}, nil, fmt.Errorf("failed to decode field %s of work item %s", target.id, raw.ID)
		}
	}

	values.Summary = decodeSummary(raw.Fields[fieldSummary])

	if status != nil {
		values.Status = &issueStatus{Name: status.Name, Category: status.StatusCategory.Key}
	}

	if parent != nil {
		values.Parent = &idKey{ID: parent.ID, Key: parent.Key}
		if parent.isEpic() {
			values.Epic = &keyRef{Key: parent.Key}
		}
	}

	values.Labels = nonNil(values.Labels)
	values.Components = nonNil(values.Components)
	values.FixVersions = nonNil(values.FixVersions)
	values.Versions = nonNil(values.Versions)

	return values, project, nil
}

// decodeSummary returns the summary in raw, or nil when raw is missing, null, blank or not a
// string: a summary of an unexpected shape never fails the work item.
func decodeSummary(raw json.RawMessage) *string {
	var summary string
	if isNull(raw) || json.Unmarshal(raw, &summary) != nil || strings.TrimSpace(summary) == "" {
		return nil
	}
	return &summary
}

// decodeField decodes raw into target, leaving target untouched when raw is missing or null.
func decodeField(raw json.RawMessage, target any) error {
	if isNull(raw) {
		return nil
	}
	return json.Unmarshal(raw, target)
}

// isNull reports whether raw is missing or the JSON null.
func isNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// nonNil returns list, or an empty list when it is nil, so that it is written as [] in JSON.
func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}
