// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

const (
	pingEventType = "io.mia-care.p4samd.webhook.ping"

	operationCreated     = "created"
	operationUpdated     = "updated"
	operationDeleted     = "deleted"
	operationLinked      = "linked"
	operationUnlinked    = "unlinked"
	operationBulkChanged = "bulk_changed"

	// The entity types of the events. The first ones are also the item types of the trace links.
	entityRequirement    = "requirement"
	entityRisk           = "risk"
	entityControlMeasure = "control_measure"
	entityTest           = "test"
	entitySoftwareItem   = "software_item"
	entityFinding        = "vulnerability_finding"
	entitySbom           = "sbom"
	entityDocument       = "document"
	entityDesignFile     = "design_file"
	entityProject        = "project"
	entityVersion        = "version"
	entityLink           = "traceability_link"
	// entityChangeRequest is never synced: P4SaMD has no API to read the change requests.
	entityChangeRequest = "change_request"
)

// errInvalidEvent reports a signed delivery that is not an event of P4SaMD.
var errInvalidEvent = errors.New("invalid event")

// event is the CloudEvents envelope of a delivery. It tells what changed, never the new content.
type event struct {
	Type string    `json:"type"`
	Data eventData `json:"data"`
}

// eventData identifies what changed.
type eventData struct {
	ProjectID uuid.UUID `json:"projectId"`
	// VersionID is missing for what does not belong to a version.
	VersionID  *uuid.UUID  `json:"versionId"`
	EntityType string      `json:"entityType"`
	EntityID   uuid.UUID   `json:"entityId"`
	Operation  string      `json:"operation"`
	Link       *eventLink  `json:"link"`
	Scope      *eventScope `json:"scope"`
}

// eventLink is the trace link of a linked or unlinked event.
type eventLink struct {
	LinkType   string    `json:"linkType"`
	SourceType string    `json:"sourceType"`
	SourceID   uuid.UUID `json:"sourceId"`
	TargetType string    `json:"targetType"`
	TargetID   uuid.UUID `json:"targetId"`
}

// eventScope tells which entity types an operation on many entities changed.
type eventScope struct {
	EntityTypes []string `json:"entityTypes"`
}

// decodeEvent decodes the body of a delivery and checks that it has the ids its operation needs.
func decodeEvent(body []byte) (event, error) {
	var decoded event
	if err := json.Unmarshal(body, &decoded); err != nil {
		return event{}, fmt.Errorf("%w: %w", errInvalidEvent, err)
	}
	if decoded.Type == pingEventType {
		return decoded, nil
	}

	data := decoded.Data
	switch {
	case data.ProjectID == uuid.Nil:
		return event{}, fmt.Errorf("%w: no product id", errInvalidEvent)
	case data.EntityID == uuid.Nil:
		return event{}, fmt.Errorf("%w: no entity id", errInvalidEvent)
	case (data.Operation == operationLinked || data.Operation == operationUnlinked) && data.Link == nil:
		return event{}, fmt.Errorf("%w: no link", errInvalidEvent)
	case data.Operation == operationBulkChanged && data.Scope == nil:
		return event{}, fmt.Errorf("%w: no scope", errInvalidEvent)
	default:
		return decoded, nil
	}
}

// versionID returns the id of the version the entity belongs to, or an empty string.
func (d eventData) versionID() string {
	if d.VersionID == nil {
		return ""
	}
	return d.VersionID.String()
}

// stored returns the link in the form the API returns it.
func (l eventLink) stored() traceabilityLink {
	return traceabilityLink{
		ItemType:   l.SourceType,
		ItemID:     l.SourceID.String(),
		LinkType:   l.LinkType,
		TargetType: l.TargetType,
		TargetID:   l.TargetID.String(),
	}
}
