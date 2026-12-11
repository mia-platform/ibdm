// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// errInvalidProjectID is returned for a project whose id is not a number: the id is written into
// the queries of the project.
var errInvalidProjectID = errors.New("the id of the project is not a number")

// issueEmission is the part of the values of the issue data type built from a decoded work item.
type issueEmission struct {
	Issue        issueValues    `json:"issue"`
	Fields       map[string]any `json:"fields"`
	FieldsByName map[string]any `json:"fieldsByName"`
}

// issueValuesOf returns the values of the issue data type for record, a work item of project.
func (s *Source) issueValuesOf(project jiraProject, record issueRecord) (map[string]any, error) {
	values, err := toValues(issueEmission{Issue: record.Issue, Fields: record.Fields, FieldsByName: record.FieldsByName})
	if err != nil {
		return nil, err
	}

	if issue, ok := values[issueType].(map[string]any); ok {
		issue[keyURL] = s.site.browseURL(record.Issue.Key)
	}
	values[projectValuesKey] = projectRef(project)
	return values, nil
}

// syncIssues lists the work items of project that the query of group selects and emits each,
// targeted at the mappings of group. A failing page ends the listing: the work items read before
// it are emitted. A work item that cannot be decoded is skipped with a warning.
func (r *syncRun) syncIssues(ctx context.Context, project jiraProject, group issueGroup) error {
	if _, err := strconv.ParseUint(string(project.ID), 10, 64); err != nil {
		return errInvalidProjectID
	}

	catalogue := r.source.fields
	jql := projectQuery(string(project.ID), group.query.jql)
	fields := catalogue.requestFields(group.query.selection)

	return r.source.client.searchIssues(ctx, jql, fields, func(page []json.RawMessage) error {
		for _, raw := range page {
			record, err := catalogue.decodeIssue(ctx, raw, group.query.selection)
			if err != nil {
				r.log.Warn("a work item cannot be decoded, it is skipped", "project", project.Key, "type", issueType, "error", err.Error())
				continue
			}

			values, err := r.source.issueValuesOf(project, record)
			if err != nil {
				return fmt.Errorf("failed to build the values of work item %s: %w", record.Issue.ID, err)
			}
			if err := r.emit(ctx, issueType, values, group.targets); err != nil {
				return err
			}
		}
		return nil
	})
}
