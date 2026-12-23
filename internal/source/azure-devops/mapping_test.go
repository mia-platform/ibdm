// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// internalMappingsSource is the source the internal Azure DevOps mappings are bundled for.
	internalMappingsSource = "azure-devops"
	// gitRepositoriesMappingName is the name of the internal git repositories mapping.
	gitRepositoriesMappingName = "gitrepositories"
	// teamsMappingName is the name of the internal teams mapping.
	teamsMappingName = "teams"

	// testProjectID and testRepositoryID identify the fixture repository.
	testProjectID    = "019f1cb8-0000-7000-8000-000000000001"
	testRepositoryID = "019f1cb8-0000-7000-8000-000000000002"
	// testTeamURL is the API address of the fixture team.
	testTeamURL = "https://dev.example.com/my-org/_apis/projects/019f1cb8-0000-7000-8000-000000000001/teams/019f1cb8-0000-7000-8000-000000000003"
)

// testRepositoryJSON is a git repository as the Azure DevOps REST API returns it, in the listing
// of the repositories and in the git.repo.created and git.repo.renamed webhook events.
const testRepositoryJSON = `{
  "id": "019f1cb8-0000-7000-8000-000000000002",
  "name": "my-service",
  "url": "https://dev.example.com/my-org/_apis/git/repositories/019f1cb8-0000-7000-8000-000000000002",
  "project": {
    "id": "019f1cb8-0000-7000-8000-000000000001",
    "name": "my-project",
    "url": "https://dev.example.com/my-org/_apis/projects/019f1cb8-0000-7000-8000-000000000001",
    "state": "wellFormed",
    "revision": 11,
    "visibility": "private",
    "lastUpdateTime": "2025-12-01T08:00:00.000Z"
  },
  "defaultBranch": "refs/heads/main",
  "size": 102400,
  "remoteUrl": "https://my-org@dev.example.com/my-org/my-project/_git/my-service",
  "sshUrl": "git@ssh.dev.example.com:v3/my-org/my-project/my-service",
  "webUrl": "https://dev.example.com/my-org/my-project/_git/my-service",
  "isDisabled": false,
  "isInMaintenance": false
}`

// testRepositoryDeletedResourceJSON is the resource of a git.repo.deleted webhook event: the
// repository object is gone, its id is in repositoryId.
const testRepositoryDeletedResourceJSON = `{
  "project": {
    "id": "019f1cb8-0000-7000-8000-000000000001",
    "name": "my-project",
    "url": "https://dev.example.com/my-org/_apis/projects/019f1cb8-0000-7000-8000-000000000001"
  },
  "repositoryId": "019f1cb8-0000-7000-8000-000000000002",
  "repositoryName": "my-service",
  "isHardDelete": false,
  "utcTimestamp": "2025-12-03T09:00:00.000Z"
}`

// testTeamJSON is a team as the Azure DevOps REST API returns it.
const testTeamJSON = `{
  "id": "019f1cb8-0000-7000-8000-000000000003",
  "name": "my-team",
  "url": "https://dev.example.com/my-org/_apis/projects/019f1cb8-0000-7000-8000-000000000001/teams/019f1cb8-0000-7000-8000-000000000003",
  "description": "The team of my-project",
  "identityUrl": "https://identity.example.com/my-org/_apis/Identities/019f1cb8-0000-7000-8000-000000000004",
  "projectName": "my-project",
  "projectId": "019f1cb8-0000-7000-8000-000000000001"
}`

// decodeObject decodes raw with encoding/json, as the client and the webhook do, so numbers are
// float64 and JSON nulls are nil values.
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

// loadInternalMapper builds the mapper of the internal Azure DevOps mapping called name the way
// the CLI does, from the mappings bundled in the binary, and checks that it maps dataType. It
// returns the mapping too, whose extra the webhook reads.
func loadInternalMapper(t *testing.T, name, dataType string) (mapper.Mapper, *config.MappingConfig) {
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
		return m, mapping
	}

	require.FailNow(t, "internal azure devops mapping not found", name)
	return nil, nil
}

// syncOne runs a sync of dataType against an API listing item as its only item, and returns the
// only data the sync emits.
func syncOne(t *testing.T, dataType string, item map[string]any) source.Data {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"count": 1, "value": []map[string]any{item}}))
	}))
	t.Cleanup(server.Close)

	c, err := newClient(server.URL, "test-token", 5*time.Second)
	require.NoError(t, err)

	results := make(chan source.Data, 10)
	errs := syncResources(t.Context(), logger.NewLogger(&bytes.Buffer{}), c, map[string]source.MappingExtras{dataType: {}}, results)
	require.Empty(t, errs)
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

// dispatchOne dispatches a webhook event of eventType carrying resource to the built-in mapping,
// subscribed with the event names it declares, and returns the only data the event emits.
func dispatchOne(t *testing.T, mapping *config.MappingConfig, eventType string, resource map[string]any) source.Data {
	t.Helper()

	body, err := json.Marshal(map[string]any{"eventType": eventType, "resource": resource})
	require.NoError(t, err)

	typesToStream := map[string]source.MappingExtras{mapping.Type: {mapping.Name: mapping.Extra}}
	results := make(chan source.Data, 10)
	dispatchWebhookEvent(t.Context(), logger.NewLogger(&bytes.Buffer{}), body, typesToStream, results)
	close(results)

	var emitted []source.Data
	for data := range results {
		emitted = append(emitted, data)
	}
	require.Len(t, emitted, 1, "the mapping subscribes to %s", eventType)
	return emitted[0]
}

func TestGitRepositoriesMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadInternalMapper(t, gitRepositoriesMappingName, gitRepositoryType)
	expected := mapper.MappedData{
		Identifier: sha256Hex(testProjectID + "-" + testRepositoryID),
		Metadata:   map[string]any{"title": "my-service"},
		Spec: map[string]any{
			"name":          "my-service",
			"defaultBranch": "refs/heads/main",
			"isDisabled":    false,
			"isAFork":       false,
			"isArchived":    false,
			"sshGitUrl":     "git@ssh.dev.example.com:v3/my-org/my-project/my-service",
			"httpGitUrl":    "https://my-org@dev.example.com/my-org/my-project/_git/my-service",
		},
	}

	t.Run("a synced repository", func(t *testing.T) {
		t.Parallel()

		output, extras, err := m.ApplyTemplates(syncOne(t, gitRepositoryType, decodeObject(t, testRepositoryJSON)).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Empty(t, extras)
		assert.Equal(t, expected, output)
	})

	for _, eventType := range []string{"git.repo.created", "git.repo.renamed"} {
		t.Run("a "+eventType+" event renders the synced item", func(t *testing.T) {
			t.Parallel()

			data := dispatchOne(t, mapping, eventType, map[string]any{"repository": decodeObject(t, testRepositoryJSON)})
			require.Equal(t, source.DataOperationUpsert, data.Operation)

			output, _, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			assert.Equal(t, expected, output)
		})
	}

	t.Run("a git.repo.deleted event carrying the repository deletes the synced item", func(t *testing.T) {
		t.Parallel()

		data := dispatchOne(t, mapping, "git.repo.deleted", map[string]any{"repository": decodeObject(t, testRepositoryJSON)})
		require.Equal(t, source.DataOperationDelete, data.Operation)

		identifier, extras, err := m.ApplyIdentifierTemplate(data.Values)
		require.NoError(t, err)
		assert.Equal(t, expected.Identifier, identifier)
		assert.Empty(t, extras)
	})

	t.Run("a git.repo.deleted event deletes the synced item", func(t *testing.T) {
		t.Parallel()

		data := dispatchOne(t, mapping, "git.repo.deleted", decodeObject(t, testRepositoryDeletedResourceJSON))
		require.Equal(t, source.DataOperationDelete, data.Operation)

		identifier, extras, err := m.ApplyIdentifierTemplate(data.Values)
		require.NoError(t, err)
		assert.Equal(t, expected.Identifier, identifier)
		assert.Empty(t, extras)
	})

	t.Run("optional fields missing fall back", func(t *testing.T) {
		t.Parallel()

		// an empty repository has no default branch, and the flags are left out when false
		repository := decodeObject(t, testRepositoryJSON)
		delete(repository, "defaultBranch")
		delete(repository, "isFork")
		delete(repository, "isInMaintenance")

		output, _, err := m.ApplyTemplates(syncOne(t, gitRepositoryType, repository).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, expected.Identifier, output.Identifier)
		assert.Empty(t, output.Spec["defaultBranch"])
		assert.Equal(t, false, output.Spec["isAFork"])
		assert.Equal(t, false, output.Spec["isArchived"])
	})

	t.Run("a fork in maintenance", func(t *testing.T) {
		t.Parallel()

		repository := decodeObject(t, testRepositoryJSON)
		repository["isFork"] = true
		repository["isInMaintenance"] = true
		repository["isDisabled"] = true

		output, _, err := m.ApplyTemplates(syncOne(t, gitRepositoryType, repository).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, true, output.Spec["isAFork"])
		assert.Equal(t, true, output.Spec["isArchived"])
		assert.Equal(t, true, output.Spec["isDisabled"])
	})
}

func TestTeamsMapping(t *testing.T) {
	t.Parallel()

	m, _ := loadInternalMapper(t, teamsMappingName, teamType)

	t.Run("a synced team", func(t *testing.T) {
		t.Parallel()

		output, extras, err := m.ApplyTemplates(syncOne(t, teamType, decodeObject(t, testTeamJSON)).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Empty(t, extras)
		assert.Equal(t, mapper.MappedData{
			Identifier: sha256Hex(testTeamURL),
			Metadata:   map[string]any{"title": "my-team"},
			Spec: map[string]any{
				"name":        "my-team",
				"projectName": "my-project",
				"description": "The team of my-project",
			},
		}, output)
	})

	t.Run("a team without description", func(t *testing.T) {
		t.Parallel()

		team := decodeObject(t, testTeamJSON)
		delete(team, "description")

		output, _, err := m.ApplyTemplates(syncOne(t, teamType, team).Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		assert.Equal(t, sha256Hex(testTeamURL), output.Identifier)
		assert.Empty(t, output.Spec["description"])
	})

	t.Run("a team and a project name carrying yaml syntax stay one string", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"Payments: core", "[legacy] team", "Team # old", "true", "1.10"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				team := decodeObject(t, testTeamJSON)
				team["name"] = name
				team["projectName"] = name

				output, _, err := m.ApplyTemplates(syncOne(t, teamType, team).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				assert.Equal(t, sha256Hex(testTeamURL), output.Identifier)
				assert.Equal(t, map[string]any{"title": name}, output.Metadata)
				assert.Equal(t, name, output.Spec["name"])
				assert.Equal(t, name, output.Spec["projectName"])
			})
		}
	})
}
