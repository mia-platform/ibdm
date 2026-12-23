// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mia-platform/ibdm/internal/settings"
)

var errInvalidIntegration = errors.New("invalid integration")

// Integration describes a source ibdm can read from: its name, the modes it supports, the schema
// of its source block and how to build it.
type Integration struct {
	// Name is the value of source.type that selects the integration.
	Name string
	// Description is a one-line description shown in help texts.
	Description string
	// SupportsSync reports whether the integration can run a full sync.
	SupportsSync bool
	// SupportsRun reports whether the integration can run as a long-running process.
	SupportsRun bool
	// Schema is the JSON Schema (draft 2020-12) of the source block, type included. Its $id, when
	// set, must be the URN of the integration: "urn:ibdm:config:v1:source:<name>".
	Schema []byte
	// NewConfig returns a pointer to a new configuration of the integration, filled with its
	// defaults; the source block, without its type, is decoded into it.
	NewConfig func() any
	// Validate checks the rules the schema cannot express. With settings.ModeNone it checks the
	// rules common to every mode; with a mode it checks the rules of that mode too. It may be nil.
	Validate func(cfg any, mode settings.Mode) error
	// New builds the source from a configuration returned by NewConfig, decoded and resolved.
	New func(ctx context.Context, cfg any) (any, error)
}

// Supports reports whether the integration can run in mode. Every integration supports
// settings.ModeNone.
func (i Integration) Supports(mode settings.Mode) bool {
	switch mode {
	case settings.ModeSync:
		return i.SupportsSync
	case settings.ModeRun:
		return i.SupportsRun
	default:
		return mode == settings.ModeNone
	}
}

// Modes returns the modes the integration supports, sync first.
func (i Integration) Modes() []settings.Mode {
	var modes []settings.Mode
	if i.SupportsSync {
		modes = append(modes, settings.ModeSync)
	}
	if i.SupportsRun {
		modes = append(modes, settings.ModeRun)
	}
	return modes
}

// ModesDescription describes the modes the integration supports, such as "supports sync only".
func (i Integration) ModesDescription() string {
	modes := i.Modes()
	names := make([]string, 0, len(modes))
	for _, mode := range modes {
		names = append(names, string(mode))
	}
	if len(names) == 1 {
		return "supports " + names[0] + " only"
	}
	return "supports " + strings.Join(names, " and ")
}

// Integrations returns the integrations ibdm supports, sorted by name.
func Integrations() []Integration {
	return sortedIntegrations(builtinIntegrations())
}

// Lookup returns the integration named name.
func Lookup(name string) (Integration, bool) {
	return lookup(builtinIntegrations(), name)
}

// sortedIntegrations returns a copy of integrations sorted by name.
func sortedIntegrations(integrations []Integration) []Integration {
	sorted := slices.Clone(integrations)
	slices.SortFunc(sorted, func(a, b Integration) int {
		return strings.Compare(a.Name, b.Name)
	})
	return sorted
}

// lookup returns the integration of integrations named name.
func lookup(integrations []Integration, name string) (Integration, bool) {
	index := slices.IndexFunc(integrations, func(integration Integration) bool {
		return integration.Name == name
	})
	if index < 0 {
		return Integration{}, false
	}
	return integrations[index], true
}

// validateIntegrations checks that every integration has a unique name, a schema, a configuration
// constructor and at least one mode.
func validateIntegrations(integrations []Integration) error {
	seen := make(map[string]struct{}, len(integrations))
	for _, integration := range integrations {
		switch {
		case integration.Name == "":
			return fmt.Errorf("%w: an integration has no name", errInvalidIntegration)
		case len(integration.Schema) == 0:
			return fmt.Errorf("%w: %s has no schema", errInvalidIntegration, integration.Name)
		case integration.NewConfig == nil:
			return fmt.Errorf("%w: %s has no configuration constructor", errInvalidIntegration, integration.Name)
		case !integration.SupportsSync && !integration.SupportsRun:
			return fmt.Errorf("%w: %s supports no mode", errInvalidIntegration, integration.Name)
		}
		if _, ok := seen[integration.Name]; ok {
			return fmt.Errorf("%w: %s is registered twice", errInvalidIntegration, integration.Name)
		}
		seen[integration.Name] = struct{}{}
	}
	return nil
}
