// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"net/url"
)

const (
	componentsPathSuffix = "/components"

	keyName = "name"
)

// listComponents reads the components of the project with key. Jira returns them all at once.
func (c *client) listComponents(ctx context.Context, key string) ([]jiraComponent, error) {
	var components []jiraComponent
	if err := c.getJSON(ctx, projectPath+url.PathEscape(key)+componentsPathSuffix, nil, &components); err != nil {
		return nil, err
	}
	return components, nil
}

// componentValues returns the values of the component data type for component of project.
func componentValues(project jiraProject, component jiraComponent) map[string]any {
	return map[string]any{
		projectValuesKey: projectRef(project),
		componentType: map[string]any{
			keyID:      string(component.ID),
			keyName:    component.Name,
			"archived": component.Archived,
		},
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
