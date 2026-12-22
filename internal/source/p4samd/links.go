// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"cmp"
	"maps"
	"slices"
)

// itemKind is the Catalog kind of an item. The identifier of an item is its kind in lower case,
// a dash and its P4SaMD id.
type itemKind string

const (
	kindProduct        itemKind = "Product"
	kindRequirement    itemKind = "Requirement"
	kindRisk           itemKind = "Risk"
	kindControlMeasure itemKind = "ControlMeasure"
	kindTestCase       itemKind = "TestCase"
	kindSoftwareItem   itemKind = "SoftwareItem"
	kindFinding        itemKind = "VulnerabilityFinding"
)

const (
	linkSatisfies = "satisfies"
	linkRelatedTo = "related_to"

	// affectRelationship is the type of the relationship between a finding and a SOUP. P4SaMD
	// records it as a generic related_to.
	affectRelationship = "affect"
)

var (
	// linkItemKinds maps the item types of the trace links to the kind of their items. Change
	// requests are missing: P4SaMD has no API to read them.
	linkItemKinds = map[string]itemKind{
		"requirement":           kindRequirement,
		"risk":                  kindRisk,
		"control_measure":       kindControlMeasure,
		"test":                  kindTestCase,
		"software_item":         kindSoftwareItem,
		"vulnerability_finding": kindFinding,
	}

	// inverseLinkTypes maps the link types that read from target to item to the type that states
	// the same fact from item to target.
	inverseLinkTypes = map[string]string{
		"implemented_by": "implements",
		"mitigated_by":   "mitigates",
		"verified_by":    "verifies",
		"satisfied_by":   linkSatisfies,
		"caused_by":      "causes",
		"specified_by":   "specifies",
	}

	// relationshipTypes maps the link types to the name of the Catalog relationship type, in the
	// mia-platform.eu domain. A link type that is not here is skipped: any fallback would state
	// something false about a regulated product.
	relationshipTypes = map[string]string{
		"implements":  "implementation",
		"mitigates":   "mitigation",
		"verifies":    "verification",
		linkSatisfies: "satisfaction",
		"causes":      "cause",
		"specifies":   "specification",
		linkRelatedTo: "association",
	}
)

// itemRef points at an item of the Catalog.
type itemRef struct {
	kind itemKind
	id   string
}

// compare orders the references by kind, then by id.
func (r itemRef) compare(other itemRef) int {
	return cmp.Or(cmp.Compare(r.kind, other.kind), cmp.Compare(r.id, other.id))
}

// traceLink is a trace link in its canonical direction, so that a fact P4SaMD stores in two ways
// is one relationship.
type traceLink struct {
	source           itemRef
	target           itemRef
	linkType         string
	relationshipType string
}

// inventory holds what one product had when it was read, indexed to decide which relationships
// have both ends.
type inventory struct {
	// items holds every item that was read and is in scope.
	items map[itemRef]struct{}
	// parents maps a requirement to its parent requirement.
	parents map[string]string
	// soups holds the ids of the software items that are SOUPs.
	soups map[string]struct{}
	// scanned maps a finding to the software item it was found in.
	scanned map[string]string
}

// newInventory returns an empty inventory.
func newInventory() *inventory {
	return &inventory{
		items:   make(map[itemRef]struct{}),
		parents: make(map[string]string),
		soups:   make(map[string]struct{}),
		scanned: make(map[string]string),
	}
}

// add records the item with kind and id.
func (i *inventory) add(kind itemKind, id string) {
	i.items[itemRef{kind: kind, id: id}] = struct{}{}
}

// has reports whether the item was read and is in scope.
func (i *inventory) has(ref itemRef) bool {
	_, found := i.items[ref]
	return found
}

// resolveLinks turns the stored links into the relationships to write, without duplicates and in
// the order they are stored. It leaves out the links that:
//
//   - P4SaMD derives from the requirement tree, or that repeat it: the parent of a requirement is a
//     relationship of its own;
//   - have an end that is not in the inventory: P4SaMD can keep the links of deleted items;
//   - have an unknown type. Those types are returned, sorted, to be reported.
func (i *inventory) resolveLinks(stored []traceabilityLink) ([]traceLink, []string) {
	links := make([]traceLink, 0, len(stored))
	seen := make(map[traceLink]struct{}, len(stored))
	unknown := make(map[string]struct{})

	for _, candidate := range stored {
		if candidate.Origin == parentLinkOrigin {
			continue
		}

		link, ok := i.canonicalLink(candidate)
		if !ok {
			unknown[candidate.LinkType] = struct{}{}
			continue
		}
		if link.source == link.target || !i.has(link.source) || !i.has(link.target) || i.repeatsParent(link) {
			continue
		}

		if _, duplicate := seen[link]; !duplicate {
			seen[link] = struct{}{}
			links = append(links, link)
		}
	}

	return links, slices.Sorted(maps.Keys(unknown))
}

// canonicalLink returns the relationship stored states, in its canonical direction. It reports
// false when the link type is unknown.
func (i *inventory) canonicalLink(stored traceabilityLink) (traceLink, bool) {
	link, known := canonicalForm(stored)
	if known && link.linkType == linkRelatedTo && i.affects(link.target, link.source) {
		return link.asAffect(), true
	}
	return link, known
}

// canonicalForm returns what stored states, in its canonical direction, whatever its ends are. It
// reports false when the link type is unknown.
func canonicalForm(stored traceabilityLink) (traceLink, bool) {
	link := traceLink{
		source:   itemRef{kind: linkItemKinds[stored.ItemType], id: stored.ItemID},
		target:   itemRef{kind: linkItemKinds[stored.TargetType], id: stored.TargetID},
		linkType: stored.LinkType,
	}

	if direct, inverse := inverseLinkTypes[link.linkType]; inverse {
		link.source, link.target = link.target, link.source
		link.linkType = direct
	}

	relationshipType, known := relationshipTypes[link.linkType]
	if !known {
		return traceLink{}, false
	}
	link.relationshipType = relationshipType

	if link.linkType == linkRelatedTo && link.source.compare(link.target) > 0 {
		// The link reads the same from both ends, so the order is fixed by kind and id.
		link.source, link.target = link.target, link.source
	}
	return link, true
}

// asAffect returns the relationship to write for a related_to link between a SOUP and a finding,
// given in its canonical form: the software item sorts first, but it is the finding that affects it.
func (l traceLink) asAffect() traceLink {
	l.source, l.target = l.target, l.source
	l.relationshipType = affectRelationship
	return l
}

// variants returns every relationship that l, in its canonical form, can have been written as. The
// type of the one between a finding and a software item depends on what they were at that time.
func (l traceLink) variants() []traceLink {
	if l.linkType == linkRelatedTo && l.source.kind == kindSoftwareItem && l.target.kind == kindFinding {
		return []traceLink{l, l.asAffect()}
	}
	return []traceLink{l}
}

// affects reports whether a link between the two says that the finding from is in the SOUP to. It is
// false for the item the finding was found in: that relationship is written with the finding, and
// the link remains a generic one.
func (i *inventory) affects(from, to itemRef) bool {
	if from.kind != kindFinding || to.kind != kindSoftwareItem {
		return false
	}
	_, soup := i.soups[to.id]
	return soup && i.scanned[from.id] != to.id
}

// repeatsParent reports whether link states again that a requirement satisfies its parent.
func (i *inventory) repeatsParent(link traceLink) bool {
	return link.linkType == linkSatisfies &&
		link.source.kind == kindRequirement && link.target.kind == kindRequirement &&
		i.parents[link.source.id] == link.target.id
}
