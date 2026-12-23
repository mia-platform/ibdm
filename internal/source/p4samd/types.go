// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import "encoding/json"

// The structs of this file declare only the fields the source is allowed to forward. P4SaMD always
// returns the long regulated texts and the names of people too: a field that is not declared here
// is dropped while decoding, so neither the bundled mappings nor a custom one can write it.
//
// Never add descriptions, rationales, hazards, harms, preconditions, steps, expected results,
// failure messages, advisory texts or user names. The display names of the trace links are left out
// as well: for a control measure they hold part of its description.

const (
	// requirementItemType marks the rows of the requirement list that are requirements: the
	// others are the sections that group them.
	requirementItemType = "requirement"
	// soupItemType marks the software items of unknown provenance.
	soupItemType = "soup"
	// parentLinkOrigin marks the trace links P4SaMD derives from the requirement tree.
	parentLinkOrigin = "parent"
)

// versioned is an item read by id, with the version it belongs to. The version is kept apart from
// the item because it is not forwarded.
type versioned[T any] struct {
	item      T
	versionID string
}

// UnmarshalJSON implements json.Unmarshaler.
func (v *versioned[T]) UnmarshalJSON(data []byte) error {
	var version struct {
		VersionID string `json:"versionId"`
	}
	if err := json.Unmarshal(data, &version); err != nil {
		return err
	}
	v.versionID = version.VersionID
	return json.Unmarshal(data, &v.item)
}

// stringList is a list of strings that is never null in the values.
type stringList []string

// MarshalJSON implements json.Marshaler.
func (l stringList) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]string(l))
}

// projectRef is a row of the product list: the rest of the product is read by id.
type projectRef struct {
	ID string `json:"id"`
}

func (p projectRef) entityID() string { return p.ID }

// project is a product.
type project struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	DisplayName          string          `json:"display_name"` //nolint:tagliatelle // name set by the API
	Type                 *string         `json:"type"`
	Status               string          `json:"status"`
	Classification       *string         `json:"classification"`
	TargetMarketRegion   *string         `json:"target_market_region"`  //nolint:tagliatelle // name set by the API
	RegulatoryFrameworks stringList      `json:"regulatory_frameworks"` //nolint:tagliatelle // name set by the API
	ComplianceStatus     *string         `json:"compliance_status"`     //nolint:tagliatelle // name set by the API
	ActiveVersion        *projectVersion `json:"active_version"`        //nolint:tagliatelle // name set by the API
	CreatedAt            *string         `json:"created_at"`            //nolint:tagliatelle // name set by the API
	UpdatedAt            *string         `json:"updated_at"`            //nolint:tagliatelle // name set by the API
}

// projectVersion is a version of a product.
type projectVersion struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

// releaseNames holds the names of the releases an item belongs to. P4SaMD returns them as objects.
type releaseNames []string

// UnmarshalJSON implements json.Unmarshaler.
func (n *releaseNames) UnmarshalJSON(data []byte) error {
	var versions []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &versions); err != nil {
		return err
	}

	*n = make(releaseNames, 0, len(versions))
	for _, version := range versions {
		// P4SaMD can leave the name empty in the details of a risk.
		if version.Name != "" {
			*n = append(*n, version.Name)
		}
	}
	return nil
}

// MarshalJSON implements json.Marshaler.
func (n releaseNames) MarshalJSON() ([]byte, error) {
	return stringList(n).MarshalJSON()
}

// requirement is a row of the requirement list.
type requirement struct {
	ID              string       `json:"id"`
	DisplayID       string       `json:"displayId"`
	ExternalKey     *string      `json:"externalKey"`
	ItemType        string       `json:"itemType"`
	ReqType         *string      `json:"reqType"`
	ReqLevel        *string      `json:"reqLevel"`
	Title           string       `json:"title"`
	Priority        *string      `json:"priority"`
	Status          string       `json:"status"`
	QualityScore    *string      `json:"qualityScore"`
	Labels          stringList   `json:"labels"`
	ParentID        *string      `json:"parentId"`
	ReleaseVersions releaseNames `json:"releaseVersions"`
	CreatedAt       *string      `json:"createdAt"`
	UpdatedAt       *string      `json:"updatedAt"`
}

func (r requirement) entityID() string { return r.ID }

// risk is a risk, or a row of the risk list, which leaves some of the fields out.
type risk struct {
	ID                  string       `json:"id"`
	DisplayID           string       `json:"displayId"`
	Title               string       `json:"title"`
	HarmCategory        *string      `json:"harmCategory"`
	InitialSeverity     *string      `json:"initialSeverity"`
	InitialProbability  *string      `json:"initialProbability"`
	InitialRiskLevel    *string      `json:"initialRiskLevel"`
	ResidualSeverity    *string      `json:"residualSeverity"`
	ResidualProbability *string      `json:"residualProbability"`
	ResidualRiskLevel   *string      `json:"residualRiskLevel"`
	Status              string       `json:"status"`
	ReleaseVersions     releaseNames `json:"releaseVersions"`
	CreatedAt           *string      `json:"createdAt"`
	UpdatedAt           *string      `json:"updatedAt"`
}

func (r risk) entityID() string { return r.ID }

// controlMeasure is a control measure of a risk. It has neither a title nor a display id.
type controlMeasure struct {
	ID        string  `json:"id"`
	RiskID    string  `json:"riskId"`
	Type      *string `json:"type"`
	Status    string  `json:"status"`
	Verified  bool    `json:"verified"`
	CreatedAt *string `json:"createdAt"`
	UpdatedAt *string `json:"updatedAt"`
}

// testCase is a test case.
type testCase struct {
	ID            string     `json:"id"`
	TestKey       string     `json:"testKey"`
	ExternalID    *string    `json:"externalId"`
	Title         string     `json:"title"`
	TestLevel     *string    `json:"testLevel"`
	TestType      *string    `json:"testType"`
	ExecutionMode *string    `json:"executionMode"`
	Status        string     `json:"status"`
	Regression    bool       `json:"regression"`
	Removed       bool       `json:"removed"`
	Tags          stringList `json:"tags"`
	LatestResult  *struct {
		Result *string `json:"result"`
	} `json:"latestResult"`
	CreatedAt *string `json:"createdAt"`
	UpdatedAt *string `json:"updatedAt"`
}

// testCaseRow is a row of the test case list: a test case with its links.
type testCaseRow struct {
	testCase

	Links []struct {
		TargetType string `json:"targetType"`
		TargetID   string `json:"targetId"`
	} `json:"links"`
}

func (t testCaseRow) entityID() string { return t.ID }

// softwareItem is an element of the software architecture, or a SOUP.
type softwareItem struct {
	ID                     string     `json:"id"`
	ParentID               *string    `json:"parentId"`
	Name                   string     `json:"name"`
	ItemType               string     `json:"itemType"`
	SafetyClass            *string    `json:"safetyClass"`
	SecurityClassification *string    `json:"securityClassification"`
	Version                *string    `json:"version"`
	Manufacturer           *string    `json:"manufacturer"`
	License                *string    `json:"license"`
	Tags                   stringList `json:"tags"`
	Status                 string     `json:"status"`
	VersionID              *string    `json:"versionId"`
	DesignFileCount        int        `json:"designFileCount"`
	GitRepositoryURL       *string    `json:"gitRepositoryUrl"`
	Completeness           *struct {
		MissingFields stringList `json:"missingFields"`
		InvalidFields stringList `json:"invalidFields"`
	} `json:"completeness"`
	CreatedAt *string `json:"createdAt"`
	UpdatedAt *string `json:"updatedAt"`
}

// finding is a vulnerability finding of a software item.
type finding struct {
	ID                  string     `json:"id"`
	SoftwareItemID      string     `json:"softwareItemId"`
	GitRef              *string    `json:"gitRef"`
	Source              *string    `json:"source"`
	AdvisoryID          *string    `json:"advisoryId"`
	Aliases             stringList `json:"aliases"`
	Severity            *string    `json:"severity"`
	CvssScore           *float64   `json:"cvssScore"`
	CvssVector          *string    `json:"cvssVector"`
	ComponentCoordinate *string    `json:"componentCoordinate"`
	ComponentName       *string    `json:"componentName"`
	ComponentVersion    *string    `json:"componentVersion"`
	PackageManager      *string    `json:"packageManager"`
	Depth               *string    `json:"depth"`
	FixedVersion        *string    `json:"fixedVersion"`
	Status              string     `json:"status"`
	FirstDetectedAt     *string    `json:"firstDetectedAt"`
	LastDetectedAt      *string    `json:"lastDetectedAt"`
	ResolvedAt          *string    `json:"resolvedAt"`
}

func (f finding) entityID() string { return f.ID }

// sbomHistory is the part of the SBOM scan history of a software item that names the current scan
// of each git ref.
type sbomHistory struct {
	Refs []struct {
		LatestCompleted *sbomScan `json:"latestCompleted"`
	} `json:"refs"`
}

// sbomScan is a completed SBOM scan of a software item.
type sbomScan struct {
	ID             string  `json:"id"`
	SoftwareItemID string  `json:"softwareItemId"`
	SourceType     *string `json:"sourceType"`
	Status         string  `json:"status"`
	Format         *string `json:"format"`
	GitRef         *string `json:"gitRef"`
	GitCommit      *string `json:"gitCommit"`
	ComponentCount *int    `json:"componentCount"`
	CompletedAt    *string `json:"completedAt"`
	CreatedAt      *string `json:"createdAt"`
}

// generatedDocument is a document P4SaMD generated from a template.
type generatedDocument struct {
	ID               string  `json:"id"`
	TemplateName     *string `json:"templateName"`
	TemplateRevision *int    `json:"templateRevision"`
	SystemVersionID  string  `json:"systemVersionId"`
	Format           *string `json:"format"`
	Name             string  `json:"name"`
	ByteSize         *int64  `json:"byteSize"`
	CreatedAt        *string `json:"createdAt"`
}

func (d generatedDocument) entityID() string { return d.ID }

// designFile is a design file attached to a software item.
type designFile struct {
	ID         string  `json:"id"`
	FileName   string  `json:"fileName"`
	FileType   *string `json:"fileType"`
	FileSize   *int64  `json:"fileSize"`
	UploadedAt *string `json:"uploadedAt"`
}

// linkPage is one page of the trace link export.
type linkPage struct {
	Items      []traceabilityLink `json:"items"`
	NextCursor *string            `json:"nextCursor"`
}

// traceabilityLink is a trace link as P4SaMD stores it: item, link type, target.
type traceabilityLink struct {
	ItemID     string `json:"itemId"`
	ItemType   string `json:"itemType"`
	TargetID   string `json:"targetId"`
	TargetType string `json:"targetType"`
	LinkType   string `json:"linkType"`
	Origin     string `json:"origin"`
}
