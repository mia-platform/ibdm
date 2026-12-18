// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
	"github.com/mia-platform/ibdm/internal/source/console/service"
)

func TestSource_GetWebhook(t *testing.T) {
	t.Parallel()
	t.Run("fails when CONSOLE_WEBHOOK_SECRET is missing", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()

		s := Source{
			webhook: webhookSettings{
				WebhookPath:   "/webhook",
				missingSecret: ErrWebhookSecretMissing,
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
				webhook: webhookSettings{
					WebhookPath:   "/webhook",
					WebhookSecret: "secret",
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
			cs := service.NewConsoleService(service.Settings{Endpoint: server.URL})
			src := Source{cs: cs}

			ch := make(chan source.Data, len(test.expectedData)+1)

			typesToStream := map[string]source.MappingExtras{
				serviceResource:  {},
				revisionResource: {},
				projectResource:  {},
				"other_resource": {},
			}

			err := src.handleEvent(ctx, test.event, typesToStream, ch)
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
