// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// testSiteURL is the base URL the rendered fixture sync is identified by.
	testSiteURL = "https://jira.example.com"
	// testSiteKey is the site key of testSiteURL.
	testSiteKey = "jira.example.com"

	// jiraURNPrefix starts the URN of every Jira item.
	jiraURNPrefix = "urn:mia-platform-catalog:jira.mia-platform.eu:v1:"
	// partOfURN is the type of every relationship of the built-in mappings.
	partOfURN = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
)

// renderedItem is an emission rendered with its built-in mapping.
type renderedItem struct {
	data   source.Data
	output mapper.MappedData
	extras []mapper.ExtraMappedData
}

// builtInMappings returns the built-in Jira mappings, keyed by data type, with their mapper.
func builtInMappings(t *testing.T) (map[string]mapper.Mapper, map[string]source.MappingExtras) {
	t.Helper()

	configs, err := mappings.ForSource("jira")
	require.NoError(t, err)

	mappers := make(map[string]mapper.Mapper, len(configs))
	types := make(map[string]source.MappingExtras, len(configs))
	for _, mapping := range configs {
		m, err := mapper.New(mapping.Mappings.Identifier, mapping.Mappings.Metadata, mapping.Mappings.Spec, mapping.Mappings.Extra, mapper.WithCreateIf(mapping.CreateIf))
		require.NoError(t, err, mapping.Name)
		mappers[mapping.Type] = m
		types[mapping.Type] = source.MappingExtras{mapping.Name: source.Extra(mapping.Extra)}
	}

	mapped := slices.DeleteFunc(slices.Clone(knownTypes), func(dataType string) bool { return dataType == issueAggregateType })
	require.ElementsMatch(t, mapped, slices.Collect(maps.Keys(mappers)), "one built-in mapping per data type, none for issueAggregate")
	return mappers, types
}

// builtInRoutes returns the routes of a full sync of PROJ and OPS with the built-in mappings:
// their components and work items, the reads of the built-in signals metrics and the worklogs of
// the two open months.
func builtInRoutes(t *testing.T) map[string][]fakeResponse {
	t.Helper()

	december := testMonth(t, 2025, time.December)
	january := testMonth(t, 2026, time.January)
	routes := testHoursRoutes(t)
	for _, extra := range []map[string][]fakeResponse{
		signalsListing(projectScoped(testProjectID, testOpenBugs), []string{"created", "priority"},
			testItem{id: 10001, priority: "Highest", created: "2026-01-01T10:00:00.000+0000"},
			testItem{id: 10002, priority: "High", created: "2026-01-14T10:00:00.000+0000"},
			testItem{id: 10003, priority: "High", created: "2026-01-02T10:00:00.000+0000"},
		),
		firstRoute(projectScoped(testProjectID, testOpenCriticalBugs), "ORDER BY created ASC", "created",
			testItem{id: 10001, created: "2026-01-01T10:00:00.000+0000"},
		),
		signalsListing(projectScoped(testProjectID, testOpenSecurity), []string{"priority"},
			testItem{id: 10005, priority: "Low"},
		),
		signalsListing(projectScoped(testOtherProjectID, testOpenBugs), []string{"created", "priority"}),
		firstRoute(projectScoped(testOtherProjectID, testOpenCriticalBugs), "ORDER BY created ASC", "created"),
		signalsListing(projectScoped(testOtherProjectID, testOpenSecurity), []string{"priority"}),
		monthSelections(testOtherProjectID, december, "", nil, nil),
		monthSelections(testOtherProjectID, january, "", nil, nil),
		{
			listingRoute(testProjectID, defaultIssuesJQL, 0, builtInIssueFields):      {{body: issuePage(pageToken(1), testProjectID, testProjectKey, 10001, 10002)}},
			listingRoute(testProjectID, defaultIssuesJQL, 1, builtInIssueFields):      {{body: issuePage("", testProjectID, testProjectKey, 10003)}},
			listingRoute(testOtherProjectID, defaultIssuesJQL, 0, builtInIssueFields): {{body: issuePage("", testOtherProjectID, testOtherKey, 10010)}},
		},
	} {
		maps.Copy(routes, extra)
	}
	return routes
}

// renderSync runs a full sync of the fixture site, identified by configuredURL, with the extras
// of the built-in mappings, and renders every emission with its built-in mapping.
func renderSync(t *testing.T, mappers map[string]mapper.Mapper, types map[string]source.MappingExtras, configuredURL string) []renderedItem {
	t.Helper()

	src, _ := newTestSource(t, newFakeJira(builtInRoutes(t)),
		withProjects(testProjectKey, testOtherKey), withHours(testWideCloseDay, nil), withSLADays(map[string]int{"Highest": 2, "High": 7}))
	site, err := newSiteRef(configuredURL)
	require.NoError(t, err)
	src.site = site

	results := make(chan source.Data, 100)
	require.NoError(t, src.StartSyncProcess(t.Context(), types, results))
	close(results)

	data := collectData(t, results)
	items := make([]renderedItem, 0, len(data))
	for _, d := range data {
		output, extras, err := mappers[d.Type].ApplyTemplates(d.Values, mapper.ParentItemInfo{})
		require.NoError(t, err, d.Type)
		items = append(items, renderedItem{data: d, output: output, extras: extras})
	}
	return items
}

// identifiers returns the sorted item identifiers of items, and the sorted identifier, sourceRef
// and targetRef of their relationships, keyed by data type.
func identifiers(items []renderedItem) map[string][]string {
	out := make(map[string][]string)
	for _, item := range items {
		out[item.data.Type] = append(out[item.data.Type], item.output.Identifier)
		for _, extra := range item.extras {
			out[item.data.Type+" relationship"] = append(out[item.data.Type+" relationship"], extra.Identifier)
			out[item.data.Type+" sourceRef"] = append(out[item.data.Type+" sourceRef"], extra.Spec["sourceRef"].(string))
			out[item.data.Type+" targetRef"] = append(out[item.data.Type+" targetRef"], extra.Spec["targetRef"].(string))
		}
	}
	for key := range out {
		slices.Sort(out[key])
	}
	return out
}

// hashOf returns the identifier the built-in mappings compute out of parts: the SHA-256 of their
// JSON list.
func hashOf(t *testing.T, parts ...string) string {
	t.Helper()

	encoded, err := json.Marshal(parts)
	require.NoError(t, err)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// urn returns the URN of the Jira item of kind with identifier.
func urn(kind, identifier string) string {
	return jiraURNPrefix + kind + ":" + identifier
}

// relationship is the identifier, source and target of a part-of relationship.
type relationship struct {
	identifier string
	sourceRef  string
	targetRef  string
}

// partOf returns the part-of relationship from source to target. Its identifier depends on its
// source only: an item is part of one project, so a work item moved to another project keeps
// its relationship, and a delete that does not name the project still names the relationship.
func partOf(t *testing.T, sourceRef, targetRef string) relationship {
	t.Helper()

	sum := sha256.Sum256([]byte(sourceRef + "-" + partOfURN))
	return relationship{identifier: hex.EncodeToString(sum[:]), sourceRef: sourceRef, targetRef: targetRef}
}

// relationshipsOf returns the relationships rendered for the items of dataType.
func relationshipsOf(items []renderedItem, dataType string) []relationship {
	var out []relationship
	for _, item := range items {
		if item.data.Type != dataType {
			continue
		}
		for _, extra := range item.extras {
			out = append(out, relationship{
				identifier: extra.Identifier,
				sourceRef:  extra.Spec["sourceRef"].(string),
				targetRef:  extra.Spec["targetRef"].(string),
			})
		}
	}
	return out
}

// findItem returns the rendered item of dataType whose identifier is identifier.
func findItem(t *testing.T, items []renderedItem, dataType, identifier string) renderedItem {
	t.Helper()

	for _, item := range items {
		if item.data.Type == dataType && item.output.Identifier == identifier {
			return item
		}
	}
	t.Fatalf("no %s rendered with identifier %s", dataType, identifier)
	return renderedItem{}
}

// assertRendered checks the metadata and the spec of item, compared as JSON so that numbers
// compare by value.
func assertRendered(t *testing.T, item renderedItem, title, spec string) {
	t.Helper()

	assert.Equal(t, map[string]any{"title": title}, item.output.Metadata)
	encoded, err := json.Marshal(item.output.Spec)
	require.NoError(t, err)
	assert.JSONEq(t, spec, string(encoded))
}

// TestBuiltInMappingsRenderEverySyncEmission renders the built-in mappings over every emission of
// a full fixture sync driven by their own extras: the identifiers are recomputed from the
// fixture ids, every relationship joins two items of the same sync, and the specs carry the
// source values as they are, nulls included.
func TestBuiltInMappingsRenderEverySyncEmission(t *testing.T) {
	t.Parallel()

	mappers, types := builtInMappings(t)
	items := renderSync(t, mappers, types, testSiteURL)

	project := hashOf(t, "jira-project", testSiteKey, testProjectID)
	otherProject := hashOf(t, "jira-project", testSiteKey, testOtherProjectID)
	components := map[string]string{
		hashOf(t, "jira-component", testSiteKey, "10100"): project,
		hashOf(t, "jira-component", testSiteKey, "10101"): project,
		hashOf(t, "jira-component", testSiteKey, "10102"): otherProject,
	}
	issues := map[string]string{
		hashOf(t, "jira-issue", testSiteKey, "10001"): project,
		hashOf(t, "jira-issue", testSiteKey, "10002"): project,
		hashOf(t, "jira-issue", testSiteKey, "10003"): project,
		hashOf(t, "jira-issue", testSiteKey, "10010"): otherProject,
	}
	quality := map[string]string{
		hashOf(t, "jira-quality-signals", testSiteKey, testProjectID):      project,
		hashOf(t, "jira-quality-signals", testSiteKey, testOtherProjectID): otherProject,
	}
	security := map[string]string{
		hashOf(t, "jira-security-signals", testSiteKey, testProjectID):      project,
		hashOf(t, "jira-security-signals", testSiteKey, testOtherProjectID): otherProject,
	}
	hours := map[string]string{
		hashOf(t, "jira-worklog-total", testSiteKey, testProjectID, "2025-12"):      project,
		hashOf(t, "jira-worklog-total", testSiteKey, testProjectID, "2026-01"):      project,
		hashOf(t, "jira-worklog-total", testSiteKey, testOtherProjectID, "2025-12"): otherProject,
		hashOf(t, "jira-worklog-total", testSiteKey, testOtherProjectID, "2026-01"): otherProject,
	}

	t.Run("identifiers and relationships", func(t *testing.T) {
		t.Parallel()

		rendered := identifiers(items)
		assert.Equal(t, sortedOf(project, otherProject), rendered[projectType])
		assert.Empty(t, relationshipsOf(items, projectType), "a project relates to nothing")

		children := map[string]struct {
			kind     string
			expected map[string]string
		}{
			componentType:       {kind: "Component", expected: components},
			issueType:           {kind: "Issue", expected: issues},
			qualitySignalsType:  {kind: "QualitySignal", expected: quality},
			securitySignalsType: {kind: "SecuritySignal", expected: security},
			worklogTotalType:    {kind: "WorklogTotal", expected: hours},
		}
		for dataType, child := range children {
			assert.Equal(t, slices.Sorted(maps.Keys(child.expected)), rendered[dataType], dataType)

			expected := make([]relationship, 0, len(child.expected))
			for identifier, parent := range child.expected {
				expected = append(expected, partOf(t, urn(child.kind, identifier), urn("Project", parent)))
			}
			assert.ElementsMatch(t, expected, relationshipsOf(items, dataType), "every %s is part of its project", dataType)
		}

		for _, item := range items {
			for _, extra := range item.extras {
				assert.Equal(t, "mia-platform.eu/v1", extra.APIVersion)
				assert.Equal(t, "relationships", extra.ItemFamily)
				assert.Equal(t, partOfURN, extra.Spec["typeRef"])
			}
		}
	})

	t.Run("projects", func(t *testing.T) {
		t.Parallel()

		assertRendered(t, findItem(t, items, projectType, project), "My Project", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"id": "10000", "key": "PROJ", "name": "My Project", "projectTypeKey": "software",
			"category": {"id": "10000", "name": "Platform"},
			"url": "https://jira.example.com/browse/PROJ", "status": "live"
		}`)
		assertRendered(t, findItem(t, items, projectType, otherProject), "Operations", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"id": "10001", "key": "OPS", "name": "Operations", "projectTypeKey": "business",
			"category": null, "url": "https://jira.example.com/browse/OPS", "status": "live"
		}`)
	})

	t.Run("components", func(t *testing.T) {
		t.Parallel()

		assertRendered(t, findItem(t, items, componentType, hashOf(t, "jira-component", testSiteKey, "10101")), "web", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"id": "10101", "name": "web",
			"project": {"id": "10000", "key": "PROJ"}
		}`)
	})

	t.Run("work items", func(t *testing.T) {
		t.Parallel()

		assertRendered(t, findItem(t, items, issueType, hashOf(t, "jira-issue", testSiteKey, "10001")), "PROJ-1", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"project": {"id": "10000", "key": "PROJ"},
			"id": "10001", "key": "PROJ-1", "url": "https://jira.example.com/browse/PROJ-1",
			"summary": "my summary",
			"issueType": {"id": "10001", "name": "Story"},
			"status": {"name": "To Do", "category": "new"},
			"priority": {"name": "Medium"}, "resolution": null,
			"created": "2026-01-10T08:30:00Z", "updated": "2026-01-15T10:00:00Z", "resolved": null, "due": null,
			"labels": ["backend"], "components": [{"id": "10100", "name": "api"}],
			"fixVersions": [], "versions": [], "securityLevel": null, "parent": {"id": "10009", "key": "PROJ-9"},
			"epic": {"key": "PROJ-9"},
			"fields": {"summary": "my summary"}, "fieldsByName": {"Summary": "my summary"}
		}`)
	})

	t.Run("quality signals", func(t *testing.T) {
		t.Parallel()

		assertRendered(t, findItem(t, items, qualitySignalsType, hashOf(t, "jira-quality-signals", testSiteKey, testProjectID)), "PROJ quality signals", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"project": {"id": "10000", "key": "PROJ"},
			"computedAt": "2026-01-15T10:00:00Z",
			"metrics": {
				"openBugs": {"total": 3, "groups": {"Highest": 1, "High": 2, "Medium": 0, "Low": 0, "Lowest": 0}},
				"openBugsOutOfSla": {"total": 2, "groups": {"Highest": 1, "High": 1, "Medium": null, "Low": null, "Lowest": null}},
				"oldestOpenCriticalBug": {"key": "PROJ-1", "created": "2026-01-01T10:00:00Z", "ageDays": 14}
			}
		}`)
		otherQuality := findItem(t, items, qualitySignalsType, hashOf(t, "jira-quality-signals", testSiteKey, testOtherProjectID))
		assert.Nil(t, otherQuality.output.Spec["metrics"].(map[string]any)["oldestOpenCriticalBug"], "a metric about a work item is null when none matches")
	})

	t.Run("security signals", func(t *testing.T) {
		t.Parallel()

		assertRendered(t, findItem(t, items, securitySignalsType, hashOf(t, "jira-security-signals", testSiteKey, testProjectID)), "PROJ security signals", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"project": {"id": "10000", "key": "PROJ"},
			"computedAt": "2026-01-15T10:00:00Z",
			"metrics": {
				"openSecurityIssues": {"total": 1, "groups": {"Highest": 0, "High": 0, "Medium": 0, "Low": 1, "Lowest": 0}}
			}
		}`)
	})

	t.Run("worklog totals", func(t *testing.T) {
		t.Parallel()

		assertRendered(t, findItem(t, items, worklogTotalType, hashOf(t, "jira-worklog-total", testSiteKey, testProjectID, "2025-12")), "PROJ hours 2025-12", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"project": {"id": "10000", "key": "PROJ"},
			"month": "2025-12", "timeZone": "Europe/Rome", "freezeDate": "2026-01-20",
			"computedAt": "2026-01-15T10:00:00Z",
			"totalSeconds": 1500, "totalHours": 0.42, "categories": {}
		}`)
		assertRendered(t, findItem(t, items, worklogTotalType, hashOf(t, "jira-worklog-total", testSiteKey, testOtherProjectID, "2026-01")), "OPS hours 2026-01", `{
			"site": {"key": "jira.example.com", "url": "https://jira.example.com"},
			"project": {"id": "10001", "key": "OPS"},
			"month": "2026-01", "timeZone": "Europe/Rome", "freezeDate": "2026-02-20",
			"computedAt": "2026-01-15T10:00:00Z",
			"totalSeconds": 0, "totalHours": 0, "categories": {}
		}`)
	})
}

// sortedOf returns values sorted.
func sortedOf(values ...string) []string {
	return slices.Sorted(slices.Values(values))
}

// TestBuiltInMappingsIdentifyTheSite renders the built-in mappings over the same Jira data read
// through different base URLs: the identifiers depend on the site key only.
func TestBuiltInMappingsIdentifyTheSite(t *testing.T) {
	t.Parallel()

	mappers, types := builtInMappings(t)
	reference := identifiers(renderSync(t, mappers, types, testSiteURL))

	equivalent := []string{
		"https://JIRA.example.com:443/",
		"http://jira.example.com",
		"HTTP://jira.EXAMPLE.com:80/",
	}
	for _, configuredURL := range equivalent {
		t.Run("same identifiers through "+configuredURL, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, reference, identifiers(renderSync(t, mappers, types, configuredURL)))
		})
	}

	distinct := []string{
		"https://jira.example.com/jira",
		"https://jira.example.com:8443",
		"https://jira-2.example.com",
	}
	for _, configuredURL := range distinct {
		t.Run("distinct identifiers through "+configuredURL, func(t *testing.T) {
			t.Parallel()

			other := identifiers(renderSync(t, mappers, types, configuredURL))
			require.ElementsMatch(t, slices.Collect(maps.Keys(reference)), slices.Collect(maps.Keys(other)))
			for key, values := range reference {
				require.Len(t, other[key], len(values), key)
				for _, value := range other[key] {
					assert.NotContains(t, values, value, "%s is shared by two sites", key)
				}
			}
		})
	}
}

// deleted is the identifier of a deleted item and the identifiers of its relationships.
type deleted struct {
	identifier    string
	relationships []string
}

// renderDeletes renders the identifiers of the deletes in data with the built-in mappings, keyed
// by data type.
func renderDeletes(t *testing.T, mappers map[string]mapper.Mapper, data []source.Data) map[string][]deleted {
	t.Helper()

	got := make(map[string][]deleted)
	for _, d := range data {
		require.Equal(t, source.DataOperationDelete, d.Operation, d.Type)
		identifier, extras, err := mappers[d.Type].ApplyIdentifierTemplate(d.Values)
		require.NoError(t, err, d.Type)
		relationships := make([]string, 0, len(extras))
		for _, extra := range extras {
			relationships = append(relationships, extra.Identifier)
		}
		got[d.Type] = append(got[d.Type], deleted{identifier: identifier, relationships: relationships})
	}
	return got
}

// builtInWebhook starts a webhook stream with the built-in mappings against the webhook routes
// with overrides, and returns it with the mappers.
func builtInWebhook(t *testing.T, overrides ...map[string][]fakeResponse) (*webhookHarness, map[string]mapper.Mapper) {
	t.Helper()

	mappers, types := builtInMappings(t)
	overrides = append([]map[string][]fakeResponse{}, overrides...)
	return newWebhookHarness(t, webhookRoutes(overrides...), types, withHours(testWideCloseDay, nil)), mappers
}

// TestBuiltInMappingsIdentifyTheWebhookDeletes renders the identifiers of the deletes the webhook
// emits: they name the same items, and the same relationships, as the upserts of a sync, also
// when the delete does not name the project of the work item.
func TestBuiltInMappingsIdentifyTheWebhookDeletes(t *testing.T) {
	t.Parallel()

	// issueDeleted is what every delete of the work item 10001 of PROJ renders to.
	issueDeleted := func(t *testing.T, siteKey string) map[string][]deleted {
		t.Helper()

		identifier := hashOf(t, "jira-issue", siteKey, "10001")
		project := urn("Project", hashOf(t, "jira-project", siteKey, testProjectID))
		return map[string][]deleted{issueType: {{identifier: identifier, relationships: []string{partOf(t, urn("Issue", identifier), project).identifier}}}}
	}

	t.Run("deleted work item and project", func(t *testing.T) {
		t.Parallel()

		h, mappers := builtInWebhook(t)
		siteKey := h.src.site.key
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		h.deliver(projectEvent(eventProjectDeleted, testProjectID, testProjectKey))

		project := urn("Project", hashOf(t, "jira-project", siteKey, testProjectID))
		child := func(kind string, parts ...string) deleted {
			identifier := hashOf(t, parts...)
			return deleted{identifier: identifier, relationships: []string{partOf(t, urn(kind, identifier), project).identifier}}
		}
		expected := issueDeleted(t, siteKey)
		expected[projectType] = []deleted{{identifier: hashOf(t, "jira-project", siteKey, testProjectID), relationships: []string{}}}
		expected[qualitySignalsType] = []deleted{child("QualitySignal", "jira-quality-signals", siteKey, testProjectID)}
		expected[securitySignalsType] = []deleted{child("SecuritySignal", "jira-security-signals", siteKey, testProjectID)}
		expected[worklogTotalType] = []deleted{
			child("WorklogTotal", "jira-worklog-total", siteKey, testProjectID, "2025-12"),
			child("WorklogTotal", "jira-worklog-total", siteKey, testProjectID, "2026-01"),
		}
		assert.Equal(t, expected, renderDeletes(t, mappers, h.emitted()))
	})

	t.Run("work item moved out of the configured projects", func(t *testing.T) {
		t.Parallel()

		h, mappers := builtInWebhook(t)
		h.deliver(movedEvent("10009", "OTHER", true))
		data := h.emitted()
		require.Len(t, data, 1)
		require.NotContains(t, data[0].Values, projectValuesKey, "the delete names no project")
		assert.Equal(t, issueDeleted(t, h.src.site.key), renderDeletes(t, mappers, data))
	})

	t.Run("work item not found, the event naming no project", func(t *testing.T) {
		t.Parallel()

		notFound := map[string][]fakeResponse{
			getRoute(issuePath+"10001", url.Values{"fields": {strings.Join(builtInIssueFields, ",")}}): {{status: http.StatusNotFound}},
		}
		h, mappers := builtInWebhook(t, notFound)
		h.deliver(`{"webhookEvent":"jira:issue_updated","issue":{"id":"10001"}}`)
		data := h.emitted()
		require.Len(t, data, 1)
		require.NotContains(t, data[0].Values, projectValuesKey, "the delete names no project")
		assert.Equal(t, issueDeleted(t, h.src.site.key), renderDeletes(t, mappers, data))
	})
}

// TestBuiltInMappingsKeepTheRelationshipOfAMovedWorkItem renders the upsert of a work item moved
// from PROJ to OPS: the work item and its relationship keep their identifiers, and the
// relationship points at the new project.
func TestBuiltInMappingsKeepTheRelationshipOfAMovedWorkItem(t *testing.T) {
	t.Parallel()

	h, mappers := builtInWebhook(t,
		issueReadRoute(testIssueID, builtInIssueFields, issueJSON(testIssueID, testOtherProjectID, testOtherKey)),
		membershipRoute(fmt.Sprintf("id = %d AND %s", testIssueID, projectQuery(testOtherProjectID, defaultIssuesJQL)), 1),
	)
	h.deliver(movedEvent(testOtherProjectID, testOtherKey, true))
	data := h.emitted()
	require.Len(t, data, 1)
	require.Equal(t, source.DataOperationUpsert, data[0].Operation)

	output, extras, err := mappers[issueType].ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
	require.NoError(t, err)

	siteKey := h.src.site.key
	identifier := hashOf(t, "jira-issue", siteKey, "10001")
	assert.Equal(t, identifier, output.Identifier, "the work item keeps its identifier")
	beforeMove := partOf(t, urn("Issue", identifier), urn("Project", hashOf(t, "jira-project", siteKey, testProjectID)))
	afterMove := partOf(t, urn("Issue", identifier), urn("Project", hashOf(t, "jira-project", siteKey, testOtherProjectID)))
	require.Len(t, extras, 1)
	assert.Equal(t, []relationship{afterMove}, relationshipsOf([]renderedItem{{data: data[0], output: output, extras: extras}}, issueType),
		"the relationship points at the new project")
	assert.Equal(t, beforeMove.identifier, extras[0].Identifier, "the relationship keeps its identifier")
}
