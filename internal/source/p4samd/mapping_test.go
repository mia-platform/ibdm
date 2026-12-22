// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
)

const urnPrefix = "urn:mia-platform-catalog:p4samd.mia-care.io:v1:"

// rendered is everything a sync writes to the Catalog.
type rendered struct {
	// items holds the metadata and the spec of the items, by URN.
	items map[string]mapper.MappedData
	// relationships holds the spec of the relationships, by identifier.
	relationships map[string]map[string]any
}

// renderAll renders every emission of result with its built-in mapping.
func renderAll(t *testing.T, result syncResult) rendered {
	t.Helper()

	configs, err := mappings.ForSource("p4samd")
	require.NoError(t, err)
	require.Len(t, configs, len(dataTypes), "one built-in mapping per data type")

	out := rendered{items: make(map[string]mapper.MappedData), relationships: make(map[string]map[string]any)}
	addRelationship := func(identifier string, spec map[string]any) {
		require.NotContains(t, out.relationships, identifier, "two relationships share an identifier")
		out.relationships[identifier] = spec
	}

	for _, config := range configs {
		require.Contains(t, dataTypes, config.Type)
		m, err := mapper.New(config.Mappings.Identifier, config.Mappings.Metadata, config.Mappings.Spec, config.Mappings.Extra, mapper.WithCreateIf(config.CreateIf))
		require.NoError(t, err, config.Name)

		for _, values := range result.ofType(config.Type) {
			output, extras, err := m.ApplyTemplates(values, mapper.ParentItemInfo{})
			require.NoError(t, err, config.Name)
			if config.ItemFamily == "relationships" {
				addRelationship(output.Identifier, output.Spec)
				continue
			}

			kind := map[string]itemKind{
				"products": kindProduct, "requirements": kindRequirement, "risks": kindRisk, "controlmeasures": kindControlMeasure,
				"testcases": kindTestCase, "softwareitems": kindSoftwareItem, "vulnerabilityfindings": kindFinding, "sboms": "Sbom", "documents": "Document",
			}[config.ItemFamily]
			require.True(t, strings.HasPrefix(output.Identifier, strings.ToLower(string(kind))+"-"), output.Identifier)
			out.items[fmt.Sprintf("%s%s:%s", urnPrefix, kind, output.Identifier)] = output
			for _, extra := range extras {
				addRelationship(extra.Identifier, extra.Spec)
			}
		}
	}
	return out
}

func TestBuiltInMappings(t *testing.T) {
	t.Parallel()

	result := runSync(t, newTestSource(testConfig(newFakeP4SaMD(t, nil).server.URL)), allTypes())
	require.NoError(t, result.err)
	out := renderAll(t, result)

	assert.Len(t, out.items, 16)
	assert.Len(t, out.relationships, 14+2+9, "one per contained item, one per parent requirement, one per trace link")
	for identifier, spec := range out.relationships {
		assert.Contains(t, out.items, spec["sourceRef"], identifier)
		assert.Contains(t, out.items, spec["targetRef"], identifier)
	}

	requirement := out.items[urnPrefix+"Requirement:requirement-"+softwareRequirementID]
	assert.Equal(t, `The alarm service classifies: "critical" & #urgent`, requirement.Spec["title"], "the text of an item cannot change the structure")
	assert.Equal(t, "https://p4samd.example.com/products/"+cardioID+"/requirements/"+softwareRequirementID, requirement.Spec["url"])
	assert.Equal(t, []any{"1.0"}, out.items[urnPrefix+"Requirement:requirement-"+usersRequirementID].Spec["releaseVersions"])
	assert.Equal(t, "https://git.example.com/cardio/alarm.git", out.items[urnPrefix+"SoftwareItem:softwareitem-"+unitItemID].Spec["gitRepositoryUrl"])
	assert.Equal(t, "Passed", out.items[urnPrefix+"TestCase:testcase-"+linkedTestID].Spec["latestResult"])
}

// TestNothingRegulatedLeaves covers the promise of the documentation: the free text of the
// regulated content, the people and the credentials stay in P4SaMD. The fixtures hold a marker in
// all those fields.
func TestNothingRegulatedLeaves(t *testing.T) {
	t.Parallel()

	cfg := testConfig(newFakeP4SaMD(t, nil).server.URL)
	cfg.TestScope = testScopeAll
	result := runSync(t, newTestSource(cfg), allTypes())
	require.NoError(t, result.err)

	for _, data := range result.data {
		values, err := json.Marshal(data.Values)
		require.NoError(t, err)
		assert.NotContains(t, string(values), regulatedMarker, data.Type)
	}
	for _, secret := range []string{regulatedMarker, cfg.ClientSecret, "test-token"} {
		assert.NotContains(t, result.logs, secret)
	}
}

// TestMappingsAcceptSparseItems renders items that carry nothing but their ids, the way P4SaMD
// returns what the user has not filled in.
func TestMappingsAcceptSparseItems(t *testing.T) {
	t.Parallel()

	list := func(items string) http.HandlerFunc {
		return answer(http.StatusOK, `{"data":{"items":[`+items+`],"total":1,"pagination":{"totalItems":1}}}`)
	}
	software := cardioPath + "/software-items"
	fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
		cardioPath:                               answer(http.StatusOK, `{"data":{"id":"`+cardioID+`","active_version":{"id":"`+versionID+`"}}}`),
		cardioPath + "/requirements":             list(`{"id":"requirement","itemType":"requirement"}`),
		cardioPath + "/risks":                    list(`{"id":"risk"}`),
		cardioPath + "/risks/risk":               answer(http.StatusOK, `{"data":{"id":"risk"}}`),
		cardioPath + "/control-measures":         list(`{"id":"m","riskId":"risk"}`),
		cardioPath + "/test-cases":               list(`{"id":"test"}`),
		software:                                 list(`{"id":"item","itemType":"software_unit","designFileCount":1}`),
		software + "/item/sbom/scans":            answer(http.StatusOK, `{"data":{"refs":[{"latestCompleted":{"id":"sbom"}}]}}`),
		software + "/item/design-files":          answer(http.StatusOK, `{"data":[{"id":"file"}]}`),
		cardioPath + "/security/vulnerabilities": list(`{"id":"finding","softwareItemId":"item"}`),
		apiPrefix + "/document-generations":      list(`{"id":"document","systemVersionId":"` + versionID + `"}`),
	})
	cfg := testConfig(fake.server.URL)
	cfg.ProjectIDs = []string{cardioID}
	cfg.TestScope = testScopeAll
	types := allTypes()
	delete(types, traceLinkType)

	result := runSync(t, newTestSource(cfg), types)
	require.NoError(t, result.err)
	out := renderAll(t, result)
	assert.Len(t, out.items, 10)
	for urn, item := range out.items {
		assert.NotEmpty(t, item.Metadata["links"], urn)
	}
}
