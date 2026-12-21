// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// internalMappingsSource is the source the internal Bitbucket mappings are bundled for.
	internalMappingsSource = "bitbucket"
	// repositoriesMappingName is the name of the internal repositories mapping.
	repositoriesMappingName = "repositories"
	// pipelinesMappingName is the name of the internal pipelines mapping.
	pipelinesMappingName = "pipelines"

	// bitbucketURNPrefix is the prefix of the Catalog URNs of the Bitbucket items.
	bitbucketURNPrefix = "urn:mia-platform-catalog:bitbucket.mia-platform.eu:v1:"
	// partOfRelationshipType is the URN of the part-of relationship type.
	partOfRelationshipType = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"

	// testRepositoryURL is the web address of the fixture repository.
	testRepositoryURL = "https://bitbucket.example.com/my-workspace/my-service"
	// testPipelineUUID is the uuid of the fixture pipeline, without its braces.
	testPipelineUUID = "0b6c1a2e-0000-4000-8000-000000000001"
)

// testRepositoryJSON is a repository as the Bitbucket REST API returns it.
const testRepositoryJSON = `{
  "type": "repository",
  "full_name": "my-workspace/my-service",
  "links": {"html": {"href": "https://bitbucket.example.com/my-workspace/my-service"}},
  "name": "my-service",
  "slug": "my-service",
  "description": "The service of my-workspace",
  "scm": "git",
  "is_private": true,
  "uuid": "{0b6c1a2e-0000-4000-8000-000000000002}",
  "created_on": "2025-01-10T09:00:00.000000+00:00",
  "updated_on": "2025-12-01T08:00:00.000000+00:00",
  "size": 102400,
  "language": "go",
  "has_issues": false,
  "mainbranch": {"name": "main", "type": "branch"},
  "project": {"type": "project", "key": "PROJ", "name": "My Project"},
  "workspace": {"type": "workspace", "slug": "my-workspace", "name": "My Workspace"}
}`

// testPipelineJSON is a completed pipeline as the Bitbucket REST API returns it.
const testPipelineJSON = `{
  "type": "pipeline",
  "uuid": "{0b6c1a2e-0000-4000-8000-000000000001}",
  "build_number": 42,
  "target": {
    "type": "pipeline_ref_target",
    "ref_type": "branch",
    "ref_name": "main",
    "commit": {"type": "commit", "hash": "0123456789abcdef0123456789abcdef01234567"},
    "selector": {"type": "branches", "pattern": "main"}
  },
  "trigger": {"type": "pipeline_trigger_push", "name": "PUSH"},
  "state": {
    "type": "pipeline_state_completed",
    "name": "COMPLETED",
    "result": {"type": "pipeline_state_completed_successful", "name": "SUCCESSFUL"}
  },
  "created_on": "2025-12-02T10:31:00.000000Z",
  "completed_on": "2025-12-02T10:35:00.000000Z",
  "build_seconds_used": 240,
  "duration_in_seconds": 239
}`

// testWebhookRepositoryJSON is the repository a repo:push webhook event carries: a summary that
// misses most of the fields of the API.
const testWebhookRepositoryJSON = `{
  "type": "repository",
  "full_name": "my-workspace/my-service",
  "name": "my-service",
  "uuid": "{0b6c1a2e-0000-4000-8000-000000000002}",
  "links": {"html": {"href": "https://bitbucket.example.com/my-workspace/my-service"}},
  "is_private": true,
  "scm": "git",
  "project": {"type": "project", "key": "PROJ", "name": "My Project"},
  "workspace": {"type": "workspace", "slug": "my-workspace", "name": "My Workspace"}
}`

// decodeObject decodes raw with encoding/json, as the client does, so numbers are float64 and
// JSON nulls are nil values.
func decodeObject(t *testing.T, raw string) map[string]any {
	t.Helper()

	var object map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &object))
	return object
}

// sha256Hex returns the hexadecimal SHA-256 of value, as the sha256sum template function does.
func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// timestamp parses an RFC 3339 value: the mappings print dates unquoted, so they reach the spec as
// the time.Time the YAML decoder makes of them, and the destination sends them back as RFC 3339.
func timestamp(t *testing.T, value string) time.Time {
	t.Helper()

	parsed, err := time.Parse(time.RFC3339, value)
	require.NoError(t, err)
	return parsed
}

// fixtureClient returns a client whose API holds repository as the only repository of
// my-workspace, with pipelines as its pipelines. A nil repository makes the API refuse every
// request.
func fixtureClient(t *testing.T, repository map[string]any, pipelines ...map[string]any) *client {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if repository == nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}

		var body any
		switch r.URL.Path {
		case "/2.0/repositories/my-workspace":
			body = map[string]any{"values": []map[string]any{repository}}
		case "/2.0/repositories/my-workspace/my-service":
			body = repository
		case "/2.0/repositories/my-workspace/my-service/pipelines":
			body = map[string]any{"values": pipelines}
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(body))
	}))
	t.Cleanup(server.Close)

	return &client{baseURL: server.URL, accessToken: "test-token", httpClient: server.Client()}
}

// syncOne runs a sync of dataType over the API of c and returns the only data it emits.
func syncOne(t *testing.T, c *client, dataType string) source.Data {
	t.Helper()

	src := &Source{workspace: "my-workspace", client: c}
	results := make(chan source.Data, 10)
	require.NoError(t, src.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dataType: {}}, results))
	close(results)

	var emitted []source.Data
	for data := range results {
		emitted = append(emitted, data)
	}
	require.Len(t, emitted, 1)
	require.Equal(t, dataType, emitted[0].Type)
	require.Equal(t, source.DataOperationUpsert, emitted[0].Operation)
	return emitted[0]
}

// loadInternalMapper builds the mapper of the internal Bitbucket mapping called name the way the
// CLI does, from the mappings bundled in the binary, and checks that it maps dataType.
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

	require.FailNow(t, "internal bitbucket mapping not found", name)
	return nil
}

func TestRepositoriesMapping(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, repositoriesMappingName, repositoryType)
	expected := mapper.MappedData{
		Identifier: sha256Hex(testRepositoryURL),
		Metadata:   map[string]any{"title": "my-workspace/my-service"},
		Spec: map[string]any{
			"fullName":      "my-workspace/my-service",
			"uuid":          "0b6c1a2e-0000-4000-8000-000000000002",
			"name":          "my-service",
			"slug":          "my-service",
			"description":   "The service of my-workspace",
			"isPrivate":     true,
			"scm":           "git",
			"language":      "go",
			"htmlUrl":       testRepositoryURL,
			"defaultBranch": "main",
			"createdOn":     timestamp(t, "2025-01-10T09:00:00.000000+00:00"),
			"updatedOn":     timestamp(t, "2025-12-01T08:00:00.000000+00:00"),
			"projectName":   "My Project",
			"workspaceName": "My Workspace",
		},
	}

	t.Run("a synced repository", func(t *testing.T) {
		t.Parallel()

		data := syncOne(t, fixtureClient(t, decodeObject(t, testRepositoryJSON)), repositoryType)
		output, extras, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Empty(t, extras)
		assert.Equal(t, expected, output)
	})

	t.Run("a webhook event renders the repository the API returns", func(t *testing.T) {
		t.Parallel()

		c := fixtureClient(t, decodeObject(t, testRepositoryJSON))
		body, err := json.Marshal(map[string]any{"repository": decodeObject(t, testWebhookRepositoryJSON)})
		require.NoError(t, err)

		data, err := (&repositoryEventProcessor{}).process(t.Context(), c, map[string]source.MappingExtras{repositoryType: {}}, body)
		require.NoError(t, err)
		require.Len(t, data, 1)

		output, _, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, expected, output)
	})

	t.Run("a webhook event renders its own repository when the API fails", func(t *testing.T) {
		t.Parallel()

		body, err := json.Marshal(map[string]any{"repository": decodeObject(t, testWebhookRepositoryJSON)})
		require.NoError(t, err)

		data, err := (&repositoryEventProcessor{}).process(t.Context(), fixtureClient(t, nil), map[string]source.MappingExtras{repositoryType: {}}, body)
		require.NoError(t, err)
		require.Len(t, data, 1)

		output, _, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, expected.Identifier, output.Identifier)
		for _, field := range []string{"createdOn", "updatedOn"} {
			assert.IsType(t, "", output.Spec[field], field)
			assert.Empty(t, output.Spec[field], field)
		}
	})

	t.Run("a description carrying yaml syntax stays one string", func(t *testing.T) {
		t.Parallel()

		for _, description := range []string{"Payments: the service", "[draft] tool", "Fast # really"} {
			repository := decodeObject(t, testRepositoryJSON)
			repository["description"] = description

			output, _, err := m.ApplyTemplates(syncOne(t, fixtureClient(t, repository), repositoryType).Values, mapper.ParentItemInfo{})
			require.NoError(t, err, description)
			assert.Equal(t, description, output.Spec["description"])
		}
	})

	t.Run("a project and a workspace name carrying yaml syntax stay one string", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"Payments: core", "[legacy] apps", "Apps # old", "true", "1.10"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				repository := decodeObject(t, testRepositoryJSON)
				repository["project"].(map[string]any)["name"] = name
				repository["workspace"].(map[string]any)["name"] = name

				output, _, err := m.ApplyTemplates(syncOne(t, fixtureClient(t, repository), repositoryType).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				assert.Equal(t, expected.Identifier, output.Identifier)
				assert.Equal(t, name, output.Spec["projectName"])
				assert.Equal(t, name, output.Spec["workspaceName"])
			})
		}
	})

	t.Run("optional fields missing or null fall back", func(t *testing.T) {
		t.Parallel()

		repository := decodeObject(t, testRepositoryJSON)
		repository["description"] = ""
		repository["language"] = ""
		repository["mainbranch"] = nil
		delete(repository, "project")
		delete(repository, "workspace")

		data := syncOne(t, fixtureClient(t, repository), repositoryType)
		output, _, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
		require.NoError(t, err)

		assert.Equal(t, expected.Identifier, output.Identifier)
		for _, field := range []string{"description", "language", "defaultBranch", "projectName", "workspaceName"} {
			assert.IsType(t, "", output.Spec[field], field)
			assert.Empty(t, output.Spec[field], field)
		}
	})
}

func TestPipelinesMapping(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, pipelinesMappingName, pipelineType)
	expectedIdentifier := sha256Hex(testPipelineUUID)
	sourceRef := bitbucketURNPrefix + "Pipeline:" + expectedIdentifier
	targetRef := bitbucketURNPrefix + "Repository:" + sha256Hex(testRepositoryURL)

	// syncPipeline runs a sync of the pipelines of the fixture repository, holding only pipeline.
	syncPipeline := func(t *testing.T, pipeline map[string]any) source.Data {
		t.Helper()
		return syncOne(t, fixtureClient(t, decodeObject(t, testRepositoryJSON), pipeline), pipelineType)
	}

	t.Run("a completed pipeline is part of its repository", func(t *testing.T) {
		t.Parallel()

		data := syncPipeline(t, decodeObject(t, testPipelineJSON))
		output, extras, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
		require.NoError(t, err)

		assert.Equal(t, expectedIdentifier, output.Identifier)
		assert.Equal(t, map[string]any{"title": "my-service #42"}, output.Metadata)
		assert.Equal(t, map[string]any{
			"uuid":               testPipelineUUID,
			"buildNumber":        42,
			"state":              "COMPLETED",
			"result":             "SUCCESSFUL",
			"createdOn":          timestamp(t, "2025-12-02T10:31:00Z"),
			"completedOn":        timestamp(t, "2025-12-02T10:35:00Z"),
			"durationInSeconds":  239,
			"buildSecondsUsed":   240,
			"targetRef":          "main",
			"repositoryFullName": "my-workspace/my-service",
			"repositoryHtmlUrl":  testRepositoryURL,
		}, output.Spec)

		assert.Equal(t, []mapper.ExtraMappedData{{
			APIVersion: mappings.RelationshipsAPIVersion,
			ItemFamily: mappings.RelationshipsItemFamily,
			Identifier: sha256Hex(sourceRef + "-" + partOfRelationshipType + "-" + targetRef),
			Spec:       map[string]any{"sourceRef": sourceRef, "targetRef": targetRef, "typeRef": partOfRelationshipType},
		}}, extras)
	})

	t.Run("a running pipeline has no result and no completion yet", func(t *testing.T) {
		t.Parallel()

		pipeline := decodeObject(t, testPipelineJSON)
		pipeline["state"] = map[string]any{
			"type":  "pipeline_state_in_progress",
			"name":  "IN_PROGRESS",
			"stage": map[string]any{"type": "pipeline_state_in_progress_running", "name": "RUNNING"},
		}
		delete(pipeline, "completed_on")
		delete(pipeline, "duration_in_seconds")
		delete(pipeline, "build_seconds_used")

		output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)

		assert.Equal(t, expectedIdentifier, output.Identifier)
		assert.Equal(t, "IN_PROGRESS", output.Spec["state"])
		for _, field := range []string{"result", "completedOn"} {
			assert.Empty(t, output.Spec[field], field)
		}
		for _, field := range []string{"durationInSeconds", "buildSecondsUsed"} {
			assert.Contains(t, output.Spec, field)
			assert.Nil(t, output.Spec[field], field)
		}
	})

	t.Run("the durations are numbers, zero included, or null", func(t *testing.T) {
		t.Parallel()

		testCases := map[string]struct {
			value    any
			omit     bool
			expected any
		}{
			"present":    {value: 42, expected: 42},
			"zero":       {value: 0, expected: 0},
			"missing":    {omit: true, expected: nil},
			"null value": {value: nil, expected: nil},
		}

		for name, testCase := range testCases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := decodeObject(t, testPipelineJSON)
				for _, key := range []string{"duration_in_seconds", "build_seconds_used"} {
					if testCase.omit {
						delete(pipeline, key)
						continue
					}
					pipeline[key] = testCase.value
				}

				output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				for _, field := range []string{"durationInSeconds", "buildSecondsUsed"} {
					require.Contains(t, output.Spec, field)
					assert.IsType(t, testCase.expected, output.Spec[field], field)
					assert.Equal(t, testCase.expected, output.Spec[field], field)
				}
			})
		}
	})

	t.Run("a pipeline without a target has no target ref", func(t *testing.T) {
		t.Parallel()

		pipeline := decodeObject(t, testPipelineJSON)
		delete(pipeline, "target")

		output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Empty(t, output.Spec["targetRef"])
	})

	t.Run("a target ref that reads as another yaml type stays a string", func(t *testing.T) {
		t.Parallel()

		for _, ref := range []string{"1.10", "2024-01-01", "true", "2"} {
			t.Run(ref, func(t *testing.T) {
				t.Parallel()

				pipeline := decodeObject(t, testPipelineJSON)
				pipeline["target"].(map[string]any)["ref_name"] = ref

				output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				assert.Equal(t, expectedIdentifier, output.Identifier)
				assert.Equal(t, ref, output.Spec["targetRef"])
			})
		}
	})

	t.Run("a pipeline of a pull request or a commit has no target ref", func(t *testing.T) {
		t.Parallel()

		for _, target := range []map[string]any{
			{"type": "pipeline_pullrequest_target", "source": "feature/new-thing", "destination": "main"},
			{"type": "pipeline_commit_target", "commit": map[string]any{"type": "commit", "hash": "0123456789abcdef0123456789abcdef01234567"}},
		} {
			pipeline := decodeObject(t, testPipelineJSON)
			pipeline["target"] = target

			output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			assert.IsType(t, "", output.Spec["targetRef"])
			assert.Empty(t, output.Spec["targetRef"])
		}
	})
}
