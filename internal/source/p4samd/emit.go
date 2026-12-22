// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"slices"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// emitFunc passes one item, or its deletion, on to the pipeline, giving up when ctx is done.
type emitFunc func(ctx context.Context, data source.Data) error

// sendTo returns the function that pushes onto results.
func sendTo(results chan<- source.Data) emitFunc {
	return func(ctx context.Context, data source.Data) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case results <- data:
			return nil
		}
	}
}

// emit sends the requested types: the items first, then the relationships between them.
func (p *productSync) emit(ctx context.Context) error {
	if err := p.send(ctx, productType, p.product.productValues()); err != nil {
		return err
	}

	for _, emitItems := range []func(context.Context) error{
		p.emitSoftwareItems,
		p.emitRequirements,
		p.emitRisks,
		p.emitControlMeasures,
		p.emitTestCases,
		p.emitFindings,
		p.emitSboms,
		p.emitDocuments,
		p.emitRequirementParents,
		p.emitTraceLinks,
	} {
		if err := emitItems(ctx); err != nil {
			return err
		}
	}
	return nil
}

// send emits one upsert, giving up when ctx is done. A type that is not requested is dropped.
func (p *productSync) send(ctx context.Context, dataType string, values map[string]any) error {
	if !p.wants(dataType) {
		return nil
	}
	generic, err := genericValues(values)
	if err != nil {
		return err
	}

	return p.emitData(ctx, source.Data{
		Type:      dataType,
		Operation: source.DataOperationUpsert,
		Values:    generic,
		Time:      p.readAt,
	})
}

// emitAll sends the values of every item when dataType is requested.
func emitAll[T any](ctx context.Context, p *productSync, dataType string, items []T, valuesOf func(T) map[string]any) error {
	if !p.wants(dataType) {
		return nil
	}

	for _, item := range items {
		if err := p.send(ctx, dataType, valuesOf(item)); err != nil {
			return err
		}
	}
	return nil
}

// emitSoftwareItems sends the software items, each part of its parent or, at the root, of the
// product.
func (p *productSync) emitSoftwareItems(ctx context.Context) error {
	return emitAll(ctx, p, softwareItemType, p.softwareItems, func(item softwareItem) map[string]any {
		container := p.product.productRef()
		if item.ParentID != nil {
			container = p.softwareItemRef(*item.ParentID)
		}
		return p.product.softwareItemValues(item, container)
	})
}

// softwareItemRef returns the reference to the software item with id, nil when it was not read.
func (p *productSync) softwareItemRef(id string) *itemRef {
	ref := itemRef{kind: kindSoftwareItem, id: id}
	if !p.inventory.has(ref) {
		return nil
	}
	return &ref
}

// emitRequirements sends the requirements.
func (p *productSync) emitRequirements(ctx context.Context) error {
	return emitAll(ctx, p, requirementType, p.requirements, p.product.requirementValues)
}

// emitRisks sends the risks.
func (p *productSync) emitRisks(ctx context.Context) error {
	return emitAll(ctx, p, riskType, p.risks, p.product.riskValues)
}

// emitControlMeasures sends the control measures, each part of its risk.
func (p *productSync) emitControlMeasures(ctx context.Context) error {
	risks := make(map[string]risk, len(p.risks))
	for _, item := range p.risks {
		risks[item.ID] = item
	}
	return emitAll(ctx, p, controlMeasureType, p.controlMeasures, func(item controlMeasure) map[string]any {
		return p.product.controlMeasureValues(item, risks[item.RiskID])
	})
}

// emitTestCases sends the test cases in scope.
func (p *productSync) emitTestCases(ctx context.Context) error {
	return emitAll(ctx, p, testCaseType, p.testCases, p.product.testCaseValues)
}

// emitFindings sends the vulnerability findings.
func (p *productSync) emitFindings(ctx context.Context) error {
	return emitAll(ctx, p, findingType, p.findings, func(item finding) map[string]any {
		return p.product.findingValues(item, p.softwareItemRef(item.SoftwareItemID))
	})
}

// emitSboms sends the current SBOMs.
func (p *productSync) emitSboms(ctx context.Context) error {
	return emitAll(ctx, p, sbomType, p.sboms, func(sbom owned[sbomScan]) map[string]any {
		return p.product.sbomValues(sbom.item, sbom.owner)
	})
}

// emitDocuments sends the generated documents and the design files.
func (p *productSync) emitDocuments(ctx context.Context) error {
	if err := emitAll(ctx, p, documentType, p.documents, p.product.generatedDocumentValues); err != nil {
		return err
	}
	return emitAll(ctx, p, documentType, p.designFiles, func(file owned[designFile]) map[string]any {
		return p.product.designFileValues(file.item, file.owner)
	})
}

// emitRequirementParents sends the relationship between every requirement and its parent.
func (p *productSync) emitRequirementParents(ctx context.Context) error {
	children := make([]requirement, 0, len(p.inventory.parents))
	for _, item := range p.requirements {
		if _, hasParent := p.inventory.parents[item.ID]; hasParent {
			children = append(children, item)
		}
	}
	return emitAll(ctx, p, requirementParentType, children, func(item requirement) map[string]any {
		return requirementParentValues(item.ID, p.inventory.parents[item.ID])
	})
}

// emitTraceLinks sends the trace links between the synced items.
func (p *productSync) emitTraceLinks(ctx context.Context) error {
	links, unknown := p.inventory.resolveLinks(p.links)
	for _, linkType := range unknown {
		logger.FromContext(ctx).WithName(loggerName).Warn("skipping the trace links of an unknown type", "product", p.productID(), "linkType", linkType)
	}
	if p.testLinksOnly {
		links = slices.DeleteFunc(links, func(link traceLink) bool {
			return link.source.kind != kindTestCase && link.target.kind != kindTestCase
		})
	}
	return emitAll(ctx, p, traceLinkType, links, traceLinkValues)
}
