// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// typesNamed returns the given data types as the pipeline passes them.
func typesNamed(names ...string) map[string]source.MappingExtras {
	return requestTypes(slices.Values(names))
}

// countTypes counts the emissions by data type.
func countTypes(result syncResult) map[string]int {
	counts := make(map[string]int)
	for _, data := range result.data {
		counts[data.Type]++
	}
	return counts
}

// linkPairs returns the trace links as "source type target".
func linkPairs(result syncResult) []string {
	links := result.ofType(traceLinkType)
	pairs := make([]string, 0, len(links))
	for _, values := range links {
		from, to := values["source"].(map[string]any), values["target"].(map[string]any)
		pairs = append(pairs, from[keyID].(string)+" "+values["relationshipType"].(string)+" "+to[keyID].(string))
	}
	return pairs
}

// serverError is the answer of a P4SaMD that fails.
var serverError = answer(http.StatusInternalServerError, `{"error":{"code":"internal_error","message":"`+regulatedMarker+`"}}`)

func TestSyncEverything(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	before := time.Now()
	result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
	require.NoError(t, result.err)

	assert.Equal(t, map[string]int{
		productType:           2,
		softwareItemType:      3,
		requirementType:       3,
		riskType:              1,
		controlMeasureType:    1,
		testCaseType:          1,
		findingType:           2,
		sbomType:              1,
		documentType:          2,
		requirementParentType: 2,
		traceLinkType:         9,
	}, countTypes(result))

	assert.Equal(t, []string{cardioID, glucoseID}, result.ids(productType, keyProduct))
	assert.Equal(t, []string{usersRequirementID, systemRequirementID, softwareRequirementID}, result.ids(requirementType, "requirement"), "the section is not a requirement")
	assert.Equal(t, []string{controlMeasureID}, result.ids(controlMeasureType, "controlMeasure"), "the one of a deleted risk is left out")
	assert.Equal(t, []string{linkedTestID}, result.ids(testCaseType, "testCase"))
	assert.Equal(t, []string{sbomID}, result.ids(sbomType, "sbom"), "the failed scans are left out")
	assert.Equal(t, []string{generatedDocumentID, designFileID}, result.ids(documentType, "document"), "the document of another version is left out")
	assert.ElementsMatch(t, []string{
		linkedTestID + " verification " + softwareRequirementID,
		unitItemID + " implementation " + softwareRequirementID,
		softwareRequirementID + " specification " + controlMeasureID,
		controlMeasureID + " mitigation " + riskID,
		scanFindingID + " cause " + riskID,
		scanFindingID + " affect " + soupItemID,
		unitItemID + " association " + scanFindingID,
		usersRequirementID + " association " + softwareRequirementID,
		linkedTestID + " verification " + unitItemID,
	}, linkPairs(result))

	for _, data := range result.data {
		assert.Equal(t, source.DataOperationUpsert, data.Operation)
		assert.False(t, data.Time.Before(before))
	}
	assert.Contains(t, result.logs, "supersedes", "the unknown link type is reported")
	assert.Contains(t, result.logs, "no active version")
}

func TestSyncContainers(t *testing.T) {
	t.Parallel()

	result := runSync(t, newTestSource(testConfig(newFakeP4SaMD(t, nil).server.URL)), allTypes())
	require.NoError(t, result.err)

	containers := make(map[string]any)
	for dataType, key := range map[string]string{
		softwareItemType: "softwareItem", requirementType: "requirement", riskType: "risk", controlMeasureType: "controlMeasure",
		testCaseType: "testCase", findingType: "finding", sbomType: "sbom", documentType: "document",
	} {
		for _, values := range result.ofType(dataType) {
			containers[values[key].(map[string]any)[keyID].(string)] = values[keyContainer]
		}
	}

	container := func(kind itemKind, id string) map[string]any {
		return map[string]any{keyKind: string(kind), keyID: id}
	}
	for id, expected := range map[string]map[string]any{
		systemItemID:          container(kindProduct, cardioID),
		unitItemID:            container(kindSoftwareItem, systemItemID),
		softwareRequirementID: container(kindProduct, cardioID),
		riskID:                container(kindProduct, cardioID),
		controlMeasureID:      container(kindRisk, riskID),
		linkedTestID:          container(kindProduct, cardioID),
		scanFindingID:         container(kindSoftwareItem, unitItemID),
		sbomID:                container(kindSoftwareItem, unitItemID),
		generatedDocumentID:   container(kindProduct, cardioID),
		designFileID:          container(kindSoftwareItem, unitItemID),
	} {
		assert.Equal(t, expected, containers[id], id)
	}

	t.Run("an item whose container was not read has none", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			cardioPath + "/software-items": answer(http.StatusOK, `{"data":{"items":[{"id":"orphan","parentId":"gone","itemType":"soup"}]}}`),
		})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), typesNamed(softwareItemType, findingType))
		require.NoError(t, result.err)
		for _, dataType := range []string{softwareItemType, findingType} {
			require.NotEmpty(t, result.ofType(dataType))
			for _, values := range result.ofType(dataType) {
				assert.Nil(t, values[keyContainer])
			}
		}
	})
}

func TestSyncTestScope(t *testing.T) {
	t.Parallel()

	for scope, expected := range map[string][]string{
		testScopeLinked: {linkedTestID},
		testScopeAll:    {linkedTestID, unitTestID, changeTestID},
		testScopeNone:   {},
	} {
		t.Run(scope, func(t *testing.T) {
			t.Parallel()

			fake := newFakeP4SaMD(t, nil)
			cfg := testConfig(fake.server.URL)
			cfg.TestScope = scope
			result := runSync(t, newTestSource(cfg), typesNamed(testCaseType, traceLinkType))
			require.NoError(t, result.err)

			assert.Equal(t, expected, result.ids(testCaseType, "testCase"))
			toUnit := slices.Contains(linkPairs(result), unitTestID+" verification "+unitItemID)
			assert.Equal(t, scope == testScopeAll, toUnit, "only the links of the synced tests are written")
			if scope == testScopeNone {
				assert.Zero(t, fake.calls(cardioPath+"/test-cases"))
			}
		})
	}
}

func TestLinkedScopeDoesNotDependOnTheOrder(t *testing.T) {
	t.Parallel()

	test := func(id, targetType, targetID string) testCaseRow {
		var row testCaseRow
		require.NoError(t, json.Unmarshal([]byte(`{"id":"`+id+`","links":[{"targetType":"`+targetType+`","targetId":"`+targetID+`"}]}`), &row))
		return row
	}
	linked := test("linked", "requirement", "requirement")
	others := []testCaseRow{
		test("to-test", "test", "linked"),
		test("to-finding", "vulnerability_finding", "finding"),
		test("to-item", "software_item", "item"),
		test("to-gone", "risk", "gone"),
	}

	for name, order := range map[string][]testCaseRow{
		"first": append([]testCaseRow{linked}, others...),
		"last":  append(slices.Clone(others), linked),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := &productSync{
				testScope:     testScopeLinked,
				inventory:     newInventory(),
				requirements:  []requirement{{ID: "requirement"}},
				softwareItems: []softwareItem{{ID: "item"}},
				findings:      []finding{{ID: "finding", SoftwareItemID: "item"}},
				testCases:     order,
			}
			p.indexItems()
			assert.Equal(t, []testCaseRow{linked}, p.testCases)
		})
	}
}

func TestSyncReadsOnlyWhatIsNeeded(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		types    []string
		expected []string
	}{
		"products":       {types: []string{productType}},
		"requirements":   {types: []string{requirementType}, expected: []string{"/requirements"}},
		"software items": {types: []string{softwareItemType}, expected: []string{"/software-items"}},
		"control measures need their risks": {
			types: []string{controlMeasureType}, expected: []string{"/risks", "/control-measures"},
		},
		"findings need the scanned items": {
			types: []string{findingType}, expected: []string{"/software-items", "/security/vulnerabilities"},
		},
		"tests need what they trace to": {
			types: []string{testCaseType}, expected: []string{"/requirements", "/risks", "/control-measures", "/test-cases"},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeP4SaMD(t, nil)
			cfg := testConfig(fake.server.URL)
			cfg.ProjectIDs = []string{cardioID}
			result := runSync(t, newTestSource(cfg), typesNamed(test.types...))
			require.NoError(t, result.err)

			expected := []string{"POST " + tokenPath, "GET " + cardioPath}
			for _, path := range test.expected {
				expected = append(expected, "GET "+cardioPath+path)
			}
			assert.ElementsMatch(t, expected, fake.requests)
			for _, data := range result.data {
				assert.Contains(t, test.types, data.Type)
			}
		})
	}

	t.Run("no known type calls nothing", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, nil)
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), typesNamed("release"))
		require.NoError(t, result.err)
		assert.Empty(t, result.data)
		assert.Empty(t, fake.requests)
	})
}

func TestSyncFailures(t *testing.T) {
	t.Parallel()

	t.Run("listing the products", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{projectsPath: serverError})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
		require.ErrorIs(t, result.err, ErrP4SaMDSource)
		require.ErrorContains(t, result.err, "listing the products")
		assert.Empty(t, result.data)
	})

	t.Run("no product to read", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{projectsPath: answer(http.StatusOK, `{"data":{"items":[],"total":0}}`)})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
		require.NoError(t, result.err)
		assert.Contains(t, result.logs, "can read no product")
	})

	t.Run("one product does not stop the others", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{cardioPath: serverError})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
		require.ErrorIs(t, result.err, ErrP4SaMDSource)
		require.ErrorContains(t, result.err, cardioID)
		assert.Equal(t, []string{glucoseID}, result.ids(productType, keyProduct))
	})

	t.Run("one list does not stop the others", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{cardioPath + "/requirements": serverError})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
		require.ErrorContains(t, result.err, "syncing the requirements")
		assert.NotContains(t, result.err.Error()+result.logs, regulatedMarker)

		assert.Empty(t, result.ofType(requirementType))
		assert.Equal(t, []string{riskID}, result.ids(riskType, "risk"))
		assert.ElementsMatch(t, []string{
			controlMeasureID + " mitigation " + riskID,
			scanFindingID + " cause " + riskID,
			scanFindingID + " affect " + soupItemID,
			unitItemID + " association " + scanFindingID,
		}, linkPairs(result), "no link points at something that was not read")
	})

	t.Run("one detail does not stop the others", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
			cardioPath + "/risks/" + riskID:                              serverError,
			cardioPath + "/software-items/" + unitItemID + "/sbom/scans": serverError,
		})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
		require.ErrorContains(t, result.err, "syncing a risk")
		require.ErrorContains(t, result.err, "syncing the SBOMs of a software item")
		assert.Empty(t, result.ofType(riskType))
		assert.Empty(t, result.ofType(controlMeasureType), "the risk they are part of was not read")
		assert.Len(t, result.ofType(documentType), 2)
	})
}

func TestSyncDeletedWhileReading(t *testing.T) {
	t.Parallel()

	gone := answer(http.StatusNotFound, `{"error":{"code":"not_found"}}`)

	t.Run("a risk and what is part of it", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{cardioPath + "/risks/" + riskID: gone})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
		require.NoError(t, result.err)
		assert.Empty(t, result.ofType(riskType))
		assert.Empty(t, result.ofType(controlMeasureType))
	})

	t.Run("a listed product", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{cardioPath: gone})
		result := runSync(t, newTestSource(testConfig(fake.server.URL)), allTypes())
		require.NoError(t, result.err)
		assert.Equal(t, []string{glucoseID}, result.ids(productType, keyProduct))
	})

	t.Run("a configured product is an error", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(newFakeP4SaMD(t, map[string]http.HandlerFunc{cardioPath: gone}).server.URL)
		cfg.ProjectIDs = []string{cardioID}
		result := runSync(t, newTestSource(cfg), allTypes())
		require.ErrorIs(t, result.err, ErrP4SaMDSource)
		require.ErrorContains(t, result.err, "404 (not_found)")
	})
}

func TestSyncStops(t *testing.T) {
	t.Parallel()

	t.Run("when it is cancelled while emitting", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		results := make(chan source.Data)
		done := make(chan error, 1)
		s := newTestSource(testConfig(newFakeP4SaMD(t, nil).server.URL))
		go func() { done <- s.StartSyncProcess(ctx, allTypes(), results) }()

		<-results
		cancel()
		require.NoError(t, <-done, "nobody reads the results any more")
	})

	t.Run("when it is cancelled while reading", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		s := newTestSource(testConfig(newFakeP4SaMD(t, map[string]http.HandlerFunc{
			projectsPath: func(http.ResponseWriter, *http.Request) { cancel() },
		}).server.URL))
		require.NoError(t, s.StartSyncProcess(ctx, allTypes(), make(chan source.Data)))
	})

	for name, test := range map[string]struct {
		cancelledBy  string
		glucoseCalls int
	}{
		"keeping the errors of the products already read": {cancelledBy: projectsPath + "/" + glucoseID, glucoseCalls: 1},
		"keeping the errors of the product being read":    {cancelledBy: cardioPath + "/risks/" + riskID},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{
				cardioPath + "/requirements": serverError,
				test.cancelledBy:             func(http.ResponseWriter, *http.Request) { cancel() },
			})
			// The buffer holds the only risk, which belongs to the first product.
			results := make(chan source.Data, 1)
			err := newTestSource(testConfig(fake.server.URL)).StartSyncProcess(ctx, typesNamed(requirementType, riskType), results)
			require.ErrorIs(t, err, ErrP4SaMDSource)
			require.ErrorContains(t, err, "product "+cardioID+": syncing the requirements")
			require.NotErrorIs(t, err, context.Canceled)
			assert.NotContains(t, err.Error(), glucoseID)
			assert.Equal(t, test.glucoseCalls, fake.calls(projectsPath+"/"+glucoseID))
		})
	}

	t.Run("when another sync runs", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, nil)
		s := newTestSource(testConfig(fake.server.URL))
		s.syncLock.Lock()
		result := runSync(t, s, allTypes())
		require.NoError(t, result.err)
		assert.Empty(t, fake.requests)
	})
}
