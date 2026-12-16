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
	fieldSecurityLevel = "security"
	fieldSummary       = "summary"
)

// errInvalidField is wrapped in the error of a field selection naming a field the site does not
// know, or a name several fields of the site share.
var errInvalidField = errors.New("invalid field")

// systemFields lists the system fields of a work item the source always reads: they build the
// issue values of every work item and the computations of the signals and of the hours. Every
// other field is read only for the mappings that ask for it.
var systemFields = []string{
	fieldSummary,
	fieldIssueType,
	fieldStatus,
	fieldPriority,
	fieldResolution,
	fieldCreated,
	fieldUpdated,
	fieldResolved,
	fieldDue,
	fieldLabels,
	fieldComponents,
	fieldFixVersions,
	fieldVersions,
	fieldParent,
	fieldProject,
	fieldSecurityLevel,
}

// fieldDefinition is an entry of the field list of the site, reduced to what resolves a field
// selection.
type fieldDefinition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// fieldCatalogue is the field list of the site, read once by the connection check. It resolves
// the fields a mapping asks for, by id or by name.
type fieldCatalogue struct {
	byID map[string]fieldDefinition
	// idsByName lists the ids of the fields carrying each name, sorted: names are not unique.
	idsByName map[string][]string
}

// newFieldCatalogue builds the catalogue of the field list definitions.
func newFieldCatalogue(definitions []fieldDefinition) *fieldCatalogue {
	catalogue := &fieldCatalogue{
		byID:      make(map[string]fieldDefinition, len(definitions)),
		idsByName: make(map[string][]string),
	}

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
	}
	for name := range catalogue.idsByName {
		slices.Sort(catalogue.idsByName[name])
	}

	return catalogue
}

// selectedField is a field a mapping asked for.
type selectedField struct {
	id string
	// name is the key of the field in fieldsByName, empty when the field is left out of it.
	name string
}

// fieldSelection is the resolved list of fields a mapping asked for, sorted by id.
type fieldSelection struct {
	fields []selectedField
}

// selectFields resolves the fields a mapping asks for, each given by id or by name. Any field
// the site knows may be asked for, system or custom: its value is passed on as Jira returns it.
// An unknown field and a name shared by several fields make the selection invalid: the returned
// error, wrapping errInvalidField, names every such entry. A selected field whose name is shared
// by another field of the site is left out of fieldsByName, with a warning naming the ids.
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

// resolveField resolves one entry of a field selection, an id or a name. A system field the
// source always reads is accepted by id even when the field list of the site does not describe
// it.
func (c *fieldCatalogue) resolveField(entry string) (selectedField, error) {
	if definition, found := c.byID[entry]; found {
		return selectedField{id: definition.ID, name: definition.Name}, nil
	}
	if slices.Contains(systemFields, entry) {
		return selectedField{id: entry}, nil
	}

	switch ids := c.idsByName[entry]; len(ids) {
	case 0:
		return selectedField{}, fmt.Errorf("%w: field %q is unknown to the site", errInvalidField, entry)
	case 1:
		definition := c.byID[ids[0]]
		return selectedField{id: definition.ID, name: definition.Name}, nil
	default:
		return selectedField{}, fmt.Errorf("%w: field name %q is shared by fields %s, ask for one of them by id",
			errInvalidField, entry, strings.Join(ids, ", "))
	}
}

// requestFields returns the ids of the fields to ask Jira for when reading work items with
// selection: the system fields always read and the selected fields, sorted and without
// duplicates. Jira is never asked for every field.
func (c *fieldCatalogue) requestFields(selection fieldSelection) []string {
	ids := slices.Clone(systemFields)
	for _, field := range selection.fields {
		ids = append(ids, field.id)
	}

	slices.Sort(ids)
	return slices.Compact(ids)
}
