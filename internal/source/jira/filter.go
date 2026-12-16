// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
)

// The resources below are decoded into structs that hold only the allowed fields, so that
// everything else in a Jira response, including every person and every free text but the
// summary a mapping asks for, is dropped by the JSON decoder and never reaches an emission. No
// value read, the summary included, reaches a log line or an error.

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

// idName is an object reduced to its id and name: an issue type, a component or a version.
type idName struct {
	ID   flexibleID `json:"id"`
	Name string     `json:"name"`
}

// idKey is a project or a work item reduced to its id and key.
type idKey struct {
	ID  flexibleID `json:"id"`
	Key string     `json:"key"`
}

// nameRef is an object reduced to its name: a priority, a resolution or a security level.
type nameRef struct {
	Name string `json:"name"`
}

// keyRef is a work item reduced to its key.
type keyRef struct {
	Key string `json:"key"`
}

// option is a select option reduced to its id and value.
type option struct {
	ID    flexibleID `json:"id"`
	Value string     `json:"value"`
}

// optionWithChild is a cascading select option with its child option, null when none is set.
type optionWithChild struct {
	ID    flexibleID `json:"id"`
	Value string     `json:"value"`
	Child *option    `json:"child"`
}

// issueStatus is a work item status reduced to its name and the key of its category.
type issueStatus struct {
	Name     string `json:"name"`
	Category string `json:"category"`
}

// jiraStatus is a status as Jira returns it, reduced to what issueStatus keeps.
type jiraStatus struct {
	Name           string `json:"name"`
	StatusCategory struct {
		Key string `json:"key"`
	} `json:"statusCategory"`
}

// jiraProject is a project reduced to the allowed fields: its lead, its description and who
// archived or deleted it are dropped. Deleted tells a project in the recycle bin.
type jiraProject struct {
	ID              flexibleID `json:"id"`
	Key             string     `json:"key"`
	Name            string     `json:"name"`
	ProjectTypeKey  string     `json:"projectTypeKey"`
	ProjectCategory *idName    `json:"projectCategory"`
	Archived        bool       `json:"archived"`
	Deleted         bool       `json:"deleted"`
}

// jiraComponent is a component reduced to the allowed fields: its lead, assignee and
// description are dropped.
type jiraComponent struct {
	ID        flexibleID `json:"id"`
	Name      string     `json:"name"`
	ProjectID flexibleID `json:"projectId"`
}

// epicHierarchyLevel is the hierarchy level of the issue type of an epic.
const epicHierarchyLevel = 1

// jiraParent is the parent of a work item reduced to its id, its key and the hierarchy level of
// its issue type, which tells an epic: its summary, status, priority and everything else are
// dropped. The hierarchy level is never emitted.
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

// jiraWorklog is a worklog reduced to when it started and how long it lasted: its author and
// comment are dropped.
type jiraWorklog struct {
	Started          *jiraTime `json:"started"`
	TimeSpentSeconds int64     `json:"timeSpentSeconds"`
}

// worklogPage is a page of the worklogs of a work item.
type worklogPage struct {
	pageInfo

	Worklogs []jiraWorklog `json:"worklogs"`
}

// webhookPayload is a webhook delivery reduced to the event name and the ids that tell what
// changed, plus the start time of a worklog, which tells the month it counts in, and the names
// of the fields a work item change touched: the bodies of work items, worklogs and people, and
// the values in the change log, are dropped.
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
	// Changelog keeps only the names and ids of the fields a change touched, never their old or
	// new values, nor who changed them.
	Changelog *struct {
		Items []changelogField `json:"items"`
	} `json:"changelog"`
}

// changelogField is an item of the change log of a work item event, reduced to the field it
// changed.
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

// issueValues is a work item reduced to the allowed system fields and its epic, its parent when
// the parent is an epic. Absent values are null and absent lists are empty, so every key is
// always present. Summary is set only when the selection of the read asks for it and Jira
// returns a value that is not blank.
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

// issueRecord is a decoded work item: its allowed system fields, its project, and the fields a
// mapping selected, keyed by id and by name.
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

// decodeIssue decodes a work item of a search or of a single read, keeping only the allowed
// system fields, its epic and the fields of selection. The summary, when selection asks for it,
// goes to the summary key of the work item, never to fields or fieldsByName. A field of the
// response that is not allowed is dropped with a warning naming its id. A selected field whose
// value cannot be decoded is null, with a warning naming its id. The errors name field and work
// item ids only.
func (c *fieldCatalogue) decodeIssue(ctx context.Context, data []byte, selection fieldSelection) (issueRecord, error) {
	log := logger.FromContext(ctx).WithName(loggerName)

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

	allowed := make(map[string]bool, len(systemFieldKinds)+len(selection.fields))
	for id := range systemFieldKinds {
		allowed[id] = true
	}

	for _, field := range selection.fields {
		allowed[field.id] = true
		value, err := decodeValue(field.kind, raw.Fields[field.id])
		if err != nil {
			log.Warn("a field of a work item cannot be decoded, it is left empty", "issue", string(raw.ID), "field", field.id)
			value = nil
		}
		if field.isSummary() {
			if text, ok := value.(string); ok {
				record.Issue.Summary = &text
			}
			continue
		}
		record.Fields[field.id] = value
		if field.name != "" {
			record.FieldsByName[field.name] = value
		}
	}

	var dropped []string
	for id := range raw.Fields {
		if !allowed[id] {
			dropped = append(dropped, id)
		}
	}
	if len(dropped) > 0 {
		slices.Sort(dropped)
		log.Warn("fields of a work item are not allowed and were dropped", "issue", string(raw.ID), "fields", strings.Join(dropped, ", "))
	}

	return record, nil
}

// decodeSystemFields decodes the allowed system fields and the epic of raw. The parent keeps its
// id and key, and is also the epic when its issue type is an epic.
func decodeSystemFields(raw rawIssue) (issueValues, *idKey, error) {
	values := issueValues{ID: raw.ID, Key: raw.Key}
	var project *idKey
	var parent *jiraParent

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
		{fieldParent, &parent},
		{fieldProject, &project},
	}
	for _, target := range targets {
		if err := decodeField(raw.Fields[target.id], target.target); err != nil {
			return issueValues{}, nil, fmt.Errorf("failed to decode field %s of work item %s", target.id, raw.ID)
		}
	}

	status, err := decodeValue(kindStatus, raw.Fields[fieldStatus])
	if err != nil {
		return issueValues{}, nil, fmt.Errorf("failed to decode field %s of work item %s", fieldStatus, raw.ID)
	}
	if status != nil {
		values.Status = new(status.(issueStatus))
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

// valueDecoders decodes the value of a field by its kind.
var valueDecoders = map[valueKind]func(json.RawMessage) (any, error){
	kindNumber:          decoderOf[float64],
	kindTime:            decoderOf[jiraTime],
	kindString:          decoderOf[string],
	kindStringList:      decoderOf[[]string],
	kindOption:          decoderOf[option],
	kindOptionWithChild: decoderOf[optionWithChild],
	kindOptionList:      decoderOf[[]option],
	kindIDName:          decoderOf[idName],
	kindIDNameList:      decoderOf[[]idName],
	kindIDKey:           decoderOf[idKey],
	kindName:            decoderOf[nameRef],
	kindStatus:          decodeStatus,
	kindSummary:         decodeSummary,
}

// decodeValue decodes the value of a field of the given kind. A missing or null value is nil.
func decodeValue(kind valueKind, raw json.RawMessage) (any, error) {
	decoder, ok := valueDecoders[kind]
	if !ok {
		return nil, errFieldNotAllowed
	}
	if isNull(raw) {
		return nil, nil
	}
	return decoder(raw)
}

// decoderOf decodes raw into a value of type T.
func decoderOf[T any](raw json.RawMessage) (any, error) {
	return decodeAs[T](raw)
}

// decodeStatus decodes a status into its name and the key of its category.
func decodeStatus(raw json.RawMessage) (any, error) {
	status, err := decodeAs[jiraStatus](raw)
	if err != nil {
		return nil, err
	}
	return issueStatus{Name: status.Name, Category: status.StatusCategory.Key}, nil
}

// decodeSummary decodes a summary into a string, nil when it is blank.
func decodeSummary(raw json.RawMessage) (any, error) {
	text, err := decodeAs[string](raw)
	if err != nil || strings.TrimSpace(text) == "" {
		return nil, err
	}
	return text, nil
}

// decodeAs decodes raw into a value of type T.
func decodeAs[T any](raw json.RawMessage) (T, error) {
	var value T
	err := json.Unmarshal(raw, &value)
	return value, err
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
