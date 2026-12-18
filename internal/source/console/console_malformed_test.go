// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
	"github.com/mia-platform/ibdm/internal/source/console/service"
)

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
		cs := service.NewConsoleService(service.Settings{Endpoint: server.URL})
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
