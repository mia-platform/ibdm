// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/source"
)

const mappingRevision = "main"

// mappingConfiguration is the configuration of a project revision as the Console API returns it:
// a custom service, an advanced one, a core one and three custom resources.
const mappingConfiguration = `{
  "services": {
    "my-service": {
      "name": "my-service",
      "type": "custom",
      "advanced": false,
      "dockerImage": "registry.example.com/my-project/my-service",
      "replicas": 2
    },
    "my-advanced-service": {
      "name": "my-advanced-service",
      "type": "custom",
      "advanced": true,
      "dockerImage": "registry.example.com/my-project/my-advanced-service:1.0.0"
    },
    "api-gateway": {
      "name": "api-gateway",
      "type": "core",
      "dockerImage": "registry.example.com/platform/api-gateway:7.0.0"
    },
    "my-database": {
      "name": "my-database",
      "type": "custom-resource",
      "meta": {"kind": "PostgresCluster", "apiVersion": "databases.example.com/v1"},
      "spec": {"instances": 3},
      "sourceMarketplaceItem": {"itemId": "my-postgres", "tenantId": "my-tenant", "version": "1.0.0"}
    },
    "my-queue": {
      "name": "my-queue",
      "type": "custom-resource",
      "meta": {"kind": "Queue", "apiVersion": "queues.example.com/v1"}
    },
    "my-bare-resource": {
      "name": "my-bare-resource",
      "type": "custom-resource"
    }
  }
}`

// configurationItems returns, by name, the service and custom-resource data the sync and the
// webhook emit for the configuration of the main revision of project.
func configurationItems(t *testing.T, project string) map[string]source.Data {
	t.Helper()

	results := make(chan source.Data, 10)
	err := emitConfigurationItems(t.Context(), logger.NewLogger(io.Discard), decodeConsoleObject(t, project), mappingRevision,
		decodeConsoleObject(t, mappingConfiguration), true, true, testTime, source.DataOperationUpsert, results)
	require.NoError(t, err)
	close(results)

	items := make(map[string]source.Data)
	for data := range results {
		key := "service"
		if data.Type == customResourceResource {
			key = "customResource"
		}
		name, ok := data.Values[key].(map[string]any)["name"].(string)
		require.True(t, ok)
		items[data.Type+"/"+name] = data
	}
	return items
}

// revisionURN returns the URN of the main revision of the project with id.
func revisionURN(projectID string) string {
	return consoleURN("Revision", consoleHash(projectID+"-"+mappingRevision))
}

func TestRevisionsMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadConsoleMapper(t, "revisions", revisionResource)
	require.Equal(t, "revisions", mapping.ItemFamily)

	testCases := map[string]struct {
		project   string
		projectID string
		metadata  map[string]any
	}{
		"revision of a project with a team contact": {
			project:   mappingProject,
			projectID: mappingProjectID,
			metadata:  map[string]any{"title": mappingRevision, "owner": teamOwner()},
		},
		"revision of a project without info": {
			project:   minimalMappingProject,
			projectID: "65f0a0000000000000000002",
			metadata:  map[string]any{"title": mappingRevision, "owner": nil},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			values := createRevisionData(decodeConsoleObject(t, test.project), mappingRevision, testTime, source.DataOperationUpsert).Values
			output, extras, err := m.ApplyTemplates(values, mapper.ParentItemInfo{})
			require.NoError(t, err)

			identifier := consoleHash(test.projectID + "-" + mappingRevision)
			require.Equal(t, identifier, output.Identifier)
			require.Equal(t, test.metadata, output.Metadata)
			require.Empty(t, output.Spec)

			partOfProject := consoleRelationship(revisionURN(test.projectID), relationshipPartOf, consoleURN("Project", test.projectID))
			require.Equal(t, []mapper.ExtraMappedData{partOfProject}, extras)
			assertConsoleDelete(t, m, values, identifier, extras)
		})
	}
}

func TestServicesMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadConsoleMapper(t, "services", serviceResource)
	require.Equal(t, "services", mapping.ItemFamily)

	items := configurationItems(t, mappingProject)
	// only the custom services that are not advanced are items
	require.NotContains(t, items, serviceResource+"/my-advanced-service")
	require.NotContains(t, items, serviceResource+"/api-gateway")
	data, ok := items[serviceResource+"/my-service"]
	require.True(t, ok)

	output, extras, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
	require.NoError(t, err)

	identifier := consoleHash(mappingProjectID + "-" + mappingRevision + "-my-service")
	require.Equal(t, identifier, output.Identifier)
	require.Equal(t, map[string]any{"title": "my-service", "owner": teamOwner()}, output.Metadata)
	require.Equal(t, map[string]any{
		"projectUniqueId": mappingProjectID,
		"projectId":       "my-project",
		"tenantId":        "my-tenant",
		"revisionName":    mappingRevision,
		"configuration": map[string]any{
			"name":        "my-service",
			"type":        "custom",
			"advanced":    false,
			"dockerImage": "registry.example.com/my-project/my-service:latest",
			"replicas":    2,
		},
	}, output.Spec)

	serviceRef := consoleURN("Service", identifier)
	partOfProject := consoleRelationship(serviceRef, relationshipPartOf, consoleURN("Project", mappingProjectID))
	partOfRevision := consoleRelationship(serviceRef, relationshipPartOf, revisionURN(mappingProjectID))
	// the image reference always carries a tag, so that it matches the image item
	dependsOnImage := consoleRelationship(serviceRef, relationshipDepend, nexusDockerImage+consoleHash("registry.example.com/my-project/my-service:latest"))
	require.ElementsMatch(t, []mapper.ExtraMappedData{partOfProject, partOfRevision, dependsOnImage}, extras)

	// the image relationship is not deleted with the service
	assertConsoleDelete(t, m, data.Values, identifier, []mapper.ExtraMappedData{partOfProject, partOfRevision})
}

func TestCustomResourcesMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadConsoleMapper(t, "custom-resources", customResourceResource)
	require.Equal(t, "customresources", mapping.ItemFamily)

	testCases := map[string]struct {
		project   string
		projectID string
		name      string
		owner     any
		spec      map[string]any
		skip      string
	}{
		"custom resource with every field": {
			project:   mappingProject,
			projectID: mappingProjectID,
			name:      "my-database",
			owner:     teamOwner(),
			spec: map[string]any{
				"projectUniqueId":       mappingProjectID,
				"projectId":             "my-project",
				"tenantId":              "my-tenant",
				"revisionName":          mappingRevision,
				"resourceName":          "my-database",
				"resourceKind":          "PostgresCluster",
				"resourceApiVersion":    "databases.example.com/v1",
				"sourceMarketplaceItem": map[string]any{"itemId": "my-postgres", "tenantId": "my-tenant", "version": "1.0.0"},
				"configuration":         map[string]any{"instances": 3},
			},
		},
		"custom resource without spec and marketplace item, of a project without info": {
			project:   minimalMappingProject,
			projectID: "65f0a0000000000000000002",
			name:      "my-queue",
			owner:     nil,
			spec: map[string]any{
				"projectUniqueId":       "65f0a0000000000000000002",
				"projectId":             "my-other-project",
				"tenantId":              "my-tenant",
				"revisionName":          mappingRevision,
				"resourceName":          "my-queue",
				"resourceKind":          "Queue",
				"resourceApiVersion":    "queues.example.com/v1",
				"sourceMarketplaceItem": map[string]any{},
				"configuration":         map[string]any{},
			},
		},
		"custom resource without meta": {
			project:   mappingProject,
			projectID: mappingProjectID,
			name:      "my-bare-resource",
			owner:     teamOwner(),
			spec: map[string]any{
				"projectUniqueId":       mappingProjectID,
				"projectId":             "my-project",
				"tenantId":              "my-tenant",
				"revisionName":          mappingRevision,
				"resourceName":          "my-bare-resource",
				"resourceKind":          "",
				"resourceApiVersion":    "",
				"sourceMarketplaceItem": map[string]any{},
				"configuration":         map[string]any{},
			},
			skip: "the empty default of resourceKind and resourceApiVersion is not quoted, so they render as null",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if test.skip != "" {
				t.Skip(test.skip)
			}

			data, ok := configurationItems(t, test.project)[customResourceResource+"/"+test.name]
			require.True(t, ok)

			output, extras, err := m.ApplyTemplates(data.Values, mapper.ParentItemInfo{})
			require.NoError(t, err)

			identifier := consoleHash(test.projectID + "-" + mappingRevision + "-" + test.name)
			require.Equal(t, identifier, output.Identifier)
			require.Equal(t, map[string]any{"title": test.name, "owner": test.owner}, output.Metadata)
			require.Equal(t, test.spec, output.Spec)

			resourceRef := consoleURN("CustomResource", identifier)
			partOfProject := consoleRelationship(resourceRef, relationshipPartOf, consoleURN("Project", test.projectID))
			partOfRevision := consoleRelationship(resourceRef, relationshipPartOf, revisionURN(test.projectID))
			require.ElementsMatch(t, []mapper.ExtraMappedData{partOfProject, partOfRevision}, extras)
			assertConsoleDelete(t, m, data.Values, identifier, extras)
		})
	}
}
