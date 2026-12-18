// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/destination"
	"github.com/mia-platform/ibdm/internal/destination/catalog"
	"github.com/mia-platform/ibdm/internal/destination/writer"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/pipeline"
	"github.com/mia-platform/ibdm/internal/runconfig"
	"github.com/mia-platform/ibdm/internal/server"
)

const loggerName = "ibdm:cmd"

var errUnknownDestination = errors.New("unknown destination type")

// options configures pipelines for event streams and sync runs.
type options struct {
	integrationName string
	mappings        runconfig.Mappings
	destination     destination.Sender
	serverConfig    server.Config
	// newSource builds the source of the integration.
	newSource        func(ctx context.Context) (any, error)
	internalMappings func(string) ([]*config.MappingConfig, error)

	lock sync.Mutex
}

// newOptions returns the options of the pipeline a loaded configuration document describes. The
// stdout destination writes to stdout.
func newOptions(stdout io.Writer, loaded *runconfig.Loaded) (*options, error) {
	sender, err := newDestination(stdout, loaded.Document.Destination)
	if err != nil {
		return nil, err
	}

	integration, sourceConfig := loaded.Integration, loaded.Source
	return &options{
		integrationName: integration.Name,
		mappings:        loaded.Document.Mappings,
		destination:     sender,
		serverConfig:    loaded.Document.Server,
		newSource: func(ctx context.Context) (any, error) {
			return integration.New(ctx, sourceConfig)
		},
		internalMappings: mappings.ForSource,
	}, nil
}

// newDestination builds the destination of the destination block.
func newDestination(stdout io.Writer, block runconfig.Destination) (destination.Sender, error) {
	switch block.Type {
	case runconfig.DestinationTypeStdout:
		return writer.NewDestination(stdout), nil
	case runconfig.DestinationTypeCatalog:
		return catalog.NewDestination(block.Config)
	default:
		return nil, fmt.Errorf("%w: %q", errUnknownDestination, block.Type)
	}
}

// executeEventStream starts the event stream pipeline configured by the options. With no
// mapping selected it returns without starting anything.
func (o *options) executeEventStream(ctx context.Context) error {
	if !o.lock.TryLock() {
		return nil
	}
	defer o.lock.Unlock()

	pipeline, err := o.pipeline(ctx, false)
	if err != nil || pipeline == nil {
		return err
	}

	return pipeline.Start(ctx)
}

// executeSync launches the sync pipeline configured by the options, with the syncable mappings
// only. With no mapping left it returns without doing anything.
func (o *options) executeSync(ctx context.Context) error {
	if !o.lock.TryLock() {
		return nil
	}
	defer o.lock.Unlock()

	pipeline, err := o.pipeline(ctx, true)
	if err != nil || pipeline == nil {
		return err
	}

	return pipeline.Sync(ctx)
}

// pipeline assembles a pipeline from the configured source, mappers, and destination, plus, for
// an event stream, the configuration of its HTTP server. It returns a nil pipeline, and builds no
// source, when no mapping is selected.
func (o *options) pipeline(ctx context.Context, syncOnly bool) (*pipeline.Pipeline, error) {
	mappingPaths, err := collectPaths(o.mappings.Files)
	if err != nil {
		return nil, err
	}

	mappers, err := resolveMappers(logger.FromContext(ctx).WithName(loggerName), mapperRequest{
		source:               o.integrationName,
		selection:            selectionOf(o.mappings),
		externalPaths:        mappingPaths,
		syncOnly:             syncOnly,
		allowSharedItemTypes: o.mappings.AllowSharedItemTypes,
		internalMappings:     o.internalMappings,
	})
	if err != nil || len(mappers) == 0 {
		return nil, err
	}

	source, err := o.newSource(ctx)
	if err != nil {
		return nil, err
	}

	var opts []pipeline.Option
	if !syncOnly {
		opts = append(opts, pipeline.WithServerConfig(o.serverConfig))
	}
	return pipeline.New(ctx, source, mappers, o.destination, opts...)
}
