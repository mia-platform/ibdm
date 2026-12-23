// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// linkInventory returns an inventory with one item per kind, a second requirement whose parent is
// the first, and a SOUP. The finding was found in the software unit.
func linkInventory() *inventory {
	index := newInventory()
	index.add(kindRequirement, "parent")
	index.add(kindRequirement, "child")
	index.add(kindRisk, "risk")
	index.add(kindControlMeasure, "measure")
	index.add(kindTestCase, "test")
	index.add(kindSoftwareItem, "unit")
	index.add(kindSoftwareItem, "soup")
	index.add(kindFinding, "finding")
	index.parents["child"] = "parent"
	index.soups["soup"] = struct{}{}
	index.scanned["finding"] = "unit"
	return index
}

func TestResolveLinks(t *testing.T) {
	t.Parallel()

	link := func(itemType, itemID, linkType, targetType, targetID string) traceabilityLink {
		return traceabilityLink{ItemType: itemType, ItemID: itemID, LinkType: linkType, TargetType: targetType, TargetID: targetID, Origin: "link"}
	}
	relationship := func(source itemRef, linkType, relationshipType string, target itemRef) traceLink {
		return traceLink{source: source, target: target, linkType: linkType, relationshipType: relationshipType}
	}
	child := itemRef{kindRequirement, "child"}
	parent := itemRef{kindRequirement, "parent"}
	risk := itemRef{kindRisk, "risk"}
	measure := itemRef{kindControlMeasure, "measure"}
	test := itemRef{kindTestCase, "test"}
	unit := itemRef{kindSoftwareItem, "unit"}
	soup := itemRef{kindSoftwareItem, "soup"}
	found := itemRef{kindFinding, "finding"}

	testCases := map[string]struct {
		stored   []traceabilityLink
		expected []traceLink
		unknown  []string
	}{
		"every direct type": {
			stored: []traceabilityLink{
				link("test", "test", "verifies", "requirement", "child"),
				link("software_item", "unit", "implements", "requirement", "child"),
				link("control_measure", "measure", "mitigates", "risk", "risk"),
				link("vulnerability_finding", "finding", "causes", "risk", "risk"),
				link("requirement", "child", "specifies", "control_measure", "measure"),
				link("requirement", "child", "satisfies", "control_measure", "measure"),
				link("requirement", "child", "related_to", "risk", "risk"),
			},
			expected: []traceLink{
				relationship(test, "verifies", "verification", child),
				relationship(unit, "implements", "implementation", child),
				relationship(measure, "mitigates", "mitigation", risk),
				relationship(found, "causes", "cause", risk),
				relationship(child, "specifies", "specification", measure),
				relationship(child, "satisfies", "satisfaction", measure),
				relationship(child, "related_to", "association", risk),
			},
		},
		"every inverse type is turned around": {
			stored: []traceabilityLink{
				link("requirement", "child", "verified_by", "test", "test"),
				link("requirement", "child", "implemented_by", "software_item", "unit"),
				link("risk", "risk", "mitigated_by", "control_measure", "measure"),
				link("risk", "risk", "caused_by", "vulnerability_finding", "finding"),
				link("control_measure", "measure", "specified_by", "requirement", "child"),
				link("control_measure", "measure", "satisfied_by", "requirement", "child"),
			},
			expected: []traceLink{
				relationship(test, "verifies", "verification", child),
				relationship(unit, "implements", "implementation", child),
				relationship(measure, "mitigates", "mitigation", risk),
				relationship(found, "causes", "cause", risk),
				relationship(child, "specifies", "specification", measure),
				relationship(child, "satisfies", "satisfaction", measure),
			},
		},
		"the same fact stored twice is one relationship": {
			stored: []traceabilityLink{
				link("test", "test", "verifies", "requirement", "child"),
				link("requirement", "child", "verified_by", "test", "test"),
				link("requirement", "child", "related_to", "risk", "risk"),
				link("risk", "risk", "related_to", "requirement", "child"),
			},
			expected: []traceLink{
				relationship(test, "verifies", "verification", child),
				relationship(child, "related_to", "association", risk),
			},
		},
		"only a related_to link says that a finding affects a SOUP": {
			stored:   []traceabilityLink{link("software_item", "soup", "implements", "vulnerability_finding", "finding")},
			expected: []traceLink{relationship(soup, "implements", "implementation", found)},
		},
		"a finding affects a SOUP, whichever end stores the link": {
			stored: []traceabilityLink{
				link("vulnerability_finding", "finding", "related_to", "software_item", "soup"),
				link("software_item", "soup", "related_to", "vulnerability_finding", "finding"),
			},
			expected: []traceLink{relationship(found, "related_to", "affect", soup)},
		},
		"a finding is only related to a software item that is not a SOUP": {
			stored:   []traceabilityLink{link("vulnerability_finding", "finding", "related_to", "software_item", "unit")},
			expected: []traceLink{relationship(unit, "related_to", "association", found)},
		},
		"the requirement tree is not repeated": {
			stored: []traceabilityLink{
				{ItemType: "requirement", ItemID: "child", LinkType: "satisfies", TargetType: "requirement", TargetID: "parent", Origin: parentLinkOrigin},
				link("requirement", "child", "satisfies", "requirement", "parent"),
				link("requirement", "parent", "satisfied_by", "requirement", "child"),
				link("requirement", "parent", "satisfies", "requirement", "child"),
			},
			expected: []traceLink{relationship(parent, "satisfies", "satisfaction", child)},
		},
		"an end that was not read": {
			stored: []traceabilityLink{
				link("test", "gone", "verifies", "requirement", "child"),
				link("test", "test", "verifies", "requirement", "gone"),
				link("change_request", "change", "related_to", "risk", "risk"),
				link("requirement", "child", "related_to", "requirement", "child"),
			},
			expected: []traceLink{},
		},
		"unknown types are reported once, sorted": {
			stored: []traceabilityLink{
				link("requirement", "child", "supersedes", "requirement", "parent"),
				link("requirement", "child", "blocks", "requirement", "parent"),
				link("requirement", "parent", "supersedes", "requirement", "child"),
			},
			expected: []traceLink{},
			unknown:  []string{"blocks", "supersedes"},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			links, unknown := linkInventory().resolveLinks(test.stored)
			assert.Equal(t, test.expected, links)
			assert.Equal(t, test.unknown, unknown)
		})
	}
}
