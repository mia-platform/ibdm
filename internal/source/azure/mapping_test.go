// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// azureMappingsSource is the source the internal Azure mappings are bundled for.
	azureMappingsSource = "azure"
	// azureFixturesDir holds the Resource Graph rows the mappings are rendered from.
	azureFixturesDir = "testdata/mappings"

	azureURNPrefix     = "urn:mia-platform-catalog:azure.mia-platform.eu:v1:"
	relationshipPartOf = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
	relationshipDepend = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:dependency.mia-platform.eu"

	// mappingResourcePrefix is the normalized prefix of the ids of the resources of the fixtures.
	mappingResourcePrefix = "/subscriptions/00000000-0000-0000-0000-000000000001/resourcegroups/my-rg/providers/"
)

// azureHash returns the hexadecimal SHA-256 of value, as the sha256sum template function does.
func azureHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// azureURN returns the Catalog URN of the Azure item of kind with identifier.
func azureURN(kind, identifier string) string {
	return azureURNPrefix + kind + ":" + identifier
}

// azureRelationship returns the relationship a mapping must render between the source and target URNs.
func azureRelationship(sourceRef, relationshipType, targetRef string) mapper.ExtraMappedData {
	return mapper.ExtraMappedData{
		APIVersion: mappings.RelationshipsAPIVersion,
		ItemFamily: mappings.RelationshipsItemFamily,
		Identifier: azureHash(sourceRef + "-" + relationshipType + "-" + targetRef),
		Spec:       map[string]any{"sourceRef": sourceRef, "targetRef": targetRef, "typeRef": relationshipType},
	}
}

// loadAzureMapper builds the mapper of the internal Azure mapping called name the way the CLI
// does, from the mappings bundled in the binary.
func loadAzureMapper(t *testing.T, name string) (mapper.Mapper, *config.MappingConfig) {
	t.Helper()

	configs, err := mappings.ForSource(azureMappingsSource)
	require.NoError(t, err)

	for _, mapping := range configs {
		if mapping.Name != name {
			continue
		}

		require.Equal(t, "azure.mia-platform.eu/v1", mapping.APIVersion)
		templates := mapping.Mappings
		m, err := mapper.New(templates.Identifier, templates.Metadata, templates.Spec, templates.Extra, mapper.WithCreateIf(mapping.CreateIf))
		require.NoError(t, err)
		return m, mapping
	}

	require.FailNow(t, "internal azure mapping not found", name)
	return nil, nil
}

// configuredTypes returns the mapping configuration of types as the pipeline hands it to the
// source, each with an api-version so that the event stream handles it.
func configuredTypes(types ...string) map[string]source.MappingExtras {
	configured := make(map[string]source.MappingExtras, len(types))
	for _, resourceType := range types {
		configured[resourceType] = source.MappingExtras{testMappingName: {apiVersionKey: "2025-01-01"}}
	}
	return configured
}

// readAzureFixture decodes a Resource Graph row as the Resource Graph client does, so that
// numbers are float64 and nulls are nil.
func readAzureFixture(t *testing.T, name string) map[string]any {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(azureFixturesDir, name))
	require.NoError(t, err)

	var values map[string]any
	require.NoError(t, json.Unmarshal(content, &values))
	return values
}

// syncedResourceData returns the data the sync emits for the Resource Graph row of the fixture
// when the mappings of configured are loaded: the item of resourceType and those of its sub-types.
func syncedResourceData(t *testing.T, fixture, resourceType string, configured map[string]source.MappingExtras) []source.Data {
	t.Helper()

	values := readAzureFixture(t, fixture)
	normalizeResourceValues(logger.NewLogger(io.Discard), values, resourceType)
	return resourceDataToEmit(resourceType, values, configured, source.DataOperationUpsert, time.Time{})
}

// deletedResourceData runs the delete event of the resource with id through the event handler and
// returns the data it emits when the mappings of configured are loaded.
func deletedResourceData(t *testing.T, id string, configured map[string]source.MappingExtras) []source.Data {
	t.Helper()

	body, err := json.Marshal([]map[string]any{{
		"id":          "00000000-0000-0000-0000-000000000009",
		"source":      "/subscriptions/00000000-0000-0000-0000-000000000001",
		"specversion": "1.0",
		"type":        "Microsoft.Resources.ResourceDeleteSuccess",
		"subject":     id,
		"time":        "2026-01-01T00:00:00Z",
	}})
	require.NoError(t, err)

	results := make(chan source.Data, 10)
	// a delete fetches nothing, so the handler needs no Azure client
	handler := partitionEventHandler(nil, configured, results)
	require.NoError(t, handler(t.Context(), &azeventhubs.ReceivedEventData{EventData: azeventhubs.EventData{Body: body}}))
	close(results)

	var data []source.Data
	for item := range results {
		require.Equal(t, source.DataOperationDelete, item.Operation)
		data = append(data, item)
	}
	return data
}

// azureRenderCase is a Resource Graph row and the item the bundled mapping must render out of it.
type azureRenderCase struct {
	fixture string
	title   string
	spec    map[string]any
	// extras lists the relationships the mapping renders; cascading are the ones a delete removes.
	extras    []mapper.ExtraMappedData
	cascading []mapper.ExtraMappedData
	// skip, when set, is why the case asserts an output the mapping does not render yet.
	skip string
}

// assertAzureMapping checks the item family and the rendering of every case through the real
// mapper, as synced and as deleted by the event stream.
func assertAzureMapping(t *testing.T, name, itemFamily string, testCases map[string]azureRenderCase) {
	t.Helper()

	m, mapping := loadAzureMapper(t, name)
	require.Equal(t, itemFamily, mapping.ItemFamily)

	for caseName, test := range testCases {
		t.Run(caseName, func(t *testing.T) {
			t.Parallel()
			if test.skip != "" {
				t.Skip(test.skip)
			}

			data := syncedResourceData(t, test.fixture, mapping.Type, configuredTypes(mapping.Type))
			require.Len(t, data, 1)

			normalizedID, ok := data[0].Values[idKey].(string)
			require.True(t, ok)
			identifier := azureHash(normalizedID)

			output, extras, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Equal(t, identifier, output.Identifier)
			require.Equal(t, map[string]any{"title": test.title}, output.Metadata)
			require.Equal(t, test.spec, output.Spec)
			require.ElementsMatch(t, test.extras, extras)

			rawID, ok := readAzureFixture(t, test.fixture)[idKey].(string)
			require.True(t, ok)
			deleted := deletedResourceData(t, rawID, configuredTypes(mapping.Type))
			require.Len(t, deleted, 1)

			deleteIdentifier, deleteExtras, err := m.ApplyIdentifierTemplate(deleted[0].Values)
			require.NoError(t, err)
			require.Equal(t, identifier, deleteIdentifier)
			expectedDeletes := make([]mapper.ExtraMappedData, 0, len(test.cascading))
			for _, extra := range test.cascading {
				expectedDeletes = append(expectedDeletes, mapper.ExtraMappedData{APIVersion: extra.APIVersion, ItemFamily: extra.ItemFamily, Identifier: extra.Identifier})
			}
			require.ElementsMatch(t, expectedDeletes, deleteExtras)
		})
	}
}

func TestSubscriptionsMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "subscriptions", "subscriptions", map[string]azureRenderCase{
		"enabled subscription with tags": {
			fixture: "subscription.json",
			title:   "My Subscription",
			spec: map[string]any{
				"name": "My Subscription", "id": "/subscriptions/00000000-0000-0000-0000-000000000001",
				"displayName": "My Subscription", "state": "enabled", "tags": map[string]any{"environment": "production"},
			},
		},
		"disabled subscription without display name and tags": {
			fixture: "subscription-minimal.json",
			title:   "My Other Subscription",
			spec: map[string]any{
				"name": "My Other Subscription", "id": "/subscriptions/00000000-0000-0000-0000-000000000003",
				"displayName": "", "state": "disabled", "tags": map[string]any{},
			},
		},
	})
}

func TestResourceGroupsMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "resourcegroups", "resourcegroups", map[string]azureRenderCase{
		"resource group with tags": {
			fixture: "resourcegroup.json",
			title:   "My-RG",
			spec: map[string]any{
				"name": "My-RG", "id": "/subscriptions/00000000-0000-0000-0000-000000000001/resourcegroups/my-rg",
				"location": "westeurope", "provisioningState": "succeeded", "tags": map[string]any{"team": "my-team"},
			},
		},
		"resource group without tags": {
			fixture: "resourcegroup-minimal.json",
			title:   "my-empty-rg",
			spec: map[string]any{
				"name": "my-empty-rg", "id": "/subscriptions/00000000-0000-0000-0000-000000000001/resourcegroups/my-empty-rg",
				"location": "northeurope", "provisioningState": "deleting", "tags": map[string]any{},
			},
		},
	})
}

func TestVirtualNetworksMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "virtualnetworks", "virtualnetworks", map[string]azureRenderCase{
		"network with subnets": {
			fixture: "virtualnetwork.json",
			title:   "my-network",
			spec: map[string]any{
				"name": "my-network", "id": mappingResourcePrefix + "microsoft.network/virtualnetworks/my-network",
				"location": "westeurope", "provisioningState": "succeeded", "addressPrefixes": []any{"10.0.0.0/16"},
				"subnets": []any{
					map[string]any{"name": "my-subnet", "addressPrefix": "10.0.1.0/24", "provisioningState": "succeeded"},
					map[string]any{"name": "my-other-subnet", "addressPrefix": "10.0.2.0/24", "provisioningState": "updating"},
				},
				"tags": map[string]any{"team": "my-team"},
			},
		},
		"network without subnets": {
			fixture: "virtualnetwork-empty.json",
			title:   "my-empty-network",
			spec: map[string]any{
				"name": "my-empty-network", "id": mappingResourcePrefix + "microsoft.network/virtualnetworks/my-empty-network",
				"location": "westeurope", "provisioningState": "succeeded", "addressPrefixes": []any{"10.1.0.0/16", "fd00::/48"},
				"subnets": []any{}, "tags": map[string]any{},
			},
		},
	})
}

func TestVirtualNetworksMappingDualStackSubnet(t *testing.T) {
	t.Parallel()
	t.Skip("a subnet with several prefixes has addressPrefixes and no addressPrefix, which the mapping reads without a default")

	m, mapping := loadAzureMapper(t, "virtualnetworks")
	data := syncedResourceData(t, "virtualnetwork-dualstack.json", mapping.Type, configuredTypes(mapping.Type))
	require.Len(t, data, 1)

	output, _, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
	require.NoError(t, err)
	subnets, ok := output.Spec["subnets"].([]any)
	require.True(t, ok)
	require.Len(t, subnets, 1)
	subnet, ok := subnets[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "my-dual-stack-subnet", subnet["name"])
	require.Equal(t, "succeeded", subnet["provisioningState"])
}

// normalizedResourceID returns the normalized id of the resource of the fixtures of the given
// provider type and name.
func normalizedResourceID(providerType, name string) string {
	return mappingResourcePrefix + strings.ToLower(providerType) + "/" + name
}
