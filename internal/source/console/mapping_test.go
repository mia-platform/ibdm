// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// consoleMappingsSource is the source the internal Console mappings are bundled for.
	consoleMappingsSource = "console"

	consoleURNPrefix   = "urn:mia-platform-catalog:console.mia-platform.eu:v1:"
	nexusDockerImage   = "urn:mia-platform-catalog:nexus.mia-platform.eu:v1:DockerImage:"
	relationshipPartOf = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
	relationshipDepend = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:dependency.mia-platform.eu"

	mappingProjectID = "65f0a0000000000000000001"
	mappingTeamEmail = "my-team@example.com"
)

// mappingProject is a project as the Console API returns it, with every field the projects
// mapping reads.
const mappingProject = `{
  "_id": "65f0a0000000000000000001",
  "projectId": "my-project",
  "name": "My Project",
  "tenantId": "my-tenant",
  "tenantName": "My Tenant",
  "defaultBranch": "main",
  "description": "The example project",
  "repository": {"providerId": "my-git-provider", "type": "gitlab"},
  "repositoryUrl": "https://git.example.com/my-tenant/my-project",
  "availableNamespaces": [{"value": "my-namespace"}],
  "configurationGitPath": "my-tenant/my-project-configuration",
  "containerRegistries": [{"hostname": "registry.example.com"}],
  "deploy": {"type": "gitlab-ci", "useMiaPrefixEnvs": true},
  "dockerImageNameSuggestion": {"type": "PROJECT_ID"},
  "enabledSecurityFeatures": {"seccompProfile": true},
  "enabledServices": {"api-gateway": true},
  "environments": [{"envId": "production", "label": "Production"}],
  "environmentsVariables": {"type": "gitlab"},
  "flavor": "application",
  "info": {"teamContact": "my-team@example.com"},
  "imagePullSecretNames": ["my-pull-secret"],
  "links": {"documentation": "https://docs.example.com"},
  "logicalScopeLayers": [{"name": "Area", "order": 0}],
  "originalTemplate": {"id": "my-template"},
  "pipelines": {"type": "gitlab-ci"},
  "projectNamespaceVariable": "MY_NAMESPACE",
  "lastUpdate": "2026-09-20T10:00:00Z"
}`

// minimalMappingProject is a project with only the fields the projects mapping reads without a
// default, and no team contact.
const minimalMappingProject = `{
  "_id": "65f0a0000000000000000002",
  "projectId": "my-other-project",
  "name": "My Other Project",
  "tenantId": "my-tenant",
  "repository": {"type": "gitlab"},
  "configurationGitPath": "my-tenant/my-other-project-configuration",
  "environments": []
}`

// consoleHash returns the hexadecimal SHA-256 of value, as the sha256sum template function does.
func consoleHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// consoleURN returns the Catalog URN of the Console item of kind with identifier.
func consoleURN(kind, identifier string) string {
	return consoleURNPrefix + kind + ":" + identifier
}

// consoleRelationship returns the relationship a mapping must render between the source and
// target URNs.
func consoleRelationship(sourceRef, relationshipType, targetRef string) mapper.ExtraMappedData {
	return mapper.ExtraMappedData{
		APIVersion: mappings.RelationshipsAPIVersion,
		ItemFamily: mappings.RelationshipsItemFamily,
		Identifier: consoleHash(sourceRef + "-" + relationshipType + "-" + targetRef),
		Spec:       map[string]any{"sourceRef": sourceRef, "targetRef": targetRef, "typeRef": relationshipType},
	}
}

// teamOwner is the owner the mappings derive from the team contact of a project.
func teamOwner() map[string]any {
	return map[string]any{"type": "email", "ref": mappingTeamEmail}
}

// loadConsoleMapper builds the mapper of the internal Console mapping called name the way the CLI
// does, from the mappings bundled in the binary, and checks that it maps dataType.
func loadConsoleMapper(t *testing.T, name, dataType string) (mapper.Mapper, *config.MappingConfig) {
	t.Helper()

	configs, err := mappings.ForSource(consoleMappingsSource)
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

	require.FailNow(t, "internal console mapping not found", name)
	return nil, nil
}

// decodeConsoleObject decodes a Console API object as the client does, so that numbers are float64.
func decodeConsoleObject(t *testing.T, raw string) map[string]any {
	t.Helper()

	var object map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &object))
	return object
}

// assertConsoleDelete checks that a delete of values renders identifier and deletes the cascading
// relationships among expected, and only them.
func assertConsoleDelete(t *testing.T, m mapper.Mapper, values map[string]any, identifier string, cascading []mapper.ExtraMappedData) {
	t.Helper()

	deleteIdentifier, deleteExtras, err := m.ApplyIdentifierTemplate(values)
	require.NoError(t, err)
	require.Equal(t, identifier, deleteIdentifier)

	expected := make([]mapper.ExtraMappedData, 0, len(cascading))
	for _, extra := range cascading {
		expected = append(expected, mapper.ExtraMappedData{APIVersion: extra.APIVersion, ItemFamily: extra.ItemFamily, Identifier: extra.Identifier})
	}
	require.ElementsMatch(t, expected, deleteExtras)
}

// projectSpec returns the spec the projects mapping renders out of mappingProject, without
// lastUpdate.
func projectSpec() map[string]any {
	return map[string]any{
		"projectUniqueId":           mappingProjectID,
		"projectId":                 "my-project",
		"tenantId":                  "my-tenant",
		"tenantName":                "My Tenant",
		"name":                      "My Project",
		"repository":                map[string]any{"providerId": "my-git-provider", "type": "gitlab"},
		"repositoryUrl":             "https://git.example.com/my-tenant/my-project",
		"availableNamespaces":       []any{map[string]any{"value": "my-namespace"}},
		"configurationGitPath":      "my-tenant/my-project-configuration",
		"containerRegistries":       []any{map[string]any{"hostname": "registry.example.com"}},
		"defaultBranch":             "main",
		"deploy":                    map[string]any{"type": "gitlab-ci", "useMiaPrefixEnvs": true},
		"description":               "The example project",
		"dockerImageNameSuggestion": map[string]any{"type": "PROJECT_ID"},
		"enabledSecurityFeatures":   map[string]any{"seccompProfile": true},
		"enabledServices":           map[string]any{"api-gateway": true},
		"environments":              []any{map[string]any{"envId": "production", "label": "Production"}},
		"environmentsVariables":     map[string]any{"type": "gitlab"},
		"flavor":                    "application",
		"info":                      map[string]any{"teamContact": mappingTeamEmail},
		"imagePullSecretNames":      []any{"my-pull-secret"},
		"links":                     map[string]any{"documentation": "https://docs.example.com"},
		"logicalScopeLayers":        []any{map[string]any{"name": "Area", "order": 0}},
		"originalTemplate":          map[string]any{"id": "my-template"},
		"pipelines":                 map[string]any{"type": "gitlab-ci"},
		"projectNamespaceVariable":  "MY_NAMESPACE",
	}
}

// withoutLastUpdate returns spec without lastUpdate and the lastUpdate it held.
func withoutLastUpdate(spec map[string]any) (map[string]any, any) {
	trimmed := maps.Clone(spec)
	lastUpdate := trimmed["lastUpdate"]
	delete(trimmed, "lastUpdate")
	return trimmed, lastUpdate
}

func TestProjectsMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadConsoleMapper(t, "projects", projectResource)
	require.Equal(t, "console.mia-platform.eu/v1", mapping.APIVersion)
	require.Equal(t, "projects", mapping.ItemFamily)

	t.Run("project with every field", func(t *testing.T) {
		t.Parallel()

		values := createProjectData(decodeConsoleObject(t, mappingProject), testTime, source.DataOperationUpsert).Values
		output, extras, err := m.ApplyTemplates(values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		require.Empty(t, extras)
		require.Equal(t, mappingProjectID, output.Identifier)
		require.Equal(t, map[string]any{"title": "My Project", "owner": teamOwner()}, output.Metadata)

		spec, lastUpdate := withoutLastUpdate(output.Spec)
		require.Equal(t, projectSpec(), spec)
		require.Equal(t, time.Date(2026, time.September, 20, 10, 0, 0, 0, time.UTC), lastUpdate)
	})

	t.Run("project with only the fields without a default", func(t *testing.T) {
		t.Parallel()

		values := createProjectData(decodeConsoleObject(t, minimalMappingProject), testTime, source.DataOperationUpsert).Values
		output, _, err := m.ApplyTemplates(values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		require.Equal(t, "65f0a0000000000000000002", output.Identifier)
		require.Equal(t, map[string]any{"title": "My Other Project", "owner": nil}, output.Metadata)

		spec, lastUpdate := withoutLastUpdate(output.Spec)
		require.Equal(t, map[string]any{
			"projectUniqueId":           "65f0a0000000000000000002",
			"projectId":                 "my-other-project",
			"tenantId":                  "my-tenant",
			"tenantName":                "",
			"name":                      "My Other Project",
			"repository":                map[string]any{"type": "gitlab"},
			"repositoryUrl":             "",
			"availableNamespaces":       []any{},
			"configurationGitPath":      "my-tenant/my-other-project-configuration",
			"containerRegistries":       []any{},
			"defaultBranch":             "",
			"deploy":                    map[string]any{},
			"description":               "",
			"dockerImageNameSuggestion": map[string]any{},
			"enabledSecurityFeatures":   map[string]any{},
			"enabledServices":           map[string]any{},
			"environments":              []any{},
			"environmentsVariables":     map[string]any{},
			"flavor":                    "",
			"info":                      map[string]any{},
			"imagePullSecretNames":      []any{},
			"links":                     map[string]any{},
			"logicalScopeLayers":        []any{},
			"originalTemplate":          map[string]any{},
			"pipelines":                 map[string]any{},
			"projectNamespaceVariable":  "",
		}, spec)
		// without lastUpdate the mapping stamps the time of the rendering
		require.IsType(t, time.Time{}, lastUpdate)
	})

	t.Run("a name carrying yaml syntax stays one string, in the title too", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"Payments: core", "[legacy] portal", "Portal # old", "true", "1.10"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				project := decodeConsoleObject(t, mappingProject)
				project["name"] = name
				output, _, err := m.ApplyTemplates(createProjectData(project, testTime, source.DataOperationUpsert).Values, mapper.ParentItemInfo{})
				require.NoError(t, err)
				require.Equal(t, mappingProjectID, output.Identifier)
				require.Equal(t, map[string]any{"title": name, "owner": teamOwner()}, output.Metadata)
				require.Equal(t, name, output.Spec["name"])
			})
		}
	})
}

// projectEvent runs a Console project event through the webhook event handler and returns the
// data it emits.
func projectEvent(t *testing.T, eventName string) source.Data {
	t.Helper()

	body := `{"eventName": "` + eventName + `", "eventTimestamp": 1790000000000, "payload": {"project": ` + mappingProject + `}}`
	var ev event
	require.NoError(t, json.Unmarshal([]byte(body), &ev))

	results := make(chan source.Data, 1)
	src := &Source{}
	require.NoError(t, src.handleEvent(t.Context(), ev, map[string]source.MappingExtras{projectResource: nil}, results))
	require.Len(t, results, 1)
	return <-results
}

func TestProjectsMappingWebhook(t *testing.T) {
	t.Parallel()

	m, _ := loadConsoleMapper(t, "projects", projectResource)

	t.Run("a created project renders as the synced one", func(t *testing.T) {
		t.Parallel()

		data := projectEvent(t, "project_created")
		require.Equal(t, source.DataOperationUpsert, data.Operation)

		output, _, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		require.Equal(t, mappingProjectID, output.Identifier)
		require.Equal(t, map[string]any{"title": "My Project", "owner": teamOwner()}, output.Metadata)
		spec, _ := withoutLastUpdate(output.Spec)
		require.Equal(t, projectSpec(), spec)
	})

	t.Run("a deleted project deletes the same item", func(t *testing.T) {
		t.Parallel()

		data := projectEvent(t, "project_deleted")
		require.Equal(t, source.DataOperationDelete, data.Operation)
		assertConsoleDelete(t, m, data.Values, mappingProjectID, nil)
	})
}

// mappingCluster is a cluster as the Console API returns it, linked to two projects.
const mappingCluster = `{
  "clusterId": "my-cluster",
  "tenantId": "my-tenant",
  "vendor": "azure",
  "distribution": "aks",
  "connection": {"url": "https://my-cluster.example.com:443"},
  "runtimeInfo": {"version": "1.31", "nodes": 3},
  "linkedProjects": [
    {"_id": "65f0a0000000000000000001", "projectId": "my-project"},
    {"_id": "65f0a0000000000000000002", "projectId": "my-other-project"}
  ]
}`

// clusterItems returns the cluster and cluster-project relationship data the sync emits for the
// Console cluster raw.
func clusterItems(t *testing.T, raw string) []source.Data {
	t.Helper()

	results := make(chan source.Data, 10)
	wanted := syncSelection{clusters: true, clusterRelationships: true}
	require.NoError(t, sendClusterItems(t.Context(), wanted, decodeConsoleObject(t, raw), results))
	close(results)

	var items []source.Data
	for data := range results {
		items = append(items, data)
	}
	return items
}

func TestClustersMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadConsoleMapper(t, "clusters", clusterResource)
	require.Equal(t, "clusters", mapping.ItemFamily)

	testCases := map[string]struct {
		raw        string
		identifier string
		spec       map[string]any
	}{
		"cluster with every field": {
			raw:        mappingCluster,
			identifier: consoleHash("my-cluster.example.com:443"),
			spec: map[string]any{
				"clusterId":    "my-cluster",
				"tenantId":     "my-tenant",
				"vendor":       "azure",
				"distribution": "aks",
				"connection":   map[string]any{"url": "https://my-cluster.example.com:443"},
				"runtimeInfo":  map[string]any{"version": "1.31", "nodes": 3},
				"url":          "my-cluster.example.com:443",
			},
		},
		"cluster with only the connection": {
			raw:        `{"clusterId": "my-bare-cluster", "tenantId": "my-tenant", "connection": {"url": "https://my-bare-cluster.example.com"}}`,
			identifier: consoleHash("my-bare-cluster.example.com"),
			spec: map[string]any{
				"clusterId":    "my-bare-cluster",
				"tenantId":     "my-tenant",
				"vendor":       "",
				"distribution": "",
				"connection":   map[string]any{"url": "https://my-bare-cluster.example.com"},
				"runtimeInfo":  map[string]any{},
				"url":          "my-bare-cluster.example.com",
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			items := clusterItems(t, test.raw)
			require.NotEmpty(t, items)
			require.Equal(t, clusterResource, items[0].Type)

			output, extras, err := m.ApplyTemplates(items[0].Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Empty(t, extras)
			require.Equal(t, test.identifier, output.Identifier)
			require.Equal(t, map[string]any{"title": test.spec["clusterId"]}, output.Metadata)
			require.Equal(t, test.spec, output.Spec)
		})
	}
}

func TestClusterProjectRelationshipsMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadConsoleMapper(t, "cluster-project-relationships", clusterProjectRelationshipResource)
	require.Equal(t, mappings.RelationshipsAPIVersion, mapping.APIVersion)
	require.Equal(t, mappings.RelationshipsItemFamily, mapping.ItemFamily)

	items := clusterItems(t, mappingCluster)
	require.Len(t, items, 3)

	clusterRef := consoleURN("Cluster", consoleHash("my-cluster.example.com:443"))
	for i, projectID := range []string{mappingProjectID, "65f0a0000000000000000002"} {
		data := items[i+1]
		require.Equal(t, clusterProjectRelationshipResource, data.Type)

		output, extras, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		require.Empty(t, extras)

		expected := consoleRelationship(consoleURN("Project", projectID), relationshipPartOf, clusterRef)
		require.Equal(t, expected.Identifier, output.Identifier)
		require.Empty(t, output.Metadata)
		require.Equal(t, expected.Spec, output.Spec)
	}
}
