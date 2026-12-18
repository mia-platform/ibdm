// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestBuiltinIntegrations(t *testing.T) {
	t.Parallel()

	integrations := Integrations()
	require.NoError(t, validateIntegrations(integrations))
	assert.True(t, slices.IsSortedFunc(integrations, func(a, b Integration) int {
		return strings.Compare(a.Name, b.Name)
	}))

	for _, integration := range integrations {
		found, ok := Lookup(integration.Name)
		require.True(t, ok, integration.Name)
		assert.Equal(t, integration.Name, found.Name)
	}
	_, ok := Lookup("not-an-integration")
	assert.False(t, ok)
}

func TestLookupAndSort(t *testing.T) {
	t.Parallel()

	integrations := []Integration{exampleSyncIntegration(), exampleIntegration()}
	sorted := sortedIntegrations(integrations)
	assert.Equal(t, exampleName, sorted[0].Name)
	assert.Equal(t, exampleSyncName, integrations[0].Name, "the input is not reordered")

	found, ok := lookup(integrations, exampleName)
	require.True(t, ok)
	assert.Equal(t, exampleName, found.Name)

	_, ok = lookup(integrations, "other")
	assert.False(t, ok)
}

func TestIntegrationModes(t *testing.T) {
	t.Parallel()

	both := exampleIntegration()
	syncOnly := exampleSyncIntegration()
	runOnly := Integration{SupportsRun: true}

	assert.Equal(t, []settings.Mode{settings.ModeSync, settings.ModeRun}, both.Modes())
	assert.Equal(t, []settings.Mode{settings.ModeSync}, syncOnly.Modes())
	assert.Equal(t, []settings.Mode{settings.ModeRun}, runOnly.Modes())

	assert.Equal(t, "supports sync and run", both.ModesDescription())
	assert.Equal(t, "supports sync only", syncOnly.ModesDescription())
	assert.Equal(t, "supports run only", runOnly.ModesDescription())

	assert.True(t, syncOnly.Supports(settings.ModeNone))
	assert.True(t, syncOnly.Supports(settings.ModeSync))
	assert.False(t, syncOnly.Supports(settings.ModeRun))
	assert.False(t, runOnly.Supports(settings.ModeSync))
	assert.False(t, both.Supports(settings.Mode("watch")))
}
