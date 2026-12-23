// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"encoding/json"
	"fmt"
	"net/url"
)

const (
	keyID        = "id"
	keyKind      = "kind"
	keyName      = "name"
	keyURL       = "url"
	keyProduct   = "product"
	keyVersion   = "version"
	keyContainer = "container"

	documentKindGenerated  = "generated"
	documentKindDesignFile = "design-file"
)

// productContext is what every item of a product carries: the product, its active version, and the
// address its pages are under.
type productContext struct {
	project   project
	version   projectVersion
	publicURL string
}

// pageURL returns the link to a page of the product. query can be nil.
func (p productContext) pageURL(query url.Values, segments ...string) string {
	page := joinPath(p.publicURL+"/products", append([]string{p.project.ID}, segments...)...)
	if len(query) > 0 {
		page += "?" + query.Encode()
	}
	return page
}

// riskURL returns the link to the page of a risk, which shows its control measures too.
func (p productContext) riskURL(id string) string {
	return p.pageURL(nil, "risk-analysis", id)
}

// productRef returns the reference to the product.
func (p productContext) productRef() *itemRef {
	return &itemRef{kind: kindProduct, id: p.project.ID}
}

// itemValues returns the values of an item under key, with its link, the product, the version and
// the container the item is part of. The container is nil when it is unknown.
func (p productContext) itemValues(key string, item any, page string, container *itemRef) map[string]any {
	values := map[string]any{
		key:          item,
		keyURL:       page,
		keyProduct:   map[string]any{keyID: p.project.ID, keyName: p.project.DisplayName},
		keyVersion:   map[string]any{keyID: p.version.ID, keyName: p.version.Name},
		keyContainer: nil,
	}
	if container != nil {
		values[keyContainer] = refValues(*container)
	}
	return values
}

// productValues returns the values of the product itself.
func (p productContext) productValues() map[string]any {
	return map[string]any{
		keyURL: p.pageURL(nil),
		keyProduct: map[string]any{
			keyID:                  p.project.ID,
			keyName:                p.project.Name,
			"displayName":          p.project.DisplayName,
			"type":                 p.project.Type,
			"status":               p.project.Status,
			"classification":       p.project.Classification,
			"targetMarketRegion":   p.project.TargetMarketRegion,
			"regulatoryFrameworks": p.project.RegulatoryFrameworks,
			"complianceStatus":     p.project.ComplianceStatus,
			"activeVersion":        p.project.ActiveVersion,
			"createdAt":            p.project.CreatedAt,
			"updatedAt":            p.project.UpdatedAt,
		},
	}
}

// requirementValues returns the values of a requirement.
func (p productContext) requirementValues(item requirement) map[string]any {
	return p.itemValues("requirement", item, p.pageURL(nil, "requirements", item.ID), p.productRef())
}

// riskValues returns the values of a risk.
func (p productContext) riskValues(item risk) map[string]any {
	return p.itemValues("risk", item, p.riskURL(item.ID), p.productRef())
}

// controlMeasureValues returns the values of a control measure of owner.
func (p productContext) controlMeasureValues(item controlMeasure, owner risk) map[string]any {
	values := p.itemValues("controlMeasure", item, p.riskURL(owner.ID), &itemRef{kind: kindRisk, id: owner.ID})
	values["risk"] = map[string]any{keyID: owner.ID, "displayId": owner.DisplayID}
	return values
}

// testCaseValues returns the values of a test case.
func (p productContext) testCaseValues(row testCaseRow) map[string]any {
	return p.itemValues("testCase", row.testCase, p.pageURL(nil, "verification", "tests", row.ID), p.productRef())
}

// softwareItemValues returns the values of a software item, part of container.
func (p productContext) softwareItemValues(item softwareItem, container *itemRef) map[string]any {
	item.GitRepositoryURL = publicRepositoryURL(item.GitRepositoryURL)
	return p.itemValues("softwareItem", item, p.pageURL(nil, "system-design", item.ID), container)
}

// findingValues returns the values of a vulnerability finding. container is the software item it
// was found in.
func (p productContext) findingValues(item finding, container *itemRef) map[string]any {
	return p.itemValues("finding", item, p.pageURL(url.Values{"finding": {item.ID}}, "security"), container)
}

// sbomValues returns the values of an SBOM of owner.
func (p productContext) sbomValues(item sbomScan, owner softwareItem) map[string]any {
	values := p.itemValues("sbom", item, p.pageURL(url.Values{"tab": {"sbom"}}, "system-design", owner.ID),
		&itemRef{kind: kindSoftwareItem, id: owner.ID})
	values["softwareItem"] = map[string]any{keyID: owner.ID, keyName: owner.Name}
	return values
}

// documentItem is the common form of the generated documents and of the design files.
type documentItem struct {
	ID               string  `json:"id"`
	Kind             string  `json:"kind"`
	Name             string  `json:"name"`
	Format           *string `json:"format"`
	SizeBytes        *int64  `json:"sizeBytes"`
	TemplateName     *string `json:"templateName"`
	TemplateRevision *int    `json:"templateRevision"`
	SoftwareItemID   *string `json:"softwareItemId"`
	CreatedAt        *string `json:"createdAt"`
}

// generatedDocumentValues returns the values of a document generated for the product.
func (p productContext) generatedDocumentValues(item generatedDocument) map[string]any {
	return p.itemValues("document", documentItem{
		ID:               item.ID,
		Kind:             documentKindGenerated,
		Name:             item.Name,
		Format:           item.Format,
		SizeBytes:        item.ByteSize,
		TemplateName:     item.TemplateName,
		TemplateRevision: item.TemplateRevision,
		CreatedAt:        item.CreatedAt,
	}, p.pageURL(nil, "documentation", "history"), p.productRef())
}

// designFileValues returns the values of a design file of owner.
func (p productContext) designFileValues(item designFile, owner softwareItem) map[string]any {
	return p.itemValues("document", documentItem{
		ID:             item.ID,
		Kind:           documentKindDesignFile,
		Name:           item.FileName,
		Format:         item.FileType,
		SizeBytes:      item.FileSize,
		SoftwareItemID: &owner.ID,
		CreatedAt:      item.UploadedAt,
	}, p.pageURL(url.Values{"fileId": {item.ID}}, "system-design", owner.ID, "design"), &itemRef{kind: kindSoftwareItem, id: owner.ID})
}

// requirementParentValues returns the values of the relationship between a requirement and its
// parent.
func requirementParentValues(childID, parentID string) map[string]any {
	return map[string]any{
		"requirement": map[string]any{keyID: childID},
		"parent":      map[string]any{keyID: parentID},
	}
}

// traceLinkValues returns the values of a trace link.
func traceLinkValues(link traceLink) map[string]any {
	return map[string]any{
		"linkType":         link.linkType,
		"relationshipType": link.relationshipType,
		"source":           refValues(link.source),
		"target":           refValues(link.target),
	}
}

// refValues returns the values of a reference.
func refValues(ref itemRef) map[string]any {
	return map[string]any{keyKind: string(ref.kind), keyID: ref.id}
}

// publicRepositoryURL returns the address of a repository without the parts that can carry a
// credential: the user information, the query and the fragment. A value without a host is dropped,
// since where its credentials are cannot be told.
func publicRepositoryURL(raw *string) *string {
	if raw == nil {
		return nil
	}

	parsed, err := url.Parse(*raw)
	if err != nil || parsed.Host == "" {
		return nil
	}
	clean := (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path, RawPath: parsed.RawPath}).String()
	return &clean
}

// genericValues converts values into the form the mapping templates read: maps keyed by the JSON
// names, numbers as float64 and null as nil.
func genericValues(values map[string]any) (map[string]any, error) {
	encoded, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encoding the values: %w", err)
	}

	var generic map[string]any
	if err := json.Unmarshal(encoded, &generic); err != nil {
		return nil, fmt.Errorf("decoding the values: %w", err)
	}
	return generic, nil
}
