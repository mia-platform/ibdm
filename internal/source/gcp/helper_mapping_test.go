// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	assetpb "cloud.google.com/go/asset/apiv1/assetpb"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"gopkg.in/yaml.v3"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
)

const (
	gcpSource      = "gcp"
	gcpFixturesDir = "testdata/mappings"
)

// loadGCPMapper builds the mapper of the internal GCP mapping called name the way the CLI does, from
// the mappings bundled in the binary.
func loadGCPMapper(t *testing.T, name string) (mapper.Mapper, *config.MappingConfig) {
	t.Helper()

	configs, err := mappings.ForSource(gcpSource)
	require.NoError(t, err)

	for _, mapping := range configs {
		if mapping.Name != name {
			continue
		}

		templates := mapping.Mappings
		m, err := mapper.New(templates.Identifier, templates.Metadata, templates.Spec, templates.Extra, mapper.WithCreateIf(mapping.CreateIf))
		require.NoError(t, err)
		return m, mapping
	}

	require.FailNow(t, "internal gcp mapping not found", name)
	return nil, nil
}

// loadGCPFixture reads a Cloud Asset fixture, written in YAML for readability, and returns the values
// the sync emits for it.
func loadGCPFixture(t *testing.T, name string) map[string]any {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(gcpFixturesDir, name))
	require.NoError(t, err)

	var fixture map[string]any
	require.NoError(t, yaml.Unmarshal(content, &fixture))
	return assetValues(t, fixture)
}

// assetValues decodes a Cloud Asset written as a generic map into an assetpb.Asset, rejecting fields
// the message does not have, and converts it with assetToMap, as the sync does: numbers come out as
// float64, as they reach the mappings at runtime.
func assetValues(t *testing.T, fixture map[string]any) map[string]any {
	t.Helper()

	raw, err := json.Marshal(fixture)
	require.NoError(t, err)

	asset := &assetpb.Asset{}
	require.NoError(t, protojson.Unmarshal(raw, asset))

	values := assetToMap(asset)
	require.NotNil(t, values)
	return values
}

const (
	gcpURNPrefix        = "urn:mia-platform-catalog:gcp.mia-platform.eu:v1:"
	relationshipPartOf  = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
	relationshipDepends = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:dependency.mia-platform.eu"
)

// gcpURN returns the Catalog URN of the item of kind with identifier.
func gcpURN(kind, identifier string) string {
	return gcpURNPrefix + kind + ":" + identifier
}

// gcpHash returns the hexadecimal SHA-256 of value, as the sha256sum template function does.
func gcpHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// gcpRelationship returns the relationship extra a mapping must render between source and target URNs.
func gcpRelationship(source, relationshipType, target string) mapper.ExtraMappedData {
	return mapper.ExtraMappedData{
		APIVersion: mappings.RelationshipsAPIVersion,
		ItemFamily: mappings.RelationshipsItemFamily,
		Identifier: gcpHash(source + "-" + relationshipType + "-" + target),
		Spec:       map[string]any{"sourceRef": source, "targetRef": target, "typeRef": relationshipType},
	}
}

// gcpRenderCase is one fixture and the item the bundled mapping must render out of it.
type gcpRenderCase struct {
	fixture            string
	expectedIdentifier string
	expectedTitle      string
	expectedSpec       map[string]any
	expectedExtras     []mapper.ExtraMappedData
}

// assertGCPMapping checks type, item type and the rendering of every case through the real mapper.
func assertGCPMapping(t *testing.T, name, expectedType, expectedFamily string, testCases map[string]gcpRenderCase) {
	t.Helper()

	m, mapping := loadGCPMapper(t, name)
	require.Equal(t, expectedType, mapping.Type)
	require.Equal(t, "gcp.mia-platform.eu/v1", mapping.APIVersion)
	require.Equal(t, expectedFamily, mapping.ItemFamily)

	for caseName, testCase := range testCases {
		t.Run(caseName, func(t *testing.T) {
			t.Parallel()

			asset := loadGCPFixture(t, testCase.fixture)
			output, extras, err := m.ApplyTemplates(asset, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Equal(t, testCase.expectedIdentifier, output.Identifier)
			require.Equal(t, map[string]any{"title": testCase.expectedTitle}, output.Metadata)
			require.Equal(t, testCase.expectedSpec, output.Spec)
			require.ElementsMatch(t, testCase.expectedExtras, extras)

			// a delete renders the identifiers from the same payload and, as every relationship is
			// deleted in cascade, deletes all the relationships the mapping declares, existing or not
			deleteIdentifier, deleteExtras, err := m.ApplyIdentifierTemplate(asset)
			require.NoError(t, err)
			require.Equal(t, testCase.expectedIdentifier, deleteIdentifier)
			require.Len(t, deleteExtras, len(mapping.Mappings.Extra))
			for _, expected := range testCase.expectedExtras {
				require.Contains(t, deleteExtras, mapper.ExtraMappedData{
					APIVersion: expected.APIVersion,
					ItemFamily: expected.ItemFamily,
					Identifier: expected.Identifier,
				})
			}
		})
	}
}
