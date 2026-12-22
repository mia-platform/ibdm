// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// siteValuesKey is the key of the site reference in the values of every data type.
	siteValuesKey = "site"
	// projectValuesKey is the key of the project, or of its reference, in the values of every
	// data type.
	projectValuesKey = "project"

	keyID  = "id"
	keyKey = "key"
	keyURL = "url"

	// browsePath is the path under the base URL of the page of a project or a work item.
	browsePath = "/browse/"
)

// send pushes data onto results, giving up when ctx is done first, so that a sync whose results
// nobody reads any more still ends.
func send(ctx context.Context, results chan<- source.Data, data source.Data) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("sending %s: %w", data.Type, ctx.Err())
	case results <- data:
		return nil
	}
}

// values returns the reference of the site carried by every data type.
func (r siteRef) values() map[string]any {
	return map[string]any{keyKey: r.key, keyURL: r.url}
}

// browseURL returns the link to the page of the project or work item with key.
func (r siteRef) browseURL(key string) string {
	return r.url + browsePath + url.PathEscape(key)
}

// projectRef returns the reference to a project carried by the data types of its content.
func projectRef(project jiraProject) map[string]any {
	return map[string]any{keyID: string(project.ID), keyKey: project.Key}
}

// toValues converts value into the generic form the mapping templates read: maps keyed by the
// JSON names, numbers as float64 and null as nil.
func toValues(value any) (map[string]any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}

	var values map[string]any
	if err := json.Unmarshal(encoded, &values); err != nil {
		return nil, err
	}
	return values, nil
}
