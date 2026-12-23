// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// walkItemNames returns a name for every item that identifies it across the
// whole sync: revisions, services and custom resources carry their project _id,
// relationships carry their cluster and project.
func walkItemNames(t *testing.T, items []source.Data) []string {
	t.Helper()

	names := make([]string, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case projectResource:
			names = append(names, "project/"+item.Values[projectResource].(map[string]any)["_id"].(string))
		case revisionResource:
			projectID := item.Values[projectResource].(map[string]any)["_id"].(string)
			names = append(names, "revision/"+projectID+"/"+item.Values[revisionResource].(map[string]any)["name"].(string))
		case serviceResource:
			projectID := item.Values["project"].(map[string]any)["_id"].(string)
			names = append(names, "service/"+projectID+"/"+item.Values["service"].(map[string]any)["name"].(string))
		case clusterResource:
			names = append(names, "cluster/"+item.Values[clusterResource].(map[string]any)["_id"].(string))
		case clusterProjectRelationshipResource:
			clusterID := item.Values[clusterResource].(map[string]any)["_id"].(string)
			names = append(names, "relationship/"+clusterID+"/"+item.Values[projectResource].(map[string]any)["_id"].(string))
		default:
			t.Fatalf("unexpected item type %q", item.Type)
		}
	}
	return names
}

func TestSource_StartSyncProcess_failures(t *testing.T) {
	// The fake Console holds three projects with two revisions each and one
	// service on the default branch, and two tenants with one cluster each.
	fixture := func(failing map[string]bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if failing[r.URL.Path] {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				json.NewEncoder(w).Encode([]map[string]any{
					{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"},
					{"_id": "p2", "projectId": "project-2", "defaultBranch": "main"},
					{"_id": "p3", "projectId": "project-3", "defaultBranch": "main"},
				})
			case "/backend/projects/p1/revisions", "/backend/projects/p2/revisions", "/backend/projects/p3/revisions":
				json.NewEncoder(w).Encode([]map[string]any{{"name": "main"}, {"name": "feature"}})
			case "/user/companies":
				json.NewEncoder(w).Encode([]map[string]any{{"companyId": "t1"}, {"companyId": "t2"}})
			case "/tenants/t1/clusters/":
				json.NewEncoder(w).Encode([]map[string]any{{"_id": "c1", linkedProjectsField: []any{map[string]any{"_id": "p1"}}}})
			case "/tenants/t2/clusters/":
				json.NewEncoder(w).Encode([]map[string]any{{"_id": "c2", linkedProjectsField: []any{map[string]any{"_id": "p2"}}}})
			default:
				for _, projectID := range []string{"p1", "p2", "p3"} {
					switch r.URL.Path {
					case "/backend/projects/" + projectID + "/revisions/main/configuration":
						json.NewEncoder(w).Encode(map[string]any{"services": map[string]any{
							"svc-" + projectID: map[string]any{"name": "svc-" + projectID, "type": "custom", "advanced": false},
						}})
						return
					case "/backend/projects/" + projectID + "/revisions/feature/configuration":
						json.NewEncoder(w).Encode(map[string]any{"services": map[string]any{}})
						return
					}
				}
				w.WriteHeader(http.StatusNotFound)
			}
		}
	}

	projectItems := func(projectID string) []string {
		return []string{
			"project/" + projectID,
			"revision/" + projectID + "/main",
			"revision/" + projectID + "/feature",
			"service/" + projectID + "/svc-" + projectID,
		}
	}
	clusterItems := func(clusterID, projectID string) []string {
		return []string{"cluster/" + clusterID, "relationship/" + clusterID + "/" + projectID}
	}
	concat := func(lists ...[]string) []string {
		var result []string
		for _, list := range lists {
			result = append(result, list...)
		}
		return result
	}

	allTypes := map[string]source.MappingExtras{
		projectResource:                    {},
		revisionResource:                   {},
		serviceResource:                    {},
		customResourceResource:             {},
		clusterResource:                    {},
		clusterProjectRelationshipResource: {},
	}

	tests := map[string]struct {
		failing          map[string]bool
		expectedItems    []string
		expectedMessages []string
		expectedSteps    []string
	}{
		"GetRevisions fails for the second of three projects": {
			failing: map[string]bool{"/backend/projects/p2/revisions": true},
			expectedItems: concat(
				projectItems("p1"), []string{"project/p2"}, projectItems("p3"),
				clusterItems("c1", "p1"), clusterItems("c2", "p2"),
			),
			expectedMessages: []string{"revisions of project p2"},
			expectedSteps:    []string{"revisions"},
		},
		"GetConfiguration fails for one revision": {
			failing: map[string]bool{"/backend/projects/p1/revisions/main/configuration": true},
			expectedItems: concat(
				[]string{"project/p1", "revision/p1/main", "revision/p1/feature"}, projectItems("p2"), projectItems("p3"),
				clusterItems("c1", "p1"), clusterItems("c2", "p2"),
			),
			expectedMessages: []string{"configuration of revision main of project p1"},
			expectedSteps:    []string{"configuration"},
		},
		"GetProjects fails": {
			failing:          map[string]bool{"/backend/projects/": true},
			expectedItems:    concat(clusterItems("c1", "p1"), clusterItems("c2", "p2")),
			expectedMessages: []string{"projects: "},
			expectedSteps:    []string{"projects"},
		},
		"GetTenants fails": {
			failing:          map[string]bool{"/user/companies": true},
			expectedItems:    concat(projectItems("p1"), projectItems("p2"), projectItems("p3")),
			expectedMessages: []string{"tenants: "},
			expectedSteps:    []string{"tenants"},
		},
		"GetClusters fails for one tenant": {
			failing:          map[string]bool{"/tenants/t1/clusters/": true},
			expectedItems:    concat(projectItems("p1"), projectItems("p2"), projectItems("p3"), clusterItems("c2", "p2")),
			expectedMessages: []string{"clusters of tenant t1"},
			expectedSteps:    []string{"clusters"},
		},
		"two failures are both returned": {
			failing: map[string]bool{
				"/backend/projects/p2/revisions": true,
				"/tenants/t2/clusters/":          true,
			},
			expectedItems: concat(
				projectItems("p1"), []string{"project/p2"}, projectItems("p3"),
				clusterItems("c1", "p1"),
			),
			expectedMessages: []string{"revisions of project p2", "clusters of tenant t2"},
			expectedSteps:    []string{"revisions", "clusters"},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, logs := withCapturedLogs(t.Context())
			s := newSyncTestSource(t, fixture(tc.failing))

			data, err := syncItems(ctx, t, s, allTypes)
			require.ErrorIs(t, err, ErrRetrievingAssets)
			for _, message := range tc.expectedMessages {
				assert.ErrorContains(t, err, message)
			}
			assert.ElementsMatch(t, tc.expectedItems, walkItemNames(t, data))

			errorRecords := logs.records(t, "error")
			steps := make([]any, 0, len(errorRecords))
			for _, record := range errorRecords {
				assert.Equal(t, skippedCallMessage, record["@message"])
				steps = append(steps, record["step"])
			}
			expectedSteps := make([]any, 0, len(tc.expectedSteps))
			for _, step := range tc.expectedSteps {
				expectedSteps = append(expectedSteps, step)
			}
			assert.ElementsMatch(t, expectedSteps, steps)
		})
	}

	t.Run("the failed call is logged with what it was reading", func(t *testing.T) {
		ctx, logs := withCapturedLogs(t.Context())
		s := newSyncTestSource(t, fixture(map[string]bool{"/backend/projects/p1/revisions/main/configuration": true}))

		_, err := syncItems(ctx, t, s, map[string]source.MappingExtras{serviceResource: {}})
		require.ErrorIs(t, err, ErrRetrievingAssets)

		errorRecords := logs.records(t, "error")
		require.Len(t, errorRecords, 1)
		assert.Equal(t, "configuration", errorRecords[0]["step"])
		assert.Equal(t, "p1", errorRecords[0]["_id"])
		assert.Equal(t, "project-1", errorRecords[0]["projectId"])
		assert.Equal(t, "main", errorRecords[0]["revisionName"])
		assert.NotEmpty(t, errorRecords[0]["error"])
	})

	t.Run("a cancelled sync logs no failure", func(t *testing.T) {
		ctx, logs := withCapturedLogs(t.Context())
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		s := newSyncTestSource(t, fixture(nil))

		data, err := syncItems(ctx, t, s, allTypes)
		require.NoError(t, err)
		assert.Empty(t, data)
		assert.Empty(t, logs.records(t, "error"))
	})
}
