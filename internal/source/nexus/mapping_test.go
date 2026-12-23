// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// internalMappingsSource is the source the internal Nexus mappings are bundled for.
	internalMappingsSource = "nexus"
	// dockerImagesMappingName is the name of the internal Docker images mapping.
	dockerImagesMappingName = "dockerimages"

	// testComponentID is the REST API id of the fixture component.
	testComponentID = "docker-hosted-component-0001"
	// testDownloadURL is the download address of the manifest of the fixture component.
	testDownloadURL = "https://nexus.example.com/repository/docker-hosted/v2/my-org/my-service/manifests/1.2.0"
	// testManifestSHA256 is the checksum of the manifest of the fixture component.
	testManifestSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// testComponentJSON is a Docker image component as the Nexus REST API returns it, in the listing
// of the components and when read by id.
const testComponentJSON = `{
  "id": "docker-hosted-component-0001",
  "repository": "docker-hosted",
  "format": "docker",
  "group": null,
  "name": "my-org/my-service",
  "version": "1.2.0",
  "assets": [
    {
      "downloadUrl": "https://nexus.example.com/repository/docker-hosted/v2/my-org/my-service/manifests/1.2.0",
      "path": "v2/my-org/my-service/manifests/1.2.0",
      "id": "docker-hosted-asset-0001",
      "repository": "docker-hosted",
      "format": "docker",
      "checksum": {
        "sha1": "0123456789abcdef0123456789abcdef01234567",
        "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
      },
      "contentType": "application/vnd.docker.distribution.manifest.v2+json",
      "lastModified": "2025-12-01T08:00:00.000+00:00",
      "lastDownloaded": "2025-12-02T10:00:00.000+00:00",
      "fileSize": 1234
    }
  ]
}`

// testComponent decodes testComponentJSON with encoding/json, as the client does, so numbers are
// float64 and JSON nulls are nil values.
func testComponent(t *testing.T) map[string]any {
	t.Helper()

	var component map[string]any
	require.NoError(t, json.Unmarshal([]byte(testComponentJSON), &component))
	return component
}

// imageIdentifier returns the identifier the mapping gives the image name:version on host.
func imageIdentifier(host, name, version string) string {
	sum := sha256.Sum256([]byte(host + "/" + name + ":" + version))
	return hex.EncodeToString(sum[:])
}

// fixtureSource returns a source reading the docker-hosted repository of an API that holds
// component as its only component.
func fixtureSource(t *testing.T, component map[string]any) *Source {
	t.Helper()

	return newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body any
		switch r.URL.Path {
		case "/service/rest/v1/repositories/docker-hosted":
			body = map[string]any{"name": "docker-hosted", "format": "docker", "type": "hosted"}
		case "/service/rest/v1/components":
			body = map[string]any{"items": []map[string]any{component}, "continuationToken": nil}
		case "/service/rest/v1/components/" + testComponentID:
			body = component
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(body))
	}), "docker-hosted")
}

// syncOne runs a sync of src and returns the only data it emits.
func syncOne(t *testing.T, src *Source) source.Data {
	t.Helper()

	results := make(chan source.Data, 10)
	require.NoError(t, src.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, results))
	close(results)

	emitted := collectData(t, results)
	require.Len(t, emitted, 1)
	require.Equal(t, source.DataOperationUpsert, emitted[0].Operation)
	return emitted[0]
}

// processEvent runs a component webhook event with action over src, as the webhook of src does,
// and returns the only data it emits.
func processEvent(t *testing.T, src *Source, action string) source.Data {
	t.Helper()

	body, err := json.Marshal(map[string]any{
		"timestamp":      "2025-12-03T09:00:00Z",
		"nodeId":         "node-0001",
		"initiator":      "admin/192.0.2.10",
		"repositoryName": "docker-hosted",
		"action":         action,
		"component": map[string]any{
			"id":          "raw-0001",
			"componentId": testComponentID,
			"format":      "docker",
			"name":        "my-org/my-service",
			"group":       "",
			"version":     "1.2.0",
		},
	})
	require.NoError(t, err)

	data, err := (&componentEventProcessor{}).process(t.Context(), src.client, src.api.URLHost, map[string]source.MappingExtras{dockerImageType: {}}, body)
	require.NoError(t, err)
	require.Len(t, data, 1)
	return data[0]
}

// loadInternalMapper builds the mapper of the internal Nexus mapping called name the way the CLI
// does, from the mappings bundled in the binary, and checks that it maps dataType.
func loadInternalMapper(t *testing.T, name, dataType string) mapper.Mapper {
	t.Helper()

	configs, err := mappings.ForSource(internalMappingsSource)
	require.NoError(t, err)

	for _, mapping := range configs {
		if mapping.Name != name {
			continue
		}

		require.Equal(t, dataType, mapping.Type)
		templates := mapping.Mappings
		m, err := mapper.New(templates.Identifier, templates.Metadata, templates.Spec, templates.Extra, mapper.WithCreateIf(mapping.CreateIf))
		require.NoError(t, err)
		return m
	}

	require.FailNow(t, "internal nexus mapping not found", name)
	return nil
}

func TestDockerImagesMapping(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, dockerImagesMappingName, dockerImageType)

	// expected returns what the mapping renders for the fixture component read from host.
	expected := func(host string) mapper.MappedData {
		return mapper.MappedData{
			Identifier: imageIdentifier(host, "my-org/my-service", "1.2.0"),
			Metadata:   map[string]any{"title": host + "/my-org/my-service:1.2.0"},
			Spec: map[string]any{
				"host":       host,
				"name":       "my-org/my-service",
				"version":    "1.2.0",
				"repository": "docker-hosted",
				"format":     "docker",
				"tags":       []any{},
				"assets": []any{map[string]any{
					"sha256":         testManifestSHA256,
					"downloadUrl":    testDownloadURL,
					"lastModified":   "2025-12-01T08:00:00.000+00:00",
					"lastDownloaded": "2025-12-02T10:00:00.000+00:00",
				}},
			},
		}
	}

	t.Run("a synced image with tags", func(t *testing.T) {
		t.Parallel()

		component := testComponent(t)
		component["tags"] = []any{"release", "stable"}
		src := fixtureSource(t, component)

		output, extras, err := m.ApplyTemplates(syncOne(t, src).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Empty(t, extras)

		want := expected(src.api.URLHost)
		want.Spec["tags"] = []any{"release", "stable"}
		assert.Equal(t, want, output)
	})

	t.Run("an image without tags has an empty list of tags", func(t *testing.T) {
		t.Parallel()

		src := fixtureSource(t, testComponent(t))
		output, _, err := m.ApplyTemplates(syncOne(t, src).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, expected(src.api.URLHost), output)
	})

	for _, action := range []string{actionCreated, actionUpdated} {
		t.Run("a "+action+" event renders the synced item", func(t *testing.T) {
			t.Parallel()

			component := testComponent(t)
			component["tags"] = []any{}
			src := fixtureSource(t, component)

			synced, _, err := m.ApplyTemplates(syncOne(t, src).Values, mapper.ParentItemInfo{})
			require.NoError(t, err)

			data := processEvent(t, src, action)
			require.Equal(t, source.DataOperationUpsert, data.Operation)
			output, _, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			assert.Equal(t, synced, output)
			assert.Equal(t, expected(src.api.URLHost), output)
		})
	}

	t.Run("a DELETED event deletes the synced item", func(t *testing.T) {
		t.Parallel()

		src := fixtureSource(t, testComponent(t))
		data := processEvent(t, src, actionDeleted)
		require.Equal(t, source.DataOperationDelete, data.Operation)

		identifier, extras, err := m.ApplyIdentifierTemplate(data.Values)
		require.NoError(t, err)
		assert.Equal(t, imageIdentifier(src.api.URLHost, "my-org/my-service", "1.2.0"), identifier)
		assert.Empty(t, extras)
	})

	t.Run("a version that reads as another yaml type stays a string", func(t *testing.T) {
		t.Parallel()

		for _, version := range []string{"1.10", "2", "2024-01-01", "true"} {
			t.Run(version, func(t *testing.T) {
				t.Parallel()

				component := testComponent(t)
				component["version"] = version
				src := fixtureSource(t, component)

				output, _, err := m.ApplyTemplates(syncOne(t, src).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				assert.Equal(t, imageIdentifier(src.api.URLHost, "my-org/my-service", version), output.Identifier)
				assert.Equal(t, map[string]any{"title": src.api.URLHost + "/my-org/my-service:" + version}, output.Metadata)
				assert.Equal(t, version, output.Spec["version"])
			})
		}
	})

	t.Run("a component read without repository and format renders them as empty strings", func(t *testing.T) {
		t.Parallel()

		component := testComponent(t)
		component["repository"] = nil
		delete(component, "format")
		src := fixtureSource(t, component)

		output, _, err := m.ApplyTemplates(processEvent(t, src, actionUpdated).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		for _, field := range []string{"repository", "format"} {
			assert.IsType(t, "", output.Spec[field], field)
			assert.Empty(t, output.Spec[field], field)
		}
	})

	t.Run("optional asset fields missing fall back", func(t *testing.T) {
		t.Parallel()

		component := testComponent(t)
		component["tags"] = []any{}
		asset := component["assets"].([]any)[0].(map[string]any)
		asset["lastDownloaded"] = nil
		delete(asset, "checksum")
		delete(asset, "lastModified")
		src := fixtureSource(t, component)

		output, _, err := m.ApplyTemplates(syncOne(t, src).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, []any{map[string]any{
			"sha256":         "",
			"downloadUrl":    testDownloadURL,
			"lastModified":   "",
			"lastDownloaded": "",
		}}, output.Spec["assets"])
	})
}
