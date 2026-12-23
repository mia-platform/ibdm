// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
)

func TestGCPDNSZoneMapping(t *testing.T) {
	t.Parallel()

	assertGCPMapping(t, "dnszones", "dns.googleapis.com/ManagedZone", "dnszones", map[string]gcpRenderCase{
		"public zone": {
			fixture:            "managedzone-public.yaml",
			expectedIdentifier: "123456789012-1111222233334444555",
			expectedTitle:      "example-zone",
			expectedSpec: map[string]any{
				"name":              "example-zone",
				"id":                "1111222233334444555",
				"dnsName":           "example.com.",
				"description":       "The public example DNS",
				"visibility":        "public",
				"nameServers":       []any{"ns-cloud-a1.googledomains.com.", "ns-cloud-a2.googledomains.com."},
				"dnssecState":       "on",
				"privateNetworks":   []any{},
				"forwardingEnabled": false,
				"peeringEnabled":    false,
				"creationTime":      "2024-11-20T13:55:03.069Z",
				"location":          "global",
				"labels":            map[string]any{"area": "network", "environment": "public"},
			},
		},
		"private zone without description, labels and dnssec": {
			fixture:            "managedzone-private.yaml",
			expectedIdentifier: "123456789012-6666777788889999000",
			expectedTitle:      "internal-zone",
			expectedSpec: map[string]any{
				"name":              "internal-zone",
				"id":                "6666777788889999000",
				"dnsName":           "internal.example.com.",
				"description":       "",
				"visibility":        "private",
				"nameServers":       []any{},
				"dnssecState":       "off",
				"privateNetworks":   []any{"projects/example-network-host/global/networks/my-network"},
				"forwardingEnabled": true,
				"peeringEnabled":    false,
				"creationTime":      "2025-01-10T09:00:00.000Z",
				"location":          "global",
				"labels":            map[string]any{},
			},
		},
	})
}

const dnsZoneIdentifier = "123456789012-1111222233334444555"

func TestGCPDNSRecordSetMapping(t *testing.T) {
	t.Parallel()

	recordSetURN := func(assetName string) string { return gcpURN("DnsRecordSet", gcpHash(assetName)) }
	const assetPrefix = "//dns.googleapis.com/projects/123456789012/locations/global/managedZones/1111222233334444555/rrsets/"

	assertGCPMapping(t, "dnsrecordsets", "dns.googleapis.com/ResourceRecordSet", "dnsrecordsets", map[string]gcpRenderCase{
		"a record": {
			fixture:            "recordset-a.yaml",
			expectedIdentifier: gcpHash(assetPrefix + "git.example.com./A"),
			expectedTitle:      "git.example.com",
			expectedSpec: map[string]any{
				"name":          "git.example.com.",
				"type":          "A",
				"ttl":           3600,
				"rrdatas":       []any{"203.0.113.50"},
				"routingPolicy": map[string]any{},
				"zoneId":        "1111222233334444555",
				"location":      "global",
			},
			expectedExtras: []mapper.ExtraMappedData{
				gcpRelationship(recordSetURN(assetPrefix+"git.example.com./A"), relationshipPartOf, gcpURN("DnsZone", dnsZoneIdentifier)),
			},
		},
		"wildcard txt record whose name and data are not plain yaml": {
			fixture:            "recordset-wildcard-txt.yaml",
			expectedIdentifier: gcpHash(assetPrefix + "*.example.com./TXT"),
			expectedTitle:      "*.example.com",
			expectedSpec: map[string]any{
				"name":          "*.example.com.",
				"type":          "TXT",
				"ttl":           300,
				"rrdatas":       []any{`"v=spf1 include:_spf.example.com ~all"`, `"second: value"`},
				"routingPolicy": map[string]any{},
				"zoneId":        "1111222233334444555",
				"location":      "global",
			},
			expectedExtras: []mapper.ExtraMappedData{
				gcpRelationship(recordSetURN(assetPrefix+"*.example.com./TXT"), relationshipPartOf, gcpURN("DnsZone", dnsZoneIdentifier)),
			},
		},
		"record set with a routing policy and no data": {
			fixture:            "recordset-routing.yaml",
			expectedIdentifier: gcpHash(assetPrefix + "lb.example.com./A"),
			expectedTitle:      "lb.example.com",
			expectedSpec: map[string]any{
				"name":    "lb.example.com.",
				"type":    "A",
				"ttl":     60,
				"rrdatas": []any{},
				"routingPolicy": map[string]any{
					"wrr": map[string]any{
						"items": []any{
							map[string]any{"rrdatas": []any{"203.0.113.60"}, "weight": 1},
							map[string]any{"rrdatas": []any{"203.0.113.61"}, "weight": 2},
						},
					},
				},
				"zoneId":   "1111222233334444555",
				"location": "global",
			},
			expectedExtras: []mapper.ExtraMappedData{
				gcpRelationship(recordSetURN(assetPrefix+"lb.example.com./A"), relationshipPartOf, gcpURN("DnsZone", dnsZoneIdentifier)),
			},
		},
	})
}

// TestGCPDNSRecordSetRelatesToTheZoneIdentifier checks the join between the two DNS mappings: the zone item is
// written under the identifier the relationship of its record sets points at, although a record set only knows
// the project number and the numeric id of its zone.
func TestGCPDNSRecordSetRelatesToTheZoneIdentifier(t *testing.T) {
	t.Parallel()

	zoneMapper, _ := loadGCPMapper(t, "dnszones")
	zoneOutput, _, err := zoneMapper.ApplyTemplates(loadGCPFixture(t, "managedzone-public.yaml"), mapper.ParentItemInfo{})
	require.NoError(t, err)
	require.Equal(t, dnsZoneIdentifier, zoneOutput.Identifier)

	recordSetMapper, _ := loadGCPMapper(t, "dnsrecordsets")
	_, extras, err := recordSetMapper.ApplyTemplates(loadGCPFixture(t, "recordset-a.yaml"), mapper.ParentItemInfo{})
	require.NoError(t, err)
	require.Len(t, extras, 1)
	require.Equal(t, gcpURN("DnsZone", zoneOutput.Identifier), extras[0].Spec["targetRef"])
}
