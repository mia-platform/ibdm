// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"net/url"
)

const (
	componentPathSuffix = "/component"

	queryComponentSource = "componentSource"
	// componentSourceJira asks for the components of Jira itself, not those of Compass.
	componentSourceJira = "jira"

	keyName = "name"
)

// listComponents reads the components of the project with key, following the pages Jira serves
// with its default page size.
func (c *client) listComponents(ctx context.Context, key string) ([]jiraComponent, error) {
	query := url.Values{queryComponentSource: {componentSourceJira}}

	var components []jiraComponent
	err := listPages(ctx, c, projectPath+url.PathEscape(key)+componentPathSuffix, query, func(page []jiraComponent) error {
		components = append(components, page...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return components, nil
}

// componentValues returns the values of the component data type for component of project: its
// normalized values, and the component as Jira returns it under rawValuesKey.
func componentValues(project jiraProject, component jiraComponent) map[string]any {
	return map[string]any{
		projectValuesKey: projectRef(project),
		componentType: map[string]any{
			keyID:   string(component.ID),
			keyName: component.Name,
		},
		rawValuesKey: component.Raw,
	}
}

// syncComponents emits the components of project, targeted at targets.
func (r *syncRun) syncComponents(ctx context.Context, project jiraProject, targets []string) error {
	components, err := r.source.client.listComponents(ctx, project.Key)
	if err != nil {
		return err
	}

	for _, component := range components {
		if err := r.emit(ctx, componentType, componentValues(project, component), targets); err != nil {
			return err
		}
	}
	return nil
}
