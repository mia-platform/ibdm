// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"github.com/mia-platform/ibdm/internal/destination/catalog"
)

// Types of the destination block.
const (
	// DestinationTypeCatalog sends the items to the Mia-Platform Catalog.
	DestinationTypeCatalog = "catalog"
	// DestinationTypeStdout writes the items to the standard output.
	DestinationTypeStdout = "stdout"
)

// Destination is the destination block: the Mia-Platform Catalog or the standard output. The
// fields of the embedded catalog.Config apply to the Catalog only.
type Destination struct {
	catalog.Config

	// Type is DestinationTypeCatalog or DestinationTypeStdout.
	Type string `json:"type"`
}

// defaultDestination returns the defaults of the destination block.
func defaultDestination() Destination {
	return Destination{Config: catalog.DefaultConfig()}
}

// validate checks the rules of the destination block the schema does not express.
func (d Destination) validate() error {
	if d.Type != DestinationTypeCatalog {
		return nil
	}
	return d.Validate()
}
