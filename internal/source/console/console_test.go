// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
	"github.com/mia-platform/ibdm/internal/source/console/service"
)

var (
	testTime = time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
)

func init() {
	timeSource = func() time.Time {
		return testTime
	}
}

func signedHeaders(body []byte, secret, sigPrefix string) http.Header {
	hasher := sha256.New()
	hasher.Write(body)
	hasher.Write([]byte(secret))
	sig := sigPrefix + hex.EncodeToString(hasher.Sum(nil))
	h := http.Header{}
	h.Add(authHeaderName, sig)
	return h
}

func TestSource_NewSource(t *testing.T) {
	t.Run("fails when CONSOLE_WEBHOOK_PATH is missing", func(t *testing.T) {
		s, err := NewSource()
		require.Error(t, err)
		require.Nil(t, s)
	})

	t.Run("succeeds with valid config", func(t *testing.T) {
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")
		t.Setenv("CONSOLE_WEBHOOK_SECRET", "secret")
		t.Setenv("CONSOLE_ENDPOINT", "http://example.com")
		s, err := NewSource()
		require.NoError(t, err)
		require.NotNil(t, s)
		require.Equal(t, "/webhook", s.c.config.WebhookPath)
	})
}

func TestSource_GetWebhook(t *testing.T) {
	t.Parallel()
	t.Run("fails when CONSOLE_WEBHOOK_SECRET is missing", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()

		s := Source{
			c: &webhookClient{
				config: webhookConfig{
					WebhookPath: "/webhook",
				},
			},
		}

		results := make(chan source.Data, 1)
		typesToStream := map[string]source.MappingExtras{"nothing": {}}

		webhook, err := s.GetWebhook(ctx, typesToStream, results)
		require.ErrorIs(t, err, ErrWebhookSecretMissing)
		require.Equal(t, source.Webhook{}, webhook)
	})

	handlerTests := map[string]struct {
		typesToStream    map[string]source.MappingExtras
		rawBody          []byte
		eventPayload     map[string]any
		signaturePrefix  string
		expectHandlerErr bool
		expectedData     *source.Data
	}{
		"successfully creates webhook and processes events": {
			typesToStream: map[string]source.MappingExtras{"project": {}},
			eventPayload: map[string]any{
				"eventName": "project_created",
				"payload": map[string]any{
					"name": "test-project",
					"key":  "value",
				},
			},
			expectedData: &source.Data{
				Type:      "project",
				Operation: source.DataOperationUpsert,
				Values: map[string]any{
					"name": "test-project",
					"key":  "value",
				},
			},
		},
		"ignores events not in typesToStream": {
			typesToStream: map[string]source.MappingExtras{"project": {}},
			eventPayload: map[string]any{
				"eventName": "order_created",
				"payload": map[string]any{
					"name": "test-order",
					"key":  "value",
				},
			},
			signaturePrefix: "sha256=",
		},
		"returns error on invalid json": {
			typesToStream:    map[string]source.MappingExtras{"user": {}},
			rawBody:          []byte(`{invalid-json`),
			signaturePrefix:  "sha256=",
			expectHandlerErr: true,
		},
	}

	for name, tc := range handlerTests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()

			s := Source{
				c: &webhookClient{
					config: webhookConfig{
						WebhookPath:   "/webhook",
						WebhookSecret: "secret",
					},
				},
			}

			results := make(chan source.Data, 1)

			webhook, err := s.GetWebhook(ctx, tc.typesToStream, results)
			require.NoError(t, err)
			require.Equal(t, "/webhook", webhook.Path)
			require.Equal(t, http.MethodPost, webhook.Method)
			require.NotNil(t, webhook.Handler)

			body := tc.rawBody
			if body == nil {
				body, err = json.Marshal(tc.eventPayload)
				require.NoError(t, err)
			}

			headers := signedHeaders(body, "secret", tc.signaturePrefix)
			err = webhook.Handler(ctx, headers, body)

			if tc.expectHandlerErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			if tc.expectedData != nil {
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()

				select {
				case data := <-results:
					require.Equal(t, tc.expectedData.Type, data.Type)
					require.Equal(t, tc.expectedData.Operation, data.Operation)
					require.Equal(t, tc.expectedData.Values, data.Values)
				case <-ctx.Done():
					t.Fatal("Timeout waiting for message processing: expected data in channel")
				}
			} else {
				select {
				case <-results:
					t.Fatal("did not expect data in channel")
				default:
				}
			}
		})
	}
}

func Test_DoChain(t *testing.T) {
	tests := map[string]struct {
		event         event
		handler       http.HandlerFunc
		expectedError error
		expectedData  []source.Data
	}{
		"configuration event": {
			event: event{
				EventName:      "configuration_created",
				EventTimestamp: 1672531200000, // 2023-01-01 00:00:00 UTC
				Payload: map[string]any{
					"projectId":    "p1",
					"revisionName": "r1",
				},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/backend/projects/p1":
					json.NewEncoder(w).Encode(map[string]any{
						"_id":           "p1",
						"projectId":     "projectId",
						"name":          "name",
						"defaultBranch": "r1",
						"tenantId":      "",
						"info": map[string]any{
							"teamContact": "contact",
						},
					})
				case "/backend/projects/p1/revisions/r1/configuration":
					json.NewEncoder(w).Encode(map[string]any{
						"key": "value",
						"services": map[string]any{
							"service-1": map[string]any{
								"name":     "service-1",
								"type":     "custom",
								"advanced": false,
							},
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
					return
				}
			},
			expectedData: []source.Data{
				{
					Type:      projectResource,
					Operation: source.DataOperationUpsert,
					Time:      time.Unix(1672531200, 0),
					Values: map[string]any{
						"project": map[string]any{
							"_id":           "p1",
							"projectId":     "projectId",
							"name":          "name",
							"defaultBranch": "r1",
							"tenantId":      "",
							"info": map[string]any{
								"teamContact": "contact",
							},
						},
					},
				},
				{
					Type:      revisionResource,
					Operation: source.DataOperationUpsert,
					Time:      time.Unix(1672531200, 0),
					Values: map[string]any{
						"project": map[string]any{
							"_id":       "p1",
							"projectId": "projectId",
							"name":      "name",
							"tenantId":  "",
							"info": map[string]any{
								"teamContact": "contact",
							},
						},
						"revision": map[string]any{
							"name": "r1",
						},
					},
				},
				{
					Type:      serviceResource,
					Operation: source.DataOperationUpsert,
					Time:      time.Unix(1672531200, 0),
					Values: map[string]any{
						"project": map[string]any{
							"_id":       "p1",
							"projectId": "projectId",
							"name":      "name",
							"tenantId":  "",
							"info": map[string]any{
								"teamContact": "contact",
							},
						},
						"revision": map[string]any{
							"name": "r1",
						},
						"service": map[string]any{
							"name":     "service-1",
							"type":     "custom",
							"advanced": false,
						},
					},
				},
			},
		},
		"configuration event no project info": {
			event: event{
				EventName:      "configuration_created",
				EventTimestamp: 1672531200000, // 2023-01-01 00:00:00 UTC
				Payload: map[string]any{
					"projectId":    "p1",
					"revisionName": "r1",
				},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/backend/projects/p1":
					json.NewEncoder(w).Encode(map[string]any{
						"_id":           "p1",
						"projectId":     "projectId",
						"name":          "name",
						"defaultBranch": "r1",
						"tenantId":      "",
						"info":          nil,
					})
				case "/backend/projects/p1/revisions/r1/configuration":
					json.NewEncoder(w).Encode(map[string]any{
						"key": "value",
						"services": map[string]any{
							"service-1": map[string]any{
								"name":     "service-1",
								"type":     "custom",
								"advanced": false,
							},
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
					return
				}
			},
			expectedData: []source.Data{
				{
					Type:      projectResource,
					Operation: source.DataOperationUpsert,
					Time:      time.Unix(1672531200, 0),
					Values: map[string]any{
						"project": map[string]any{
							"_id":           "p1",
							"projectId":     "projectId",
							"name":          "name",
							"defaultBranch": "r1",
							"tenantId":      "",
							"info":          nil,
						},
					},
				},
				{
					Type:      revisionResource,
					Operation: source.DataOperationUpsert,
					Time:      time.Unix(1672531200, 0),
					Values: map[string]any{
						"project": map[string]any{
							"_id":       "p1",
							"projectId": "projectId",
							"name":      "name",
							"tenantId":  "",
							"info":      nil,
						},
						"revision": map[string]any{
							"name": "r1",
						},
					},
				},
				{
					Type:      serviceResource,
					Operation: source.DataOperationUpsert,
					Time:      time.Unix(1672531200, 0),
					Values: map[string]any{
						"project": map[string]any{
							"_id":       "p1",
							"projectId": "projectId",
							"name":      "name",
							"tenantId":  "",
							"info":      nil,
						},
						"revision": map[string]any{
							"name": "r1",
						},
						"service": map[string]any{
							"name":     "service-1",
							"type":     "custom",
							"advanced": false,
						},
					},
				},
			},
		},
		"project event: delete": {
			event: event{
				EventName:      "project_deleted",
				EventTimestamp: 1672531200000,
				Payload: map[string]any{
					"id": "123",
				},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotImplemented)
			},
			expectedData: []source.Data{
				{
					Type:      "project",
					Operation: source.DataOperationDelete,
					Values: map[string]any{
						"id": "123",
					},
					Time: time.Unix(1672531200, 0),
				},
			},
		},
		"other event": {
			event: event{
				EventName:      "other_resource_updated",
				EventTimestamp: 1672531200000,
				Payload: map[string]any{
					"foo": "bar",
				},
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotImplemented)
			},
			expectedData: []source.Data{
				{
					Type:      "other_resource",
					Operation: source.DataOperationUpsert,
					Values: map[string]any{
						"foo": "bar",
					},
					Time: time.Unix(1672531200, 0),
				},
			},
		},
	}

	for testName, test := range tests {
		t.Run(testName, func(t *testing.T) {
			ctx := t.Context()

			server := httptest.NewServer(test.handler)
			defer server.Close()
			t.Setenv("CONSOLE_ENDPOINT", server.URL)

			cs, err := service.NewConsoleService()
			require.NoError(t, err)
			src := Source{cs: cs}

			ch := make(chan source.Data, len(test.expectedData)+1)

			typesToStream := map[string]source.MappingExtras{
				serviceResource:  {},
				revisionResource: {},
				projectResource:  {},
				"other_resource": {},
			}

			err = src.handleEvent(ctx, test.event, typesToStream, ch)
			if test.expectedError != nil {
				require.ErrorIs(t, err, test.expectedError)
				return
			}
			require.NoError(t, err)
			close(ch)

			var data []source.Data
			for d := range ch {
				if d.Type == "configuration" {
					d.Time = time.Time{}
				}
				data = append(data, d)
			}

			expected := make([]source.Data, len(test.expectedData))
			copy(expected, test.expectedData)
			for i := range expected {
				if expected[i].Type == "configuration" {
					expected[i].Time = time.Time{}
				}
			}

			require.ElementsMatch(t, expected, data)
		})
	}
}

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
		t.Setenv("CONSOLE_ENDPOINT", server.URL)
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

		s, err := NewSource()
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
			t.Setenv("CONSOLE_ENDPOINT", server.URL)
			t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

			s, err := NewSource()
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
		t.Setenv("CONSOLE_ENDPOINT", server.URL)
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

		s, err := NewSource()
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
		t.Setenv("CONSOLE_ENDPOINT", server.URL)
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

		s, err := NewSource()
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
		t.Setenv("CONSOLE_ENDPOINT", server.URL)
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

		s, err := NewSource()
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
			t.Setenv("CONSOLE_ENDPOINT", server.URL)
			t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

			s, err := NewSource()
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

func Test_isCustomResourceValid(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		input    map[string]any
		expected bool
	}{
		"type custom-resource is valid": {
			input:    map[string]any{"name": "cr-1", "type": "custom-resource"},
			expected: true,
		},
		"type custom is not valid": {
			input:    map[string]any{"name": "svc-1", "type": "custom", "advanced": false},
			expected: false,
		},
		"no type field is not valid": {
			input:    map[string]any{"name": "cr-2"},
			expected: false,
		},
		"type plugin is not valid": {
			input:    map[string]any{"name": "plugin-1", "type": "plugin"},
			expected: false,
		},
		"type not a string is not valid": {
			input:    map[string]any{"name": "cr-3", "type": float64(1)},
			expected: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, isCustomResourceValid(tc.input))
		})
	}
}

func TestSource_StartSyncProcess_customResources(t *testing.T) {
	t.Run("lists custom-resources from the default branch", func(t *testing.T) {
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

		revision1 := map[string]any{"name": "r1"}

		cr1 := map[string]any{
			"name": "example-custom-resource",
			"type": "custom-resource",
			"meta": map[string]any{
				"kind":       "ExampleCustomKind",
				"apiVersion": "custom-generator.console.mia-platform.eu/v1",
			},
			"spec": map[string]any{
				"example_spec_key": float64(42),
				"parsed":           true,
			},
		}

		// a plain "custom" service that must NOT appear in custom-resource results
		svc1 := map[string]any{
			"name":     "service-1",
			"type":     "custom",
			"advanced": false,
		}

		expectedData := []source.Data{
			{
				Type:      customResourceResource,
				Operation: source.DataOperationUpsert,
				Time:      testTime,
				Values: map[string]any{
					"project":        project1,
					"revision":       revision1,
					"customResource": cr1,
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
					"services": map[string]any{
						"example-custom-resource": cr1,
						"service-1":               svc1,
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}

		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		t.Setenv("CONSOLE_ENDPOINT", server.URL)
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

		s, err := NewSource()
		require.NoError(t, err)

		typesToSync := map[string]source.MappingExtras{
			customResourceResource: {},
		}

		data, err := syncItems(ctx, t, s, typesToSync)
		require.NoError(t, err)
		assert.Equal(t, expectedData, data)
	})

	t.Run("skips custom-resources from non-default branches", func(t *testing.T) {
		ctx := t.Context()

		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				json.NewEncoder(w).Encode([]map[string]any{{
					"_id":           "p1",
					"projectId":     "project-1",
					"name":          "name",
					"tenantId":      "tenant-1",
					"defaultBranch": "main",
				}})
			case "/backend/projects/p1/revisions":
				json.NewEncoder(w).Encode([]map[string]any{{"name": "feature-branch"}})
			case "/backend/projects/p1/revisions/feature-branch/configuration":
				json.NewEncoder(w).Encode(map[string]any{
					"services": map[string]any{
						"cr-1": map[string]any{"name": "cr-1", "type": "custom-resource"},
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}

		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		t.Setenv("CONSOLE_ENDPOINT", server.URL)
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

		s, err := NewSource()
		require.NoError(t, err)

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{customResourceResource: {}})
		require.NoError(t, err)
		assert.Empty(t, data)
	})
}

func TestSource_configurationEventChain_customResource(t *testing.T) {
	t.Run("emits custom-resource items on configuration event", func(t *testing.T) {
		ctx := t.Context()

		cr1 := map[string]any{
			"name": "example-custom-resource",
			"type": "custom-resource",
			"meta": map[string]any{
				"kind":       "ExampleCustomKind",
				"apiVersion": "custom-generator.console.mia-platform.eu/v1",
			},
		}

		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/p1":
				json.NewEncoder(w).Encode(map[string]any{
					"_id":           "p1",
					"projectId":     "projectId",
					"name":          "name",
					"defaultBranch": "r1",
					"tenantId":      "",
					"info":          nil,
				})
			case "/backend/projects/p1/revisions/r1/configuration":
				json.NewEncoder(w).Encode(map[string]any{
					"services": map[string]any{
						"example-custom-resource": cr1,
						"svc-1": map[string]any{
							"name":     "svc-1",
							"type":     "custom",
							"advanced": false,
						},
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}

		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		t.Setenv("CONSOLE_ENDPOINT", server.URL)

		cs, err := service.NewConsoleService()
		require.NoError(t, err)
		src := Source{cs: cs}

		ev := event{
			EventName:      "configuration_created",
			EventTimestamp: 1672531200000,
			Payload: map[string]any{
				"projectId":    "p1",
				"revisionName": "r1",
			},
		}

		ch := make(chan source.Data, 5)
		typesToStream := map[string]source.MappingExtras{
			customResourceResource: {},
		}

		err = src.handleEvent(ctx, ev, typesToStream, ch)
		require.NoError(t, err)
		close(ch)

		var data []source.Data
		for d := range ch {
			data = append(data, d)
		}

		require.Len(t, data, 1)
		assert.Equal(t, customResourceResource, data[0].Type)
		assert.Equal(t, source.DataOperationUpsert, data[0].Operation)
		assert.Equal(t, cr1, data[0].Values["customResource"])
	})

	t.Run("custom-resource type in typesToStream subscribes to configuration webhook events", func(t *testing.T) {
		ctx := t.Context()

		// Provide a server so the async goroutine can call GetProject + GetConfiguration
		// without panicking on a nil ConsoleService.
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/p1":
				json.NewEncoder(w).Encode(map[string]any{
					"_id":           "p1",
					"projectId":     "projectId",
					"name":          "name",
					"defaultBranch": "r1",
					"tenantId":      "",
					"info":          nil,
				})
			case "/backend/projects/p1/revisions/r1/configuration":
				// No custom-resource services — nothing emitted but no panic either.
				json.NewEncoder(w).Encode(map[string]any{
					"services": map[string]any{},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}

		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		t.Setenv("CONSOLE_ENDPOINT", server.URL)

		cs, err := service.NewConsoleService()
		require.NoError(t, err)

		s := Source{
			cs: cs,
			c: &webhookClient{
				config: webhookConfig{
					WebhookPath:   "/webhook",
					WebhookSecret: "secret",
				},
			},
		}

		results := make(chan source.Data, 1)
		typesToStream := map[string]source.MappingExtras{customResourceResource: {}}

		webhook, err := s.GetWebhook(ctx, typesToStream, results)
		require.NoError(t, err)
		require.NotNil(t, webhook.Handler)

		body, err := json.Marshal(map[string]any{
			"eventName": "configuration_created",
			"payload": map[string]any{
				"projectId":    "p1",
				"revisionName": "r1",
			},
		})
		require.NoError(t, err)

		headers := signedHeaders(body, "secret", "sha256=")
		// The handler dispatches async; it returns nil immediately.
		err = webhook.Handler(ctx, headers, body)
		require.NoError(t, err)

		// The configuration has no custom-resource services, so nothing is emitted.
		// Give the goroutine a moment to run and confirm the channel stays empty.
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()

		select {
		case <-results:
			t.Fatal("did not expect data in channel")
		case <-waitCtx.Done():
			// expected: goroutine completed, nothing emitted
		}
	})
}

func TestSource_processConfigurationServices_noRelevantTypes(t *testing.T) {
	t.Run("returns early when neither service nor custom-resource is requested", func(t *testing.T) {
		ctx := t.Context()

		// No server needed — the function must return before making any API call.
		s := Source{}

		ev := event{
			EventName:      "configuration_created",
			EventTimestamp: 1672531200000,
			Payload:        map[string]any{},
		}

		project := map[string]any{"_id": "p1", "defaultBranch": "r1"}
		ch := make(chan source.Data, 1)

		// types contains only projectResource — neither service nor custom-resource
		err := s.processConfigurationServices(ctx, project, "p1", "r1", ev, []string{projectResource}, ch)
		require.NoError(t, err)
		assert.Empty(t, ch)
	})
}

func TestSource_StartSyncProcess_customResourceNilDefaultBranch(t *testing.T) {
	t.Run("skips custom-resource when project defaultBranch is not a string", func(t *testing.T) {
		ctx := t.Context()

		// Project has no defaultBranch field at all — type assertion will fail.
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				json.NewEncoder(w).Encode([]map[string]any{{
					"_id":      "p1",
					"tenantId": "t1",
					// defaultBranch intentionally absent
				}})
			case "/backend/projects/p1/revisions":
				json.NewEncoder(w).Encode([]map[string]any{{"name": "r1"}})
			case "/backend/projects/p1/revisions/r1/configuration":
				json.NewEncoder(w).Encode(map[string]any{
					"services": map[string]any{
						"cr-1": map[string]any{"name": "cr-1", "type": "custom-resource"},
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}

		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		t.Setenv("CONSOLE_ENDPOINT", server.URL)
		t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

		s, err := NewSource()
		require.NoError(t, err)

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{customResourceResource: {}})
		require.NoError(t, err)
		assert.Empty(t, data)
	})
}

// syncItems runs StartSyncProcess on an unbuffered channel drained by a
// collecting goroutine, and returns the items it received and the error.
func syncItems(ctx context.Context, t *testing.T, s *Source, typesToSync map[string]source.MappingExtras) ([]source.Data, error) {
	t.Helper()

	results := make(chan source.Data)
	collected := make(chan []source.Data)
	go func() {
		var items []source.Data
		for data := range results {
			items = append(items, data)
		}
		collected <- items
	}()

	err := s.StartSyncProcess(ctx, typesToSync, results)
	close(results)
	return <-collected, err
}

// newSyncTestSource starts a fake Console API serving handler and returns a
// Source pointed at it.
func newSyncTestSource(t *testing.T, handler http.Handler) *Source {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("CONSOLE_ENDPOINT", server.URL)
	t.Setenv("CONSOLE_WEBHOOK_PATH", "/webhook")

	s, err := NewSource()
	require.NoError(t, err)
	return s
}

func TestSource_StartSyncProcess_streaming(t *testing.T) {
	projectsHandler := func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/backend/projects/":
			json.NewEncoder(w).Encode([]map[string]any{
				{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"},
				{"_id": "p2", "projectId": "project-2", "defaultBranch": "main"},
			})
		case "/backend/projects/p1/revisions", "/backend/projects/p2/revisions":
			json.NewEncoder(w).Encode([]map[string]any{{"name": "main"}})
		case "/backend/projects/p1/revisions/main/configuration", "/backend/projects/p2/revisions/main/configuration":
			json.NewEncoder(w).Encode(map[string]any{"services": map[string]any{}})
		default:
			return false
		}
		return true
	}

	t.Run("sends items before the walk ends", func(t *testing.T) {
		ctx := t.Context()

		secondRevisionsRequested := make(chan struct{})
		releaseSecondRevisions := make(chan struct{})
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/backend/projects/p2/revisions" {
				close(secondRevisionsRequested)
				select {
				case <-releaseSecondRevisions:
				case <-r.Context().Done():
					return
				}
			}
			if !projectsHandler(w, r) {
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)
		t.Cleanup(func() {
			select {
			case <-releaseSecondRevisions:
			default:
				close(releaseSecondRevisions)
			}
		})

		results := make(chan source.Data)
		syncErr := make(chan error, 1)
		go func() {
			syncErr <- s.StartSyncProcess(ctx, map[string]source.MappingExtras{projectResource: {}, revisionResource: {}}, results)
			close(results)
		}()

		receive := func() source.Data {
			t.Helper()
			select {
			case data := <-results:
				return data
			case <-time.After(2 * time.Second):
				t.Fatal("timeout waiting for an item")
				return source.Data{}
			}
		}

		first := receive()
		assert.Equal(t, projectResource, first.Type)
		assert.Equal(t, "p1", first.Values[projectResource].(map[string]any)["_id"])
		second := receive()
		assert.Equal(t, revisionResource, second.Type)
		assert.Equal(t, "p1", second.Values[projectResource].(map[string]any)["_id"])
		third := receive()
		assert.Equal(t, projectResource, third.Type)
		assert.Equal(t, "p2", third.Values[projectResource].(map[string]any)["_id"])

		select {
		case <-secondRevisionsRequested:
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for the revisions request of the second project")
		}
		select {
		case err := <-syncErr:
			t.Fatalf("sync ended while the revisions of the second project were still pending: %v", err)
		default:
		}

		close(releaseSecondRevisions)
		last := receive()
		assert.Equal(t, revisionResource, last.Type)
		assert.Equal(t, "p2", last.Values[projectResource].(map[string]any)["_id"])

		select {
		case err := <-syncErr:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for the sync to end")
		}
		_, open := <-results
		assert.False(t, open, "no item expected after the last revision")
	})

	t.Run("returns nil when the context is cancelled while a send is blocked", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !projectsHandler(w, r) {
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		results := make(chan source.Data)
		syncErr := make(chan error, 1)
		go func() {
			syncErr <- s.StartSyncProcess(ctx, map[string]source.MappingExtras{projectResource: {}}, results)
		}()

		// Receiving the first project proves the project list was fetched.
		// With only projects selected the walk makes no further Console call,
		// so its next step is sending the second project, which nobody reads.
		select {
		case data := <-results:
			assert.Equal(t, "p1", data.Values[projectResource].(map[string]any)["_id"])
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for the first project")
		}

		// Moving from one send to the next takes no I/O; the margin only lets
		// the walk reach the blocked send before the context is cancelled.
		time.Sleep(100 * time.Millisecond)
		cancel()

		select {
		case err := <-syncErr:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("sync did not end after the context was cancelled")
		}
	})

	t.Run("releases the sync lock when it ends", func(t *testing.T) {
		ctx := t.Context()

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !projectsHandler(w, r) {
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)
		typesToSync := map[string]source.MappingExtras{projectResource: {}}

		firstRun, err := syncItems(ctx, t, s, typesToSync)
		require.NoError(t, err)
		assert.Len(t, firstRun, 2)

		secondRun, err := syncItems(ctx, t, s, typesToSync)
		require.NoError(t, err)
		assert.Len(t, secondRun, 2)
	})

	t.Run("does nothing while another sync holds the lock", func(t *testing.T) {
		ctx := t.Context()

		var requests atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})
		s := newSyncTestSource(t, handler)

		s.syncLock.Lock()
		defer s.syncLock.Unlock()

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{projectResource: {}})
		require.NoError(t, err)
		assert.Empty(t, data)
		assert.Zero(t, requests.Load())
	})

	t.Run("does nothing when no known type is selected", func(t *testing.T) {
		ctx := t.Context()

		var requests atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})
		s := newSyncTestSource(t, handler)

		data, err := syncItems(ctx, t, s, map[string]source.MappingExtras{"unknown-type": {}})
		require.NoError(t, err)
		assert.Empty(t, data)
		assert.Zero(t, requests.Load())
	})
}

// lockedBuffer is a bytes.Buffer safe for concurrent writes and reads.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// capturedLogs collects the JSON log records written through a logger.
type capturedLogs struct {
	out *lockedBuffer
}

// withCapturedLogs returns ctx carrying a trace-level logger whose records are
// collected by the returned capturedLogs.
func withCapturedLogs(ctx context.Context) (context.Context, *capturedLogs) {
	out := &lockedBuffer{}
	log := logger.NewLogger(out)
	log.SetLevel(logger.TRACE)
	return logger.WithContext(ctx, log), &capturedLogs{out: out}
}

// records returns the log records at level.
func (c *capturedLogs) records(t *testing.T, level string) []map[string]any {
	t.Helper()

	var records []map[string]any
	scanner := bufio.NewScanner(bytes.NewBufferString(c.out.String()))
	for scanner.Scan() {
		var record map[string]any
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &record))
		if record["@level"] == level {
			records = append(records, record)
		}
	}
	require.NoError(t, scanner.Err())
	return records
}

// itemNames returns "type/name" for every item, where name is the name of the
// service, custom resource or revision, or the _id of the project.
func itemNames(t *testing.T, items []source.Data) []string {
	t.Helper()

	names := make([]string, 0, len(items))
	for _, item := range items {
		var name any
		switch item.Type {
		case projectResource:
			name = item.Values[projectResource].(map[string]any)["_id"]
		case revisionResource:
			name = item.Values[revisionResource].(map[string]any)["name"]
		case serviceResource:
			name = item.Values["service"].(map[string]any)["name"]
		case customResourceResource:
			name = item.Values["customResource"].(map[string]any)["name"]
		default:
			t.Fatalf("unexpected item type %q", item.Type)
		}
		names = append(names, item.Type+"/"+name.(string))
	}
	return names
}

var allProjectWalkTypes = map[string]source.MappingExtras{
	projectResource:        {},
	revisionResource:       {},
	serviceResource:        {},
	customResourceResource: {},
}

func TestSource_StartSyncProcess_malformedData(t *testing.T) {
	t.Run("skips malformed projects, revisions and service entries and emits the rest", func(t *testing.T) {
		ctx, logs := withCapturedLogs(t.Context())

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				json.NewEncoder(w).Encode([]map[string]any{
					{"projectId": "project-no-id", "name": "No Id", "notes": "payload-not-for-logs"},
					{"_id": float64(42), "projectId": "project-numeric-id", "notes": "payload-not-for-logs"},
					{"_id": "p1", "projectId": "project-1", "name": "Project One", "defaultBranch": "main"},
				})
			case "/backend/projects/p1/revisions":
				json.NewEncoder(w).Encode([]map[string]any{
					{"name": float64(7)},
					{"description": "revision without a name"},
					{"name": "main"},
				})
			case "/backend/projects/p1/revisions/main/configuration":
				json.NewEncoder(w).Encode(map[string]any{
					"services": map[string]any{
						"not-an-object":     "payload-not-for-logs",
						"type-not-a-string": map[string]any{"name": "type-not-a-string", "type": float64(12), "advanced": false},
						"advanced-not-bool": map[string]any{"name": "advanced-not-bool", "type": "custom", "advanced": "no"},
						"svc-ok":            map[string]any{"name": "svc-ok", "type": "custom", "advanced": false},
						"cr-ok":             map[string]any{"name": "cr-ok", "type": "custom-resource"},
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)

		data, err := syncItems(ctx, t, s, allProjectWalkTypes)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{
			"project/p1",
			"revision/main",
			"service/svc-ok",
			"custom-resource/cr-ok",
		}, itemNames(t, data))

		warnings := logs.records(t, "warn")
		assert.Len(t, warnings, 5) // 2 projects, 2 revisions, 1 service entry
		assert.Empty(t, logs.records(t, "error"))
		assert.NotContains(t, logs.out.String(), "payload-not-for-logs")
	})

	t.Run("warns once for a project without a default branch", func(t *testing.T) {
		ctx, logs := withCapturedLogs(t.Context())

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				json.NewEncoder(w).Encode([]map[string]any{{"_id": "p1", "projectId": "project-1"}})
			case "/backend/projects/p1/revisions":
				json.NewEncoder(w).Encode([]map[string]any{{"name": "main"}, {"name": "feature"}})
			case "/backend/projects/p1/revisions/main/configuration", "/backend/projects/p1/revisions/feature/configuration":
				json.NewEncoder(w).Encode(map[string]any{
					"services": map[string]any{
						"svc-1": map[string]any{"name": "svc-1", "type": "custom", "advanced": false},
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		s := newSyncTestSource(t, handler)

		data, err := syncItems(ctx, t, s, allProjectWalkTypes)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"project/p1", "revision/main", "revision/feature"}, itemNames(t, data))

		warnings := logs.records(t, "warn")
		require.Len(t, warnings, 1)
		assert.Equal(t, "p1", warnings[0]["_id"])
		assert.Equal(t, "project-1", warnings[0]["projectId"])
	})

	emptyConfigurations := map[string]http.HandlerFunc{
		"configuration without services": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"key": "value"})
		},
		"configuration with services not an object": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"services": []any{"svc-1"}})
		},
		"empty configuration": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	}

	for name, configurationHandler := range emptyConfigurations {
		t.Run(name+" yields no service or custom resource", func(t *testing.T) {
			ctx, logs := withCapturedLogs(t.Context())

			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/backend/projects/":
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode([]map[string]any{{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"}})
				case "/backend/projects/p1/revisions":
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode([]map[string]any{{"name": "main"}})
				case "/backend/projects/p1/revisions/main/configuration":
					configurationHandler(w, r)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			s := newSyncTestSource(t, handler)

			data, err := syncItems(ctx, t, s, allProjectWalkTypes)
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"project/p1", "revision/main"}, itemNames(t, data))

			assert.Empty(t, logs.records(t, "warn"))
			debugRecords := logs.records(t, "debug")
			debugMessages := make([]any, 0, len(debugRecords))
			for _, record := range debugRecords {
				debugMessages = append(debugMessages, record["@message"])
			}
			assert.Contains(t, debugMessages, "console configuration without services, nothing to emit")
		})
	}
}

func TestSource_handleEvent_malformedData(t *testing.T) {
	configurationEvent := event{
		EventName:      "configuration_created",
		EventTimestamp: 1672531200000,
		Payload: map[string]any{
			"projectId":    "p1",
			"revisionName": "main",
		},
	}

	newEventSource := func(t *testing.T, handler http.HandlerFunc) *Source {
		t.Helper()
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		t.Setenv("CONSOLE_ENDPOINT", server.URL)

		cs, err := service.NewConsoleService()
		require.NoError(t, err)
		return &Source{cs: cs}
	}

	collect := func(t *testing.T, ch chan source.Data) []source.Data {
		t.Helper()
		close(ch)
		var data []source.Data
		for d := range ch {
			data = append(data, d)
		}
		return data
	}

	t.Run("project without a default branch emits no service", func(t *testing.T) {
		ctx, logs := withCapturedLogs(t.Context())

		var configurationRequests atomic.Int32
		s := newEventSource(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/p1":
				json.NewEncoder(w).Encode(map[string]any{"_id": "p1", "projectId": "project-1"})
			case "/backend/projects/p1/revisions/main/configuration":
				configurationRequests.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		ch := make(chan source.Data, 5)
		err := s.handleEvent(ctx, configurationEvent, allProjectWalkTypes, ch)
		require.NoError(t, err)

		assert.ElementsMatch(t, []string{"project/p1", "revision/main"}, itemNames(t, collect(t, ch)))
		assert.Zero(t, configurationRequests.Load())
		warnings := logs.records(t, "warn")
		require.Len(t, warnings, 1)
		assert.Equal(t, "p1", warnings[0]["_id"])
	})

	t.Run("service entries that are not objects are skipped", func(t *testing.T) {
		ctx, logs := withCapturedLogs(t.Context())

		s := newEventSource(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/p1":
				json.NewEncoder(w).Encode(map[string]any{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"})
			case "/backend/projects/p1/revisions/main/configuration":
				json.NewEncoder(w).Encode(map[string]any{
					"services": map[string]any{
						"svc-1":         map[string]any{"name": "svc-1", "type": "custom", "advanced": false},
						"not-an-object": "payload-not-for-logs",
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		ch := make(chan source.Data, 5)
		err := s.handleEvent(ctx, configurationEvent, map[string]source.MappingExtras{serviceResource: {}}, ch)
		require.NoError(t, err)

		assert.Equal(t, []string{"service/svc-1"}, itemNames(t, collect(t, ch)))
		warnings := logs.records(t, "warn")
		require.Len(t, warnings, 1)
		assert.Equal(t, "not-an-object", warnings[0]["serviceKey"])
		assert.Equal(t, "main", warnings[0]["revisionName"])
		assert.NotContains(t, logs.out.String(), "payload-not-for-logs")
	})

	t.Run("returns nil when the context is cancelled while a send is blocked", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		s := &Source{}
		otherEvent := event{EventName: "other_resource_updated", EventTimestamp: 1672531200000, Payload: map[string]any{"foo": "bar"}}

		err := s.handleEvent(ctx, otherEvent, map[string]source.MappingExtras{"other_resource": {}}, make(chan source.Data))
		require.NoError(t, err)
	})

	t.Run("returns nil when the context is cancelled during a configuration event", func(t *testing.T) {
		s := newEventSource(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"})
		})

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		err := s.handleEvent(ctx, configurationEvent, map[string]source.MappingExtras{projectResource: {}}, make(chan source.Data))
		require.NoError(t, err)
	})
}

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

func TestSource_StartSyncProcess_requestsPerSelection(t *testing.T) {
	// Three projects with two revisions each: two default to main, one has no
	// default branch.
	const projectCount = 3

	newCountingSource := func(t *testing.T) (*Source, *sync.Map) {
		t.Helper()

		var requests sync.Map
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter, _ := requests.LoadOrStore(r.URL.Path, new(atomic.Int32))
			counter.(*atomic.Int32).Add(1)

			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend/projects/":
				json.NewEncoder(w).Encode([]map[string]any{
					{"_id": "p1", "projectId": "project-1", "defaultBranch": "main"},
					{"_id": "p2", "projectId": "project-2", "defaultBranch": "main"},
					{"_id": "p3", "projectId": "project-3"},
				})
			case "/backend/projects/p1/revisions", "/backend/projects/p2/revisions", "/backend/projects/p3/revisions":
				json.NewEncoder(w).Encode([]map[string]any{{"name": "main"}, {"name": "feature"}})
			case "/backend/projects/p1/revisions/main/configuration", "/backend/projects/p2/revisions/main/configuration":
				json.NewEncoder(w).Encode(map[string]any{"services": map[string]any{
					"svc-1": map[string]any{"name": "svc-1", "type": "custom", "advanced": false},
					"cr-1":  map[string]any{"name": "cr-1", "type": "custom-resource"},
				}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		return newSyncTestSource(t, handler), &requests
	}

	countPaths := func(requests *sync.Map) map[string]int32 {
		counts := make(map[string]int32)
		requests.Range(func(key, value any) bool {
			counts[key.(string)] = value.(*atomic.Int32).Load()
			return true
		})
		return counts
	}

	revisionPaths := map[string]int32{
		"/backend/projects/p1/revisions": 1,
		"/backend/projects/p2/revisions": 1,
		"/backend/projects/p3/revisions": 1,
	}
	defaultBranchConfigurationPaths := map[string]int32{
		"/backend/projects/p1/revisions/main/configuration": 1,
		"/backend/projects/p2/revisions/main/configuration": 1,
	}
	merge := func(maps ...map[string]int32) map[string]int32 {
		result := map[string]int32{"/backend/projects/": 1}
		for _, m := range maps {
			for path, count := range m {
				result[path] = count
			}
		}
		return result
	}

	tests := map[string]struct {
		typesToSync      map[string]source.MappingExtras
		expectedRequests map[string]int32
		expectedItems    int
	}{
		"projects read only the project list": {
			typesToSync:      map[string]source.MappingExtras{projectResource: {}},
			expectedRequests: merge(),
			expectedItems:    projectCount,
		},
		"revisions read the revisions of every project and no configuration": {
			typesToSync:      map[string]source.MappingExtras{revisionResource: {}},
			expectedRequests: merge(revisionPaths),
			expectedItems:    projectCount * 2,
		},
		"services read only the default branch configurations": {
			typesToSync:      map[string]source.MappingExtras{serviceResource: {}},
			expectedRequests: merge(revisionPaths, defaultBranchConfigurationPaths),
			expectedItems:    2,
		},
		"custom resources read only the default branch configurations": {
			typesToSync:      map[string]source.MappingExtras{customResourceResource: {}},
			expectedRequests: merge(revisionPaths, defaultBranchConfigurationPaths),
			expectedItems:    2,
		},
		"every project walk type reads each default branch configuration once": {
			typesToSync:      allProjectWalkTypes,
			expectedRequests: merge(revisionPaths, defaultBranchConfigurationPaths),
			expectedItems:    projectCount + projectCount*2 + 2 + 2,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			s, requests := newCountingSource(t)

			data, err := syncItems(t.Context(), t, s, tc.typesToSync)
			require.NoError(t, err)
			assert.Len(t, data, tc.expectedItems)
			assert.Equal(t, tc.expectedRequests, countPaths(requests))
		})
	}
}
