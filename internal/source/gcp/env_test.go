// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// gcpEnvNames are the variables settingsFromEnv reads.
var gcpEnvNames = []string{
	"GOOGLE_CLOUD_PUBSUB_PROJECT",
	"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION",
	"GOOGLE_CLOUD_SYNC_PARENT",
}

// Messages of the errors of the settings read from the environment.
const (
	missingPubSubEnvMessage       = "missing environment variable: GOOGLE_CLOUD_PUBSUB_PROJECT, GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION"
	missingSubscriptionEnvMessage = "missing environment variable: GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION"
	missingProjectEnvMessage      = "missing environment variable: GOOGLE_CLOUD_PUBSUB_PROJECT"
	missingSyncParentEnvMessage   = "missing environment variable: GOOGLE_CLOUD_SYNC_PARENT"
	invalidSyncParentEnvMessage   = "invalid environment value: GOOGLE_CLOUD_SYNC_PARENT must be one of 'organizations/[organization-number]', 'projects/[project-id]', 'projects/[project-number]', or 'folders/[folder-number]'"
)

// setGCPEnv removes the variables settingsFromEnv reads, then sets vars, so that variables set
// outside the test do not change its result. The variables are removed rather than emptied, so
// that each case sets exactly the variables it lists; t.Setenv restores them when the test ends.
func setGCPEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range gcpEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("every variable", func(t *testing.T) {
		setGCPEnv(t, map[string]string{
			"GOOGLE_CLOUD_PUBSUB_PROJECT":      testProject,
			"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION": testSubscription,
			"GOOGLE_CLOUD_SYNC_PARENT":         testSyncParent,
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		assert.Equal(t, assetSettings{Parent: testSyncParent}, src.a.settings)
		assert.Equal(t, pubSubSettings{ProjectID: testProject, SubscriptionID: testSubscription}, src.p.settings)
		assert.Equal(t, credentials{method: AuthMethodDefault}, src.a.credentials, "application default credentials")
		assert.Equal(t, credentials{method: AuthMethodDefault}, src.p.credentials, "application default credentials")
		assert.NotNil(t, src.a.newClient)
		assert.NotNil(t, src.p.newClient)
	})

	t.Run("no variable", func(t *testing.T) {
		setGCPEnv(t, nil)

		src, err := NewSourceFromEnv()
		require.NoError(t, err, "the variables are checked when they are needed")
		require.EqualError(t, src.a.settings.syncError, missingSyncParentEnvMessage)
		require.ErrorIs(t, src.a.settings.syncError, ErrMissingEnvVariable)
		require.EqualError(t, src.p.settings.streamError, missingPubSubEnvMessage)
		require.ErrorIs(t, src.p.settings.streamError, ErrMissingEnvVariable)
	})
}

func TestEnvSettingErrors(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		vars                map[string]string
		expectedSyncError   string
		expectedStreamError string
	}{
		"no variable": {
			expectedSyncError:   missingSyncParentEnvMessage,
			expectedStreamError: missingPubSubEnvMessage,
		},
		"project only": {
			vars:                map[string]string{"GOOGLE_CLOUD_PUBSUB_PROJECT": testProject},
			expectedSyncError:   missingSyncParentEnvMessage,
			expectedStreamError: missingSubscriptionEnvMessage,
		},
		"subscription only": {
			vars:                map[string]string{"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION": testSubscription},
			expectedSyncError:   missingSyncParentEnvMessage,
			expectedStreamError: missingProjectEnvMessage,
		},
		"empty variables": {
			vars: map[string]string{
				"GOOGLE_CLOUD_PUBSUB_PROJECT":      "",
				"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION": "",
				"GOOGLE_CLOUD_SYNC_PARENT":         "",
			},
			expectedSyncError:   missingSyncParentEnvMessage,
			expectedStreamError: missingPubSubEnvMessage,
		},
		"project parent": {
			vars:                map[string]string{"GOOGLE_CLOUD_SYNC_PARENT": "projects/" + testProject},
			expectedStreamError: missingPubSubEnvMessage,
		},
		"folder parent": {
			vars:                map[string]string{"GOOGLE_CLOUD_SYNC_PARENT": "folders/123456789"},
			expectedStreamError: missingPubSubEnvMessage,
		},
		"parent of another resource": {
			vars:                map[string]string{"GOOGLE_CLOUD_SYNC_PARENT": testProject},
			expectedSyncError:   invalidSyncParentEnvMessage,
			expectedStreamError: missingPubSubEnvMessage,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setGCPEnv(t, tc.vars)

			src, err := NewSourceFromEnv()
			require.NoError(t, err)
			clients := &clientRecorder{}
			withFakeConstructors(src, clients, &tokenSourceRecorder{})

			err = src.StartSyncProcess(t.Context(), nil, make(chan<- source.Data))
			if tc.expectedSyncError == "" {
				require.ErrorIs(t, err, errFakeClient, "the sync creates its client")
				assert.Empty(t, clients.assetOpts, "application default credentials")
			} else {
				require.ErrorIs(t, err, ErrGCPSource)
				require.EqualError(t, err, "gcp source: "+tc.expectedSyncError)
			}

			err = src.StartEventStream(t.Context(), nil, make(chan<- source.Data))
			require.ErrorIs(t, err, ErrGCPSource)
			require.EqualError(t, err, "gcp source: "+tc.expectedStreamError)
		})
	}

	t.Run("stream with every variable", func(t *testing.T) {
		setGCPEnv(t, map[string]string{
			"GOOGLE_CLOUD_PUBSUB_PROJECT":      testProject,
			"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION": testSubscription,
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		clients := &clientRecorder{}
		withFakeConstructors(src, clients, &tokenSourceRecorder{})

		err = src.StartEventStream(t.Context(), nil, make(chan<- source.Data))
		require.ErrorIs(t, err, errFakeClient, "the event stream creates its client")
		assert.Equal(t, testProject, clients.projectID)
		assert.Empty(t, clients.pubSubOpts, "application default credentials")
	})
}

// TestDocumentMatchesEnv checks that a document without a connection gives the settings the
// variables give: the same sync parent, subscription and Application Default Credentials.
func TestDocumentMatchesEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	setGCPEnv(t, map[string]string{
		"GOOGLE_CLOUD_PUBSUB_PROJECT":      testProject,
		"GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION": testSubscription,
		"GOOGLE_CLOUD_SYNC_PARENT":         testSyncParent,
	})
	fromEnv, err := settingsFromEnv()
	require.NoError(t, err)

	fromDocument := decodeConfig(t, `{"syncParent": "`+testSyncParent+`", "pubsub": {"project": "`+testProject+`", "subscription": "`+testSubscription+`"}}`).resolve()
	assert.Equal(t, fromEnv, fromDocument)
}
