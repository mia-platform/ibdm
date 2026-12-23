// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// sysdigMappingsSource is the source the internal Sysdig mappings are bundled for.
	sysdigMappingsSource = "sysdig"
	// vulnerabilitiesMappingName is the name of the internal vulnerabilities mapping.
	vulnerabilitiesMappingName = "vulnerabilities"

	sysdigVulnerabilityURN = "urn:mia-platform-catalog:sysdig.mia-platform.eu:v1:Vulnerability:"
	nexusDockerImageURN    = "urn:mia-platform-catalog:nexus.mia-platform.eu:v1:DockerImage:"
	relationshipAffect     = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:affect.mia-platform.eu"

	mappingTestImage = "registry.example.com/my-project/my-service:1.4.0"
)

// stringFields are the vulnerability fields the mapping keeps as strings, whatever they look like.
var stringFields = []string{"fixedInVersion", "suggestedFix", "packageVersion", "hash", "globalId"}

// sysqlMappingResponse is a SysQL answer to the vulnerability query: a vulnerability with every
// field the mapping reads, and one with only the fields it reads without a default.
const sysqlMappingResponse = `{
  "items": [
    {
      "img": {"imageReference": "registry.example.com/my-project/my-service:1.4.0", "pullString": "registry.example.com/my-project/my-service:1.4.0"},
      "vuln": {
        "name": "CVE-2026-1001",
        "severity": "Critical",
        "cvssScore": 9.8,
        "cvssSource": "nvd",
        "cvssVector": "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
        "cvssVersion": "3.1",
        "createdAt": "2026-04-03T08:00:00Z",
        "firstSeen": "2026-04-03T08:00:00Z",
        "lastModified": "2026-04-10T08:00:00Z",
        "publicationDate": "2026-04-02T00:00:00Z",
        "fixDate": "2026-04-05T00:00:00Z",
        "solutionDate": "2026-04-06T00:00:00Z",
        "fixedInVersion": "3.0.15",
        "suggestedFix": "3.0.15",
        "globalId": "my-global-id",
        "hasExploit": true,
        "hasFix": true,
        "hash": "my-hash",
        "inUse": true,
        "knownRansomwareCampaignUse": "Unknown",
        "namespace": ["my-namespace"],
        "packageInfo": "openssl 3.0.13",
        "packageName": "openssl",
        "packagePath": "/usr/lib/libssl.so.3",
        "packageType": "os",
        "packageVersion": "3.0.13",
        "purl": "pkg:deb/debian/openssl@3.0.13"
      }
    },
    {
      "img": {"imageReference": "registry.example.com/my-project/my-service:1.4.0"},
      "vuln": {
        "name": "CVE-2026-1002",
        "severity": "Low",
        "cvssScore": 3.1,
        "cvssSource": "nvd",
        "cvssVector": "CVSS:3.1/AV:N/AC:H/PR:N/UI:R/S:U/C:L/I:N/A:N",
        "cvssVersion": "3.1"
      }
    }
  ],
  "summary": {"fetched_items_count": 2}
}`

// sysdigHash returns the hexadecimal SHA-256 of value, as the sha256sum template function does.
func sysdigHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// affectsImage returns the relationship the vulnerability mapping must render between the
// vulnerability called name and the image.
func affectsImage(name, image string) mapper.ExtraMappedData {
	sourceRef := sysdigVulnerabilityURN + sysdigHash(name)
	targetRef := nexusDockerImageURN + sysdigHash(image)
	return mapper.ExtraMappedData{
		APIVersion: mappings.RelationshipsAPIVersion,
		ItemFamily: mappings.RelationshipsItemFamily,
		Identifier: sysdigHash(sourceRef + "-" + relationshipAffect + "-" + targetRef),
		Spec:       map[string]any{"sourceRef": sourceRef, "targetRef": targetRef, "typeRef": relationshipAffect},
	}
}

// loadVulnerabilitiesMapper builds the mapper of the internal vulnerabilities mapping the way the
// CLI does, from the mappings bundled in the binary.
func loadVulnerabilitiesMapper(t *testing.T) mapper.Mapper {
	t.Helper()

	configs, err := mappings.ForSource(sysdigMappingsSource)
	require.NoError(t, err)

	for _, mapping := range configs {
		if mapping.Name != vulnerabilitiesMappingName {
			continue
		}

		require.Equal(t, vulnerabilityType, mapping.Type)
		require.Equal(t, "sysdig.mia-platform.eu/v1", mapping.APIVersion)
		require.Equal(t, "vulnerabilities", mapping.ItemFamily)
		templates := mapping.Mappings
		m, err := mapper.New(templates.Identifier, templates.Metadata, templates.Spec, templates.Extra, mapper.WithCreateIf(mapping.CreateIf))
		require.NoError(t, err)
		return m
	}

	require.FailNow(t, "internal sysdig mapping not found", vulnerabilitiesMappingName)
	return nil
}

// syncedVulnerabilities decodes the SysQL response into the type the sync decodes it into and
// returns the values the sync emits for its items.
func syncedVulnerabilities(t *testing.T) []map[string]any {
	t.Helper()

	var response sysqlResponse
	require.NoError(t, json.Unmarshal([]byte(sysqlMappingResponse), &response))
	return response.Items
}

// streamedVulnerabilities runs a failed image scan through the webhook processor, with a
// vulnerability fixed in fixedInVersion, and returns the values it emits.
func streamedVulnerabilities(t *testing.T, fixedInVersion string) []source.Data {
	t.Helper()

	result := resultResponse{Result: resultData{
		Type:                    dockerImageResultType,
		Metadata:                resultMetadata{PullString: mappingTestImage},
		PolicyEvaluationsResult: failedPolicyResult,
		Packages: []resultPackage{{Vulns: []map[string]any{{
			"name":            "CVE-2026-0001",
			"severity":        map[string]any{"value": "critical", "sourceName": "nvd"},
			"cvssScore":       map[string]any{"sourceName": "nvd", "value": map[string]any{"score": 9.8, "vector": "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", "version": "3.1"}},
			"publicationDate": "2026-05-04T00:00:00Z",
			"solutionDate":    "2026-06-01T00:00:00Z",
			"exploitable":     true,
			"fixedInVersion":  fixedInVersion,
		}}}},
	}}
	client := newTestVulnerabilityClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))

	body := []byte(`{"timestamp": 1790000000000000, "event": {"id": "Pipeline Failure Alerts", "url": "https://secure.example.com/#/vulnerabilities/results/my-result/overview", "eventData": {"name": "Pipeline Failure Alerts", "status": "failed"}}}`)
	processor := &vulnerabilityEventProcessor{}
	data, err := processor.process(t.Context(), client, map[string]source.MappingExtras{vulnerabilityType: {}}, body)
	require.NoError(t, err)
	return data
}

func TestVulnerabilitiesMappingSync(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)
	items := syncedVulnerabilities(t)
	require.Len(t, items, 2)

	testCases := map[string]struct {
		values   map[string]any
		name     string
		expected map[string]any
	}{
		"vulnerability with every field": {
			values: items[0],
			name:   "CVE-2026-1001",
			expected: map[string]any{
				"name":                       "CVE-2026-1001",
				"severity":                   "Critical",
				"cvssScore":                  9.8,
				"cvssSource":                 "nvd",
				"cvssVector":                 "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
				"cvssVersion":                "3.1",
				"createdAt":                  time.Date(2026, time.April, 3, 8, 0, 0, 0, time.UTC),
				"firstSeen":                  time.Date(2026, time.April, 3, 8, 0, 0, 0, time.UTC),
				"lastModified":               time.Date(2026, time.April, 10, 8, 0, 0, 0, time.UTC),
				"publicationDate":            time.Date(2026, time.April, 2, 0, 0, 0, 0, time.UTC),
				"fixDate":                    time.Date(2026, time.April, 5, 0, 0, 0, 0, time.UTC),
				"solutionDate":               time.Date(2026, time.April, 6, 0, 0, 0, 0, time.UTC),
				"fixedInVersion":             "3.0.15",
				"suggestedFix":               "3.0.15",
				"globalId":                   "my-global-id",
				"hasExploit":                 true,
				"hasFix":                     true,
				"hash":                       "my-hash",
				"inUse":                      true,
				"knownRansomwareCampaignUse": "Unknown",
				"namespace":                  []any{"my-namespace"},
				"packageInfo":                "openssl 3.0.13",
				"packageName":                "openssl",
				"packagePath":                "/usr/lib/libssl.so.3",
				"packageType":                "os",
				"packageVersion":             "3.0.13",
				"purl":                       "pkg:deb/debian/openssl@3.0.13",
			},
		},
		"vulnerability with only the fields without a default": {
			values: items[1],
			name:   "CVE-2026-1002",
			expected: map[string]any{
				"name":                       "CVE-2026-1002",
				"severity":                   "Low",
				"cvssScore":                  3.1,
				"cvssSource":                 "nvd",
				"cvssVector":                 "CVSS:3.1/AV:N/AC:H/PR:N/UI:R/S:U/C:L/I:N/A:N",
				"cvssVersion":                "3.1",
				"createdAt":                  "",
				"firstSeen":                  "",
				"lastModified":               "",
				"publicationDate":            "",
				"fixDate":                    "",
				"solutionDate":               "",
				"fixedInVersion":             "",
				"suggestedFix":               "",
				"globalId":                   "",
				"hasExploit":                 "",
				"hasFix":                     false,
				"hash":                       "",
				"inUse":                      nil,
				"knownRansomwareCampaignUse": nil,
				"namespace":                  []any{},
				"packageInfo":                "",
				"packageName":                "",
				"packagePath":                "",
				"packageType":                "",
				"packageVersion":             "",
				"purl":                       "",
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			output, extras, err := m.ApplyTemplates(test.values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Equal(t, sysdigHash(test.name), output.Identifier)
			require.Equal(t, map[string]any{"title": test.name}, output.Metadata)
			require.Equal(t, test.expected, output.Spec)
			require.Equal(t, []mapper.ExtraMappedData{affectsImage(test.name, mappingTestImage)}, extras)
		})
	}
}

func TestVulnerabilitiesMappingWebhook(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)
	data := streamedVulnerabilities(t, "3.0.14")
	require.Len(t, data, 1)
	require.Equal(t, source.DataOperationUpsert, data[0].Operation)

	output, extras, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
	require.NoError(t, err)
	require.Equal(t, sysdigHash("CVE-2026-0001"), output.Identifier)
	require.Equal(t, map[string]any{"title": "CVE-2026-0001"}, output.Metadata)
	require.Equal(t, "critical", output.Spec["severity"])
	require.InDelta(t, 9.8, output.Spec["cvssScore"], 0)
	require.Equal(t, "nvd", output.Spec["cvssSource"])
	require.Equal(t, "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", output.Spec["cvssVector"])
	require.Equal(t, "3.1", output.Spec["cvssVersion"])
	require.Equal(t, time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC), output.Spec["publicationDate"])
	require.Equal(t, time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC), output.Spec["solutionDate"])
	require.Equal(t, "3.0.14", output.Spec["fixedInVersion"])
	// the scan result carries no package details: the mapping falls back to its defaults
	require.Empty(t, output.Spec["packageName"])
	require.Equal(t, []any{}, output.Spec["namespace"])
	require.Equal(t, []mapper.ExtraMappedData{affectsImage("CVE-2026-0001", mappingTestImage)}, extras)
}

func TestVulnerabilitiesMappingWebhookExploit(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)
	data := streamedVulnerabilities(t, "3.0.14")
	require.Len(t, data, 1)

	output, _, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
	require.NoError(t, err)
	require.Equal(t, true, output.Spec["hasExploit"])
}

func TestVulnerabilitiesMappingWebhookHasFix(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)

	testCases := map[string]struct {
		fixedInVersion string
		expected       bool
	}{
		"a vulnerability fixed in a version has a fix":   {fixedInVersion: "3.0.14", expected: true},
		"a vulnerability fixed in no version has no fix": {fixedInVersion: "", expected: false},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			data := streamedVulnerabilities(t, test.fixedInVersion)
			require.Len(t, data, 1)

			output, _, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Equal(t, test.expected, output.Spec["hasFix"])
			require.Equal(t, test.fixedInVersion, output.Spec["fixedInVersion"])
		})
	}
}

func TestVulnerabilitiesMappingSyncHasFix(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)

	testCases := map[string]struct {
		hasFix   any
		expected any
	}{
		"a hasFix false wins over the version it is fixed in":      {hasFix: false, expected: false},
		"a hasFix true is kept":                                    {hasFix: true, expected: true},
		"a null hasFix is derived from the version it is fixed in": {hasFix: nil, expected: true},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			item := syncedVulnerabilities(t)[0]
			vulnerability, ok := item["vuln"].(map[string]any)
			require.True(t, ok)
			vulnerability["hasFix"] = test.hasFix

			output, _, err := m.ApplyTemplates(item, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Equal(t, test.expected, output.Spec["hasFix"])
		})
	}
}

func TestVulnerabilitiesMappingVersionLikeValues(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)

	for _, value := range []string{"1.10", "2", "2024-01-01", "true", "1e5"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			item := syncedVulnerabilities(t)[0]
			vulnerability, ok := item["vuln"].(map[string]any)
			require.True(t, ok)
			for _, field := range stringFields {
				vulnerability[field] = value
			}

			output, _, err := m.ApplyTemplates(item, mapper.ParentItemInfo{})
			require.NoError(t, err)
			for _, field := range stringFields {
				assert.Equal(t, value, output.Spec[field], field)
			}
		})
	}
}

func TestVulnerabilitiesMappingNullValues(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)
	item := syncedVulnerabilities(t)[0]
	vulnerability, ok := item["vuln"].(map[string]any)
	require.True(t, ok)
	for _, field := range stringFields {
		vulnerability[field] = nil
	}

	output, _, err := m.ApplyTemplates(item, mapper.ParentItemInfo{})
	require.NoError(t, err)
	for _, field := range stringFields {
		assert.IsType(t, "", output.Spec[field], field)
		assert.Empty(t, output.Spec[field], field)
	}
	// the hasFix the item carries is kept, whatever fixedInVersion holds
	require.Equal(t, true, output.Spec["hasFix"])
}

// booleanFlagFields are the vulnerability fields the mapping renders as a boolean or null.
var booleanFlagFields = []string{"inUse", "knownRansomwareCampaignUse"}

func TestVulnerabilitiesMappingBooleanFlags(t *testing.T) {
	t.Parallel()

	m := loadVulnerabilitiesMapper(t)

	testCases := map[string]struct {
		value    any
		omit     bool
		expected any
	}{
		"true":       {value: true, expected: true},
		"false":      {value: false, expected: false},
		"missing":    {omit: true, expected: nil},
		"null value": {value: nil, expected: nil},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			item := syncedVulnerabilities(t)[0]
			vulnerability, ok := item["vuln"].(map[string]any)
			require.True(t, ok)
			for _, field := range booleanFlagFields {
				if test.omit {
					delete(vulnerability, field)
					continue
				}
				vulnerability[field] = test.value
			}

			output, _, err := m.ApplyTemplates(item, mapper.ParentItemInfo{})
			require.NoError(t, err)
			for _, field := range booleanFlagFields {
				require.Contains(t, output.Spec, field)
				assert.IsType(t, test.expected, output.Spec[field], field)
				assert.Equal(t, test.expected, output.Spec[field], field)
			}
		})
	}

	t.Run("a webhook scan result carries neither flag", func(t *testing.T) {
		t.Parallel()

		data := streamedVulnerabilities(t, "3.0.14")
		require.Len(t, data, 1)

		output, _, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		for _, field := range booleanFlagFields {
			require.Contains(t, output.Spec, field)
			assert.Nil(t, output.Spec[field], field)
		}
	})
}
