// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestSource_StartSyncProcess(t *testing.T) {
	t.Run("successfully lists projects and configurations", func(t *testing.T) {
		ctx := t.Context()

		project1 := map[string]any{
			"_id":       "p1",
			"projectId": "project-1",
			"name":      "name",
			"tenantId":  "tenant-1",
			"info": map[string]any{
				"teamContact": "contact",
			},
		}

		revision1 := map[string]any{
			"name": "r1",
		}
		service1 := map[string]any{
			"name":     "service-1",
			"type":     "custom",
			"advanced": false,
		}

		service2 := map[string]any{
			"name":     "service-2",
			"advanced": true,
		}

		expectedData := []source.Data{
			{
				Type:      projectResource,
				Operation: source.DataOperationUpsert,
				Time:      testTime,
				Values: map[string]any{
					"project": map[string]any{
						"_id":           "p1",
						"projectId":     "project-1",
						"name":          "name",
						"tenantId":      "tenant-1",
						"defaultBranch": "r1",
						"info": map[string]any{
							"teamContact": "contact",
						},
					},
				},
			},
			{
				Type:      revisionResource,
				Operation: source.DataOperationUpsert,
				Time:      testTime,
				Values: map[string]any{
					"project":  project1,
					"revision": revision1,
				},
			},
			{
				Type:      serviceResource,
				Operation: source.DataOperationUpsert,
				Time:      testTime,
				Values: map[string]any{
					"project":  project1,
					"revision": revision1,
					"service":  service1,
				},
			},
		}

		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				projectResponse := maps.Clone(project1)
				projectResponse["defaultBranch"] = "r1"
				json.NewEncoder(w).Encode([]map[string]any{projectResponse})
			case "/backend/projects/p1/revisions":
				json.NewEncoder(w).Encode([]map[string]any{revision1})
			case "/backend/projects/p1/revisions/r1/configuration":
				json.NewEncoder(w).Encode(map[string]any{
					"key": "value",
					"fastDataConfig": map[string]any{
						"castFunctions": "some-code",
					},
					"services": map[string]any{
						"service-1": service1,
						"service-2": service2,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}

		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		s, err := NewSource(noneConfig(t, server.URL))
		require.NoError(t, err)

		typesToSync := map[string]source.MappingExtras{
			projectResource:  {},
			revisionResource: {},
			serviceResource:  {},
		}

		data, err := syncItems(ctx, t, s, typesToSync)
		require.NoError(t, err)
		assert.Equal(t, expectedData, data)
	})

	errorTests := map[string]struct {
		handler       http.HandlerFunc
		typesToSync   map[string]source.MappingExtras
		expectedNames []string
	}{
		"returns error when GetProjects fails": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			typesToSync:   map[string]source.MappingExtras{projectResource: {}},
			expectedNames: []string{},
		},
		"returns error when GetRevisions fails during configuration sync": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/backend/projects/" {
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode([]map[string]any{{"_id": "p1"}})
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			},
			typesToSync:   map[string]source.MappingExtras{projectResource: {}, revisionResource: {}},
			expectedNames: []string{"project/p1"},
		},
		"returns error when GetConfiguration fails during configuration sync": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/backend/projects/":
					json.NewEncoder(w).Encode([]map[string]any{{"_id": "p1", "defaultBranch": "r1"}})
				case "/backend/projects/p1/revisions":
					json.NewEncoder(w).Encode([]map[string]any{{"name": "r1"}})
				default:
					w.WriteHeader(http.StatusInternalServerError)
				}
			},
			typesToSync:   map[string]source.MappingExtras{revisionResource: {}, serviceResource: {}},
			expectedNames: []string{"revision/r1"},
		},
	}

	for name, tc := range errorTests {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()

			server := httptest.NewServer(tc.handler)
			defer server.Close()
			s, err := NewSource(noneConfig(t, server.URL))
			require.NoError(t, err)

			data, err := syncItems(ctx, t, s, tc.typesToSync)
			require.ErrorIs(t, err, ErrRetrievingAssets)
			assert.ElementsMatch(t, tc.expectedNames, itemNames(t, data))
		})
	}
}

func TestSource_StartSyncProcess_clusters(t *testing.T) {
	tenant1 := map[string]any{"companyId": "t1", "name": "Tenant One"}
	cluster1 := map[string]any{
		"_id":       "c1",
		"clusterId": "cluster-1",
		"connection": map[string]any{
			"url": "https://my-cluster.example.com",
		},
		"distribution": "AKS",
		"runtimeInfo": map[string]any{
			"cpuCores":   float64(4),
			"nodesCount": float64(2),
		},
		"tenantId": "t1",
		"vendor":   "Azure",
		linkedProjectsField: []any{
			map[string]any{"_id": "p1", "name": "Project One", "projectId": "proj1"},
			map[string]any{"_id": "p2", "name": "Project Two", "projectId": "proj2"},
		},
	}
	clusterWithoutLinkedProjects := map[string]any{
		"_id":       "c1",
		"clusterId": "cluster-1",
		"connection": map[string]any{
			"url": "https://my-cluster.example.com",
		},
		"distribution": "AKS",
		"runtimeInfo": map[string]any{
			"cpuCores":   float64(4),
			"nodesCount": float64(2),
		},
		"tenantId": "t1",
		"vendor":   "Azure",
	}

	makeHandler := func(tenants []map[string]any, clusters map[string][]map[string]any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/user/companies":
				json.NewEncoder(w).Encode(tenants)
			default:
				for tenantID, cls := range clusters {
					if r.URL.Path == "/tenants/"+tenantID+"/clusters/" {
						json.NewEncoder(w).Encode(cls)
						return
					}
				}
				w.WriteHeader(http.StatusNotFound)
			}
		}
	}

	t.Run("successfully lists clusters and relationships", func(t *testing.T) {
		ctx := t.Context()

		handler := makeHandler(
			[]map[string]any{tenant1},
			map[string][]map[string]any{"t1": {cluster1}},
		)
		server := httptest.NewServer(handler)
		defer server.Close()
		s, err := NewSource(noneConfig(t, server.URL))
		require.NoError(t, err)

		typesToSync := map[string]source.MappingExtras{
			clusterResource:                    {},
			clusterProjectRelationshipResource: {},
		}

		data, err := syncItems(ctx, t, s, typesToSync)
		require.NoError(t, err)
		require.Len(t, data, 3) // 1 cluster + 2 relationships

		clusterItems := []source.Data{}
		relItems := []source.Data{}
		for _, d := range data {
			switch d.Type {
			case clusterResource:
				clusterItems = append(clusterItems, d)
			case clusterProjectRelationshipResource:
				relItems = append(relItems, d)
			}
		}
		require.Len(t, clusterItems, 1)
		require.Len(t, relItems, 2)

		assert.Equal(t, map[string]any{clusterResource: clusterWithoutLinkedProjects}, clusterItems[0].Values)
		assert.Equal(t, clusterProjectRelationshipResource, relItems[0].Type)
		assert.Equal(t, clusterWithoutLinkedProjects, relItems[0].Values[clusterResource])
	})

	t.Run("skips tenant with missing companyId", func(t *testing.T) {
		ctx := t.Context()

		handler := makeHandler(
			[]map[string]any{{"name": "No ID Tenant"}},
			map[string][]map[string]any{},
		)
		server := httptest.NewServer(handler)
		defer server.Close()
		s, err := NewSource(noneConfig(t, server.URL))
		require.NoError(t, err)

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{clusterResource: {}})
		require.NoError(t, err)
		assert.Empty(t, data)
	})

	t.Run("only cluster type requested omits relationships", func(t *testing.T) {
		ctx := t.Context()

		handler := makeHandler(
			[]map[string]any{tenant1},
			map[string][]map[string]any{"t1": {cluster1}},
		)
		server := httptest.NewServer(handler)
		defer server.Close()
		s, err := NewSource(noneConfig(t, server.URL))
		require.NoError(t, err)

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{clusterResource: {}})
		require.NoError(t, err)
		require.Len(t, data, 1)
		assert.Equal(t, clusterResource, data[0].Type)
	})

	errorTests := map[string]struct {
		handler http.HandlerFunc
	}{
		"returns error when GetTenants fails": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
		"returns error when GetClusters fails": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/user/companies" {
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode([]map[string]any{tenant1})
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
	}

	for name, tc := range errorTests {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()

			server := httptest.NewServer(tc.handler)
			defer server.Close()
			s, err := NewSource(noneConfig(t, server.URL))
			require.NoError(t, err)

			data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{clusterResource: {}})
			require.ErrorIs(t, err, ErrRetrievingAssets)
			assert.Empty(t, data)
		})
	}
}

func Test_buildClusterData(t *testing.T) {
	t.Parallel()

	input := map[string]any{
		"_id":               "c1",
		"clusterId":         "demo",
		"distribution":      "AKS",
		linkedProjectsField: []any{map[string]any{"_id": "p1"}},
		"tenantId":          "t1",
	}

	result := buildClusterData(input)
	assert.NotContains(t, result, linkedProjectsField)
	assert.Equal(t, "c1", result["_id"])
	assert.Equal(t, "demo", result["clusterId"])
	assert.Equal(t, "AKS", result["distribution"])
	assert.Equal(t, "t1", result["tenantId"])
}

func Test_buildServiceData(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		input    map[string]any
		expected map[string]any
	}{
		"no dockerImage field": {
			input:    map[string]any{"name": "svc"},
			expected: map[string]any{"name": "svc"},
		},
		"image without tag gets :latest appended": {
			input:    map[string]any{"dockerImage": "registry.example.com/team/app"},
			expected: map[string]any{"dockerImage": "registry.example.com/team/app:latest"},
		},
		"image with explicit version is unchanged": {
			input:    map[string]any{"dockerImage": "registry.example.com/team/app:8.1.2"},
			expected: map[string]any{"dockerImage": "registry.example.com/team/app:8.1.2"},
		},
		"registry with port and no tag gets :latest appended": {
			input:    map[string]any{"dockerImage": "registry:5000/app"},
			expected: map[string]any{"dockerImage": "registry:5000/app:latest"},
		},
		"registry with port and explicit tag is unchanged": {
			input:    map[string]any{"dockerImage": "registry:5000/app:1.0"},
			expected: map[string]any{"dockerImage": "registry:5000/app:1.0"},
		},
		"digest-pinned image is unchanged": {
			input:    map[string]any{"dockerImage": "app@sha256:abc123"},
			expected: map[string]any{"dockerImage": "app@sha256:abc123"},
		},
		"empty dockerImage is unchanged": {
			input:    map[string]any{"dockerImage": ""},
			expected: map[string]any{"dockerImage": ""},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			result := buildServiceData(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func Test_isServiceValid(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		input    map[string]any
		expected bool
	}{
		"custom and not advanced is valid": {
			input:    map[string]any{"type": "custom", "advanced": false},
			expected: true,
		},
		"custom and advanced is not valid": {
			input:    map[string]any{"type": "custom", "advanced": true},
			expected: false,
		},
		"missing advanced is not valid": {
			input:    map[string]any{"type": "custom"},
			expected: false,
		},
		"advanced not a bool is not valid": {
			input:    map[string]any{"type": "custom", "advanced": "false"},
			expected: false,
		},
		"type not a string is not valid": {
			input:    map[string]any{"type": float64(1), "advanced": false},
			expected: false,
		},
		"other type is not valid": {
			input:    map[string]any{"type": "plugin", "advanced": false},
			expected: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, isServiceValid(tc.input))
		})
	}
}
