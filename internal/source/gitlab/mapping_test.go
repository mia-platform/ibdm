// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"encoding/json"
	"maps"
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
	// internalMappingsSource is the source the internal GitLab mappings are bundled for.
	internalMappingsSource = "gitlab"
	// projectsMappingName is the name of the internal projects mapping.
	projectsMappingName = "projects"
	// pipelinesMappingName is the name of the internal pipelines mapping.
	pipelinesMappingName = "pipelines"
	// accessTokensMappingName is the name of the internal access tokens mapping.
	accessTokensMappingName = "accesstokens"
)

// yamlLikeTexts are free texts that YAML reads as something else when they are printed unquoted:
// a mapping key, a flow sequence, a comment, a boolean, a number.
var yamlLikeTexts = []string{"Payments: the portal", "[legacy] portal", "Portal # old", "true", "1.10"}

// testProjectJSON is a project as the GitLab REST API returns it.
const testProjectJSON = `{
  "id": 102,
  "name": "legacy-portal",
  "name_with_namespace": "Acme Widgets / legacy-portal",
  "path": "legacy-portal",
  "path_with_namespace": "acme-widgets/legacy-portal",
  "created_at": "2025-02-01T09:00:00Z",
  "default_branch": "main",
  "tag_list": ["catalog"],
  "topics": ["catalog"],
  "ssh_url_to_repo": "git@git.example.com:acme-widgets/legacy-portal.git",
  "http_url_to_repo": "https://git.example.com/acme-widgets/legacy-portal.git",
  "web_url": "https://git.example.com/acme-widgets/legacy-portal",
  "forks_count": 1,
  "star_count": 4,
  "last_activity_at": "2025-12-01T08:00:00Z",
  "packages_enabled": true,
  "empty_repo": false,
  "archived": true,
  "visibility": "private",
  "issues_enabled": true,
  "merge_requests_enabled": true,
  "wiki_enabled": false,
  "jobs_enabled": true,
  "snippets_enabled": false,
  "container_registry_enabled": true,
  "service_desk_enabled": false,
  "can_create_merge_request_in": true,
  "issues_access_level": "enabled",
  "repository_access_level": "enabled",
  "merge_requests_access_level": "enabled",
  "forking_access_level": "enabled",
  "wiki_access_level": "disabled",
  "builds_access_level": "enabled",
  "snippets_access_level": "disabled",
  "pages_access_level": "private",
  "security_and_compliance_access_level": "private",
  "releases_access_level": "enabled",
  "environments_access_level": "enabled",
  "feature_flags_access_level": "enabled",
  "infrastructure_access_level": "enabled",
  "package_registry_access_level": "enabled",
  "creator_id": 42,
  "public_jobs": true,
  "only_allow_merge_if_pipeline_succeeds": true,
  "request_access_enabled": false,
  "merge_method": "merge",
  "owner": null,
  "updated_at": "2025-12-01T08:00:00Z"
}`

// testPipelineJSON is a finished pipeline as the GitLab REST API returns it when read by id.
const testPipelineJSON = `{
  "id": 1001,
  "iid": 12,
  "project_id": 102,
  "status": "success",
  "source": "push",
  "ref": "main",
  "sha": "0123456789abcdef0123456789abcdef01234567",
  "created_at": "2025-12-02T10:31:00.000Z",
  "updated_at": "2025-12-02T10:35:00.000Z",
  "finished_at": "2025-12-02T10:35:00.000Z",
  "web_url": "https://git.example.com/acme-widgets/legacy-portal/-/pipelines/1001",
  "user": {"id": 42, "username": "my-user"}
}`

// testAccessTokenJSON is a project access token as the GitLab REST API returns it.
const testAccessTokenJSON = `{
  "id": 2001,
  "name": "deploy-token",
  "description": "Deploys the portal",
  "revoked": false,
  "created_at": "2025-02-01T09:00:00.000Z",
  "scopes": ["read_api"],
  "user_id": 3001,
  "last_used_at": null,
  "active": true,
  "expires_at": "2026-02-01",
  "access_level": 40,
  "resource_type": "project",
  "resource_id": 102
}`

// decodeObject decodes raw with encoding/json, as the client does, so numbers are float64 and JSON
// nulls are nil values.
func decodeObject(t *testing.T, raw string) map[string]any {
	t.Helper()

	var object map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &object))
	return object
}

// syncOne runs a sync of the projects and of dataType against an API holding testProjectJSON as its
// only project, with no pipelines, tokens or groups unless routes adds them, and returns the only
// data the sync emits for dataType.
func syncOne(t *testing.T, dataType string, routes map[string]any) source.Data {
	t.Helper()

	api := map[string]any{
		"/api/v4/projects":                   []map[string]any{testProject(t)},
		"/api/v4/projects/102/languages":     map[string]any{},
		"/api/v4/projects/102/access_tokens": []map[string]any{},
		"/api/v4/projects/102/pipelines":     []map[string]any{},
		"/api/v4/groups":                     []map[string]any{},
	}
	maps.Copy(api, routes)
	srv := httptest.NewServer(paginatedHandler(t, api))
	t.Cleanup(srv.Close)

	s := &Source{c: newTestGitLabClient(t, srv)}
	results := make(chan source.Data, 10)
	require.NoError(t, s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{projectResource: nil, dataType: nil}, results))
	close(results)

	var emitted []source.Data
	for data := range results {
		if data.Type == dataType {
			emitted = append(emitted, data)
		}
	}
	require.Len(t, emitted, 1)
	return emitted[0]
}

// syncPipeline runs a sync whose only pipeline is pipeline, read by its id 1001.
func syncPipeline(t *testing.T, pipeline map[string]any) source.Data {
	t.Helper()

	return syncOne(t, pipelineResource, map[string]any{
		"/api/v4/projects/102/pipelines":      []map[string]any{{"id": float64(1001)}},
		"/api/v4/projects/102/pipelines/1001": pipeline,
	})
}

// syncAccessToken runs a sync whose only access token is token, a token of the project.
func syncAccessToken(t *testing.T, token map[string]any) source.Data {
	t.Helper()

	return syncOne(t, accessTokenResource, map[string]any{
		"/api/v4/projects/102/access_tokens": []map[string]any{token},
	})
}

// testProject decodes testProjectJSON with encoding/json, as the client does, so numbers are
// float64 and JSON nulls are nil values.
func testProject(t *testing.T) map[string]any {
	t.Helper()

	var project map[string]any
	require.NoError(t, json.Unmarshal([]byte(testProjectJSON), &project))
	return project
}

// loadInternalMapper builds the mapper of the internal GitLab mapping called name the way the CLI
// does, from the mappings bundled in the binary, and checks that it maps resourceType.
func loadInternalMapper(t *testing.T, name, resourceType string) mapper.Mapper {
	t.Helper()

	configs, err := mappings.ForSource(internalMappingsSource)
	require.NoError(t, err)

	for _, mapping := range configs {
		if mapping.Name != name {
			continue
		}

		require.Equal(t, resourceType, mapping.Type)
		templates := mapping.Mappings
		m, err := mapper.New(templates.Identifier, templates.Metadata, templates.Spec, templates.Extra, mapper.WithCreateIf(mapping.CreateIf))
		require.NoError(t, err)
		return m
	}

	require.FailNow(t, "internal gitlab mapping not found", name)
	return nil
}

// TestProjectsMappingNullableFields renders the internal projects mapping over the values the
// sync and the webhooks emit, for the project fields GitLab can return as null or omit.
func TestProjectsMappingNullableFields(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, projectsMappingName, projectResource)

	testCases := map[string]struct {
		changes  map[string]any
		removed  []string
		expected map[string]any
	}{
		"values are kept as GitLab returns them": {
			expected: map[string]any{"creatorId": 42, "packagesEnabled": true, "defaultBranch": "main"},
		},
		"an explicit false packages_enabled wins over the registry access level": {
			changes:  map[string]any{"packages_enabled": false},
			expected: map[string]any{"creatorId": 42, "packagesEnabled": false, "defaultBranch": "main"},
		},
		"null values fall back, packages from an enabled registry access level": {
			changes:  map[string]any{"creator_id": nil, "packages_enabled": nil, "default_branch": nil},
			expected: map[string]any{"creatorId": 0, "packagesEnabled": true, "defaultBranch": ""},
		},
		"a null packages_enabled with a disabled registry access level": {
			changes:  map[string]any{"packages_enabled": nil, "package_registry_access_level": "disabled"},
			expected: map[string]any{"creatorId": 42, "packagesEnabled": false, "defaultBranch": "main"},
		},
		"a null packages_enabled with a null registry access level": {
			changes:  map[string]any{"packages_enabled": nil, "package_registry_access_level": nil},
			expected: map[string]any{"creatorId": 42, "packagesEnabled": false, "defaultBranch": "main"},
		},
		"missing keys fall back": {
			removed:  []string{"creator_id", "packages_enabled", "package_registry_access_level", "default_branch"},
			expected: map[string]any{"creatorId": 0, "packagesEnabled": false, "defaultBranch": ""},
		},
		"a branch name that reads as another YAML type stays a string": {
			changes:  map[string]any{"default_branch": "1.0"},
			expected: map[string]any{"creatorId": 42, "packagesEnabled": true, "defaultBranch": "1.0"},
		},
	}

	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			project := testProject(t)
			for key, value := range testCase.changes {
				project[key] = value
			}
			for _, key := range testCase.removed {
				delete(project, key)
			}

			output, _, err := m.ApplyTemplates(projectWrapper(project, map[string]any{}), mapper.ParentItemInfo{})
			require.NoError(t, err)

			for field, expected := range testCase.expected {
				require.Equal(t, expected, output.Spec[field], field)
			}
		})
	}
}

func TestProjectsMappingDescription(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, projectsMappingName, projectResource)

	t.Run("a description carrying yaml syntax stays one string", func(t *testing.T) {
		t.Parallel()

		for _, description := range yamlLikeTexts {
			t.Run(description, func(t *testing.T) {
				t.Parallel()

				project := testProject(t)
				project["description"] = description

				output, _, err := m.ApplyTemplates(projectWrapper(project, map[string]any{}), mapper.ParentItemInfo{})
				require.NoError(t, err)
				assert.Equal(t, description, output.Spec["description"])
			})
		}
	})

	t.Run("a null or missing description renders as an empty string", func(t *testing.T) {
		t.Parallel()

		withNull := testProject(t)
		withNull["description"] = nil
		for _, project := range []map[string]any{withNull, testProject(t)} {
			output, _, err := m.ApplyTemplates(projectWrapper(project, map[string]any{}), mapper.ParentItemInfo{})
			require.NoError(t, err)
			assert.IsType(t, "", output.Spec["description"])
			assert.Empty(t, output.Spec["description"])
		}
	})
}

func TestPipelinesMapping(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, pipelinesMappingName, pipelineResource)

	t.Run("a finished pipeline", func(t *testing.T) {
		t.Parallel()

		output, _, err := m.ApplyTemplates(syncPipeline(t, decodeObject(t, testPipelineJSON)).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"title": "1001"}, output.Metadata)
		for field, expected := range map[string]any{
			"created_at":  time.Date(2025, time.December, 2, 10, 31, 0, 0, time.UTC),
			"finished_at": time.Date(2025, time.December, 2, 10, 35, 0, 0, time.UTC),
			"ref":         "main",
			"sha":         "0123456789abcdef0123456789abcdef01234567",
			"source":      "push",
			"status":      "success",
		} {
			assert.Equal(t, expected, output.Spec[field], field)
		}
	})

	t.Run("missing fields render as empty strings", func(t *testing.T) {
		t.Parallel()

		fields := []string{"created_at", "finished_at", "ref", "sha", "source", "status"}
		pipeline := decodeObject(t, testPipelineJSON)
		for _, field := range fields {
			delete(pipeline, field)
		}

		output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		for _, field := range fields {
			assert.IsType(t, "", output.Spec[field], field)
			assert.Empty(t, output.Spec[field], field)
		}
	})

	t.Run("a running pipeline has an empty finish date", func(t *testing.T) {
		t.Parallel()

		pipeline := decodeObject(t, testPipelineJSON)
		pipeline["status"] = "running"
		pipeline["finished_at"] = nil

		output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, "running", output.Spec["status"])
		assert.IsType(t, "", output.Spec["finished_at"])
		assert.Empty(t, output.Spec["finished_at"])
	})

	t.Run("a ref or a sha that reads as another yaml type stays a string", func(t *testing.T) {
		t.Parallel()

		for _, value := range []string{"1.10", "2024-01-01", "true", "0123456789012345678901234567890123456789"} {
			t.Run(value, func(t *testing.T) {
				t.Parallel()

				pipeline := decodeObject(t, testPipelineJSON)
				pipeline["ref"] = value
				pipeline["sha"] = value

				output, _, err := m.ApplyTemplates(syncPipeline(t, pipeline).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				assert.Equal(t, value, output.Spec["ref"])
				assert.Equal(t, value, output.Spec["sha"])
			})
		}
	})
}

func TestAccessTokensMapping(t *testing.T) {
	t.Parallel()

	m := loadInternalMapper(t, accessTokensMappingName, accessTokenResource)

	t.Run("a project access token", func(t *testing.T) {
		t.Parallel()

		output, extras, err := m.ApplyTemplates(syncAccessToken(t, decodeObject(t, testAccessTokenJSON)).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Len(t, extras, 1)
		assert.Equal(t, map[string]any{"title": "deploy-token"}, output.Metadata)
		assert.Equal(t, "deploy-token", output.Spec["name"])
		assert.Equal(t, "Deploys the portal", output.Spec["description"])
		assert.Equal(t, "Acme Widgets / legacy-portal", output.Spec["resourceName"])
	})

	t.Run("a name and a description carrying yaml syntax stay one string", func(t *testing.T) {
		t.Parallel()

		for _, text := range yamlLikeTexts {
			t.Run(text, func(t *testing.T) {
				t.Parallel()

				token := decodeObject(t, testAccessTokenJSON)
				token["name"] = text
				token["description"] = text

				output, _, err := m.ApplyTemplates(syncAccessToken(t, token).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				assert.Equal(t, map[string]any{"title": text}, output.Metadata)
				assert.Equal(t, text, output.Spec["name"])
				assert.Equal(t, text, output.Spec["description"])
			})
		}
	})

	t.Run("a null or missing description renders as an empty string", func(t *testing.T) {
		t.Parallel()

		withNull := decodeObject(t, testAccessTokenJSON)
		withNull["description"] = nil
		missing := decodeObject(t, testAccessTokenJSON)
		delete(missing, "description")
		for _, token := range []map[string]any{withNull, missing} {
			output, _, err := m.ApplyTemplates(syncAccessToken(t, token).Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			assert.IsType(t, "", output.Spec["description"])
			assert.Empty(t, output.Spec["description"])
		}
	})
}
