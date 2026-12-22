// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	loggerName = "ibdm:source:p4samd"

	// The data types the source emits.
	productType           = "product"
	requirementType       = "requirement"
	riskType              = "risk"
	controlMeasureType    = "controlMeasure"
	testCaseType          = "testCase"
	softwareItemType      = "softwareItem"
	findingType           = "vulnerabilityFinding"
	sbomType              = "sbom"
	documentType          = "document"
	requirementParentType = "requirementParent"
	traceLinkType         = "traceLink"
)

var (
	// ErrP4SaMDSource wraps all errors originating from the P4SaMD source.
	ErrP4SaMDSource = errors.New("p4samd source")

	// timeSource is a package-level function for the current time, replaceable in tests.
	timeSource = time.Now

	// dataTypes holds the data types the source emits.
	dataTypes = map[string]struct{}{
		productType:           {},
		requirementType:       {},
		riskType:              {},
		controlMeasureType:    {},
		testCaseType:          {},
		softwareItemType:      {},
		findingType:           {},
		sbomType:              {},
		documentType:          {},
		requirementParentType: {},
		traceLinkType:         {},
	}
)

var (
	_ source.SyncableSource = &Source{}
	_ source.WebhookSource  = &Source{}
)

// Source implements [source.SyncableSource] and [source.WebhookSource] for one P4SaMD installation.
type Source struct {
	config config
	client *client

	// syncLock keeps a second sync from starting while one runs.
	syncLock sync.Mutex
}

// NewSource constructs a [Source] by reading its configuration from the P4SAMD_* environment
// variables. It returns [ErrP4SaMDSource] if the configuration is invalid. P4SaMD is not contacted.
func NewSource() (*Source, error) {
	cfg, err := loadConfigFromEnv()
	if err != nil {
		return nil, handleErr(err)
	}

	return &Source{config: cfg, client: newClient(cfg)}, nil
}

// handleErr wraps non-nil errors with [ErrP4SaMDSource]. A context cancellation is a normal
// shutdown and returns nil; a deadline error is returned, since a slow P4SaMD is a failure.
func handleErr(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrP4SaMDSource, err)
}
