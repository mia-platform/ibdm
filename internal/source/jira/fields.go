// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mia-platform/ibdm/internal/logger"
)

const (
	// standardCustomTypePrefix starts the custom types Jira itself provides.
	standardCustomTypePrefix = "com.atlassian.jira.plugin.system.customfieldtypes:"
	// urlCustomType is the custom type of a URL field, the only free-form string allowed.
	urlCustomType = standardCustomTypePrefix + "url"
	// labelsCustomType is the custom type of a labels field, the only list of strings allowed.
	labelsCustomType = standardCustomTypePrefix + "labels"
	// epicLinkCustomType is the custom type of the Epic Link field, which links a work item of a
	// company-managed project to its epic.
	epicLinkCustomType = "com.pyxis.greenhopper.jira:gh-epic-link"
	// serviceManagementCustomTypePrefix starts the custom types of Jira Service Management,
	// which carry requests, participants and approvals: none of them is allowed.
	serviceManagementCustomTypePrefix = "com.atlassian.servicedesk"
	// serviceManagementCustomTypeMarker marks the Jira Service Management custom types that do
	// not start with serviceManagementCustomTypePrefix.
	serviceManagementCustomTypeMarker = ":sd-"
)

// The schema types and item types of the field list that the allow table reads.
const (
	schemaAny             = "any"
	schemaArray           = "array"
	schemaComponent       = "component"
	schemaDate            = "date"
	schemaDatetime        = "datetime"
	schemaNumber          = "number"
	schemaOption          = "option"
	schemaOptionWithChild = "option-with-child"
	schemaProject         = "project"
	schemaString          = "string"
	schemaVersion         = "version"
)

// The ids of the system fields of a work item that the source reads.
const (
	fieldIssueType     = "issuetype"
	fieldStatus        = "status"
	fieldPriority      = "priority"
	fieldResolution    = "resolution"
	fieldCreated       = "created"
	fieldUpdated       = "updated"
	fieldResolved      = "resolutiondate"
	fieldDue           = "duedate"
	fieldLabels        = "labels"
	fieldComponents    = "components"
	fieldFixVersions   = "fixVersions"
	fieldVersions      = "versions"
	fieldParent        = "parent"
	fieldProject       = "project"
	fieldSecurityLevel = "securitylevel"
)

// errFieldNotAllowed is wrapped in the error of a field selection naming a field the source
// does not read: a field that can hold personal data, a field of a type outside the allow table,
// or a field the site does not know.
var errFieldNotAllowed = errors.New("field not allowed")

// valueKind tells how the value of an allowed field is decoded. Every kind keeps only the parts
// of the value that cannot identify a person.
type valueKind int

const (
	// kindDenied marks a field the source never reads.
	kindDenied valueKind = iota
	// kindNumber decodes a number.
	kindNumber
	// kindTime decodes a date or a date and time into an RFC 3339 UTC string.
	kindTime
	// kindString decodes a string.
	kindString
	// kindStringList decodes a list of strings.
	kindStringList
	// kindOption decodes a select option into its id and value.
	kindOption
	// kindOptionWithChild decodes a cascading select option into its id, value and child option.
	kindOptionWithChild
	// kindOptionList decodes a list of select options into their ids and values.
	kindOptionList
	// kindIDName decodes an object into its id and name.
	kindIDName
	// kindIDNameList decodes a list of objects into their ids and names.
	kindIDNameList
	// kindIDKey decodes a project or a work item into its id and key.
	kindIDKey
	// kindName decodes an object into its name.
	kindName
	// kindStatus decodes a status into its name and the key of its category.
	kindStatus
	// kindEpicLink decodes the Epic Link value, a work item key, into a key reference.
	kindEpicLink
)

// systemFieldKinds lists the system fields of a work item the source reads, with how each is
// decoded. Every other system field is denied: summaries, descriptions, comments, worklogs,
// attachments, people, watchers, votes, time tracking, links and sub-tasks can all carry
// personal data.
var systemFieldKinds = map[string]valueKind{
	fieldIssueType:     kindIDName,
	fieldStatus:        kindStatus,
	fieldPriority:      kindName,
	fieldResolution:    kindName,
	fieldCreated:       kindTime,
	fieldUpdated:       kindTime,
	fieldResolved:      kindTime,
	fieldDue:           kindTime,
	fieldLabels:        kindStringList,
	fieldComponents:    kindIDNameList,
	fieldFixVersions:   kindIDNameList,
	fieldVersions:      kindIDNameList,
	fieldParent:        kindIDKey,
	fieldProject:       kindIDKey,
	fieldSecurityLevel: kindName,
}

// fieldSchema is the schema of a field in the field list.
type fieldSchema struct {
	Type   string `json:"type"`
	Items  string `json:"items"`
	System string `json:"system"`
	Custom string `json:"custom"`
}

// fieldDefinition is an entry of the field list of the site.
type fieldDefinition struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Custom bool        `json:"custom"`
	Schema fieldSchema `json:"schema"`
}

// customFieldKind returns how a custom field with schema is decoded, or kindDenied when its
// type is not on the allow table. The table fails closed: user and group pickers, free text and
// every pair not listed are denied.
func customFieldKind(schema fieldSchema) valueKind {
	if strings.HasPrefix(schema.Custom, serviceManagementCustomTypePrefix) ||
		strings.Contains(schema.Custom, serviceManagementCustomTypeMarker) {
		return kindDenied
	}

	switch schema.Type {
	case schemaNumber:
		return kindNumber
	case schemaDate, schemaDatetime:
		return kindTime
	case schemaString:
		if schema.Custom == urlCustomType {
			return kindString
		}
	case schemaOption:
		return kindOption
	case schemaOptionWithChild:
		return kindOptionWithChild
	case schemaVersion:
		return kindIDName
	case schemaProject:
		return kindIDKey
	case schemaAny:
		if schema.Custom == epicLinkCustomType {
			return kindEpicLink
		}
	case schemaArray:
		return customListKind(schema)
	}

	return kindDenied
}

// customListKind returns how a custom field holding a list is decoded, or kindDenied.
func customListKind(schema fieldSchema) valueKind {
	switch schema.Items {
	case schemaOption:
		return kindOptionList
	case schemaString:
		if schema.Custom == labelsCustomType {
			return kindStringList
		}
	case schemaVersion, schemaComponent:
		return kindIDNameList
	}

	return kindDenied
}

// fieldCatalogue is the field list of the site, read once by the connection check. It decides
// which fields a mapping may ask for and how their values are decoded.
type fieldCatalogue struct {
	byID map[string]fieldDefinition
	// idsByName lists the ids of the fields carrying each name, sorted: names are not unique.
	idsByName map[string][]string
	// epicLinkID is the id of the Epic Link field, empty when the site has none or more than one.
	epicLinkID string
}

// newFieldCatalogue builds the catalogue of the field list definitions. The Epic Link field is
// found by its custom type, since its id differs from site to site; with more than one such
// field the epic of a work item cannot be told, and none is used.
func newFieldCatalogue(ctx context.Context, definitions []fieldDefinition) *fieldCatalogue {
	log := logger.FromContext(ctx).WithName(loggerName)

	catalogue := &fieldCatalogue{
		byID:      make(map[string]fieldDefinition, len(definitions)),
		idsByName: make(map[string][]string),
	}

	var epicLinkIDs []string
	for _, definition := range definitions {
		if definition.ID == "" {
			continue
		}
		if _, seen := catalogue.byID[definition.ID]; seen {
			continue
		}
		catalogue.byID[definition.ID] = definition
		if definition.Name != "" {
			catalogue.idsByName[definition.Name] = append(catalogue.idsByName[definition.Name], definition.ID)
		}
		if definition.Custom && definition.Schema.Custom == epicLinkCustomType {
			epicLinkIDs = append(epicLinkIDs, definition.ID)
		}
	}
	for name := range catalogue.idsByName {
		slices.Sort(catalogue.idsByName[name])
	}

	slices.Sort(epicLinkIDs)
	switch len(epicLinkIDs) {
	case 0:
		log.Debug("the site has no epic link field, work items have no epic")
	case 1:
		catalogue.epicLinkID = epicLinkIDs[0]
	default:
		log.Warn("the site has several epic link fields, work items have no epic", "fields", strings.Join(epicLinkIDs, ", "))
	}

	return catalogue
}

// selectedField is a field a mapping asked for.
type selectedField struct {
	id string
	// name is the key of the field in fieldsByName, empty when the field is left out of it.
	name string
	kind valueKind
}

// fieldSelection is the resolved list of fields a mapping asked for, sorted by id.
type fieldSelection struct {
	fields []selectedField
}

// selectFields resolves the fields a mapping asks for, each given by id or by name. A field
// that can hold personal data, a custom field of a type outside the allow table, an unknown
// field and a name shared by several fields make the selection invalid: the returned error,
// wrapping errFieldNotAllowed, names every such entry. A selected field whose name is shared by
// another field of the site is left out of fieldsByName, with a warning naming the ids.
func (c *fieldCatalogue) selectFields(ctx context.Context, requested []string) (fieldSelection, error) {
	log := logger.FromContext(ctx).WithName(loggerName)

	selected := make(map[string]selectedField, len(requested))
	var errs []error
	for _, entry := range requested {
		field, err := c.resolveField(entry)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		selected[field.id] = field
	}
	if len(errs) > 0 {
		return fieldSelection{}, errors.Join(errs...)
	}

	selection := fieldSelection{fields: make([]selectedField, 0, len(selected))}
	for _, id := range slices.Sorted(maps.Keys(selected)) {
		field := selected[id]
		if ids := c.idsByName[field.name]; len(ids) > 1 {
			log.Warn("a field name is shared by several fields, the field is left out of fieldsByName", "fields", strings.Join(ids, ", "))
			field.name = ""
		}
		selection.fields = append(selection.fields, field)
	}

	return selection, nil
}

// resolveField resolves one entry of a field selection, an id or a name.
func (c *fieldCatalogue) resolveField(entry string) (selectedField, error) {
	if kind, ok := systemFieldKinds[entry]; ok {
		return selectedField{id: entry, name: c.byID[entry].Name, kind: kind}, nil
	}

	definition, found := c.byID[entry]
	if !found {
		switch ids := c.idsByName[entry]; len(ids) {
		case 0:
			return selectedField{}, fmt.Errorf("%w: field %q is unknown to the site", errFieldNotAllowed, entry)
		case 1:
			definition = c.byID[ids[0]]
		default:
			return selectedField{}, fmt.Errorf("%w: field name %q is shared by fields %s, ask for one of them by id",
				errFieldNotAllowed, entry, strings.Join(ids, ", "))
		}
	}

	if !definition.Custom {
		kind, ok := systemFieldKinds[definition.ID]
		if !ok {
			return selectedField{}, fmt.Errorf("%w: field %q can hold personal data", errFieldNotAllowed, entry)
		}
		return selectedField{id: definition.ID, name: definition.Name, kind: kind}, nil
	}

	kind := customFieldKind(definition.Schema)
	if kind == kindDenied {
		return selectedField{}, fmt.Errorf("%w: field %q has a type the source does not read", errFieldNotAllowed, entry)
	}
	return selectedField{id: definition.ID, name: definition.Name, kind: kind}, nil
}

// requestFields returns the ids of the fields to ask Jira for when reading work items with
// selection: the allowed system fields, the Epic Link field when the site has one, and the
// selected fields, sorted and without duplicates.
func (c *fieldCatalogue) requestFields(selection fieldSelection) []string {
	ids := slices.Collect(maps.Keys(systemFieldKinds))
	if c.epicLinkID != "" {
		ids = append(ids, c.epicLinkID)
	}
	for _, field := range selection.fields {
		ids = append(ids, field.id)
	}

	slices.Sort(ids)
	return slices.Compact(ids)
}
