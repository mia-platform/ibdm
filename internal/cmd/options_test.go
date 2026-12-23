// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"bytes"
	"context"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fakedestination "github.com/mia-platform/ibdm/internal/destination/fake"
	"github.com/mia-platform/ibdm/internal/runconfig"
	"github.com/mia-platform/ibdm/internal/server"
	"github.com/mia-platform/ibdm/internal/settings"
)

// includeAll is a mappings block selecting every internal mapping.
func includeAll() runconfig.Mappings {
	return runconfig.Mappings{Include: &[]string{allMappingsSelector}}
}

// testOptions returns options running the fake source with every internal mapping of
// testInternalMappings, writing to a fake destination.
func testOptions(t *testing.T) *options {
	t.Helper()

	return &options{
		integrationName:  "fake",
		mappings:         includeAll(),
		destination:      fakedestination.NewFakeDestination(t),
		serverConfig:     server.DefaultConfig(),
		newSource:        testNewSource(t),
		internalMappings: testInternalMappings(t),
	}
}

func TestExecute(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		change        func(*options)
		expectedError error
	}{
		"run without errors": {},
		"return error if the source cannot be built": {
			change: func(o *options) {
				o.newSource = func(context.Context) (any, error) {
					return nil, assert.AnError
				}
			},
			expectedError: assert.AnError,
		},
		"reading mappers fails": {
			change: func(o *options) {
				o.mappings.Files = []string{"non-existing-file.yaml"}
			},
			expectedError: syscall.ENOENT,
		},
	}

	for name, tc := range testCases {
		t.Run("sync: "+name, func(t *testing.T) {
			t.Parallel()

			opts := testOptions(t)
			if tc.change != nil {
				tc.change(opts)
			}
			assert.ErrorIs(t, opts.executeSync(t.Context()), tc.expectedError)
		})

		t.Run("run: "+name, func(t *testing.T) {
			t.Parallel()

			opts := testOptions(t)
			opts.serverConfig.Host = "127.0.0.1"
			opts.serverConfig.Port = 0
			if tc.change != nil {
				tc.change(opts)
			}
			assert.ErrorIs(t, opts.executeEventStream(t.Context()), tc.expectedError)
		})
	}
}

func TestExecuteWithoutMappingsBuildsNoSource(t *testing.T) {
	t.Parallel()

	opts := testOptions(t)
	opts.mappings = runconfig.Mappings{}
	opts.newSource = func(context.Context) (any, error) {
		require.FailNow(t, "the source must not be built")
		return nil, nil
	}

	require.NoError(t, opts.executeSync(t.Context()))
	require.NoError(t, opts.executeEventStream(t.Context()))
}

// TestServerConfigurationUsedOnlyByEventStreams checks that the server configuration is used when
// an event stream starts, and is ignored by a sync.
func TestServerConfigurationUsedOnlyByEventStreams(t *testing.T) {
	t.Parallel()

	newOptions := func() *options {
		opts := testOptions(t)
		opts.serverConfig.Port = 655350
		return opts
	}

	assert.ErrorIs(t, newOptions().executeEventStream(t.Context()), settings.ErrInvalidSetting)
	assert.NoError(t, newOptions().executeSync(t.Context()))
}

func TestNewDestination(t *testing.T) {
	t.Parallel()

	stdout := new(bytes.Buffer)
	sender, err := newDestination(stdout, runconfig.Destination{Type: runconfig.DestinationTypeStdout})
	require.NoError(t, err)
	require.NotNil(t, sender)

	_, err = newDestination(stdout, runconfig.Destination{Type: "queue"})
	require.ErrorIs(t, err, errUnknownDestination)
}
