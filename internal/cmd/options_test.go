// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"

	fakedestination "github.com/mia-platform/ibdm/internal/destination/fake"
	"github.com/mia-platform/ibdm/internal/server"
)

func TestExecuteEventStream(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		options       *options
		expectedError error
	}{
		"run without errors": {
			options: &options{
				integrationName:  "fake",
				selection:        internalSelection{include: []string{"all"}, includeSet: true},
				internalMappings: testInternalMappings(t),
				sourceGetter:     testSourceGetter(t),
			},
		},
		"return error if sourcegetter fails": {
			options: &options{
				integrationName:  "fake",
				selection:        internalSelection{include: []string{"all"}, includeSet: true},
				internalMappings: testInternalMappings(t),
				sourceGetter: func(string) (any, error) {
					return nil, assert.AnError
				},
			},
			expectedError: assert.AnError,
		},
		"reading mappers fails": {
			options: &options{
				integrationName:  "fake",
				selection:        internalSelection{include: []string{"all"}, includeSet: true},
				internalMappings: testInternalMappings(t),
				mappingPaths: []string{
					"non-existing-file.yaml",
				},
				sourceGetter: testSourceGetter(t),
			},
			expectedError: syscall.ENOENT,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.options.executeEventStream(t.Context())
			assert.ErrorIs(t, err, tc.expectedError)
		})
	}
}

func TestExecuteSync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		options       *options
		expectedError error
	}{
		"run without errors": {
			options: &options{
				integrationName:  "fake",
				selection:        internalSelection{include: []string{"all"}, includeSet: true},
				internalMappings: testInternalMappings(t),
				sourceGetter:     testSourceGetter(t),
			},
		},
		"return error if sourcegetter fails": {
			options: &options{
				integrationName:  "fake",
				selection:        internalSelection{include: []string{"all"}, includeSet: true},
				internalMappings: testInternalMappings(t),
				sourceGetter: func(string) (any, error) {
					return nil, assert.AnError
				},
			},
			expectedError: assert.AnError,
		},
		"reading mappers fails": {
			options: &options{
				integrationName:  "fake",
				selection:        internalSelection{include: []string{"all"}, includeSet: true},
				internalMappings: testInternalMappings(t),
				mappingPaths: []string{
					"non-existing-file.yaml",
				},
				sourceGetter: testSourceGetter(t),
			},
			expectedError: syscall.ENOENT,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			destination := fakedestination.NewFakeDestination(t)
			tc.options.destination = destination

			err := tc.options.executeSync(t.Context())
			assert.ErrorIs(t, err, tc.expectedError)
		})
	}
}

// TestServerConfigurationReadOnlyByEventStreams checks that the server variables are read when an
// event stream starts, and are ignored by a sync.
func TestServerConfigurationReadOnlyByEventStreams(t *testing.T) {
	// Not parallel: sets the server variables of the process environment.
	t.Setenv("HTTP_PORT", "655350")

	newOptions := func() *options {
		return &options{
			integrationName:  "fake",
			selection:        internalSelection{include: []string{"all"}, includeSet: true},
			internalMappings: testInternalMappings(t),
			sourceGetter:     testSourceGetter(t),
			destination:      fakedestination.NewFakeDestination(t),
		}
	}

	assert.ErrorIs(t, newOptions().executeEventStream(t.Context()), server.ErrEnvVariablesNotValid)
	assert.NoError(t, newOptions().executeSync(t.Context()))
}
