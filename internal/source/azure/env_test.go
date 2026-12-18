// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// azureEnvNames are the variables settingsFromEnv reads.
var azureEnvNames = []string{
	"AZURE_SUBSCRIPTION_ID",
	"AZURE_EVENT_HUB_CONNECTION_STRING",
	"AZURE_EVENT_HUB_NAMESPACE",
	"AZURE_EVENT_HUB_NAME",
	"AZURE_EVENT_HUB_CONSUMER_GROUP",
	"AZURE_STORAGE_BLOB_CONNECTION_STRING",
	"AZURE_STORAGE_BLOB_ACCOUNT_NAME",
	"AZURE_STORAGE_BLOB_CONTAINER_NAME",
}

// Messages of the errors of the settings read from the environment.
const (
	missingSubscriptionEnvMessage = "missing environment variable: AZURE_SUBSCRIPTION_ID"
	missingEventHubEnvMessage     = "invalid environment value: one of AZURE_EVENT_HUB_CONNECTION_STRING or AZURE_EVENT_HUB_NAMESPACE must be present"
	missingEventHubNameEnvMessage = "missing environment variable: AZURE_EVENT_HUB_NAME"
	missingCheckpointEnvMessage   = "invalid environment value: one of AZURE_STORAGE_BLOB_CONNECTION_STRING or AZURE_STORAGE_BLOB_ACCOUNT_NAME must be present"
	missingContainerEnvMessage    = "missing environment variable: AZURE_STORAGE_BLOB_CONTAINER_NAME"
)

// setAzureEnv removes the variables settingsFromEnv reads, then sets vars, so that variables set
// outside the test do not change its result. The variables are removed rather than emptied, so
// that each case sets exactly the variables it lists; t.Setenv restores them when the test ends.
func setAzureEnv(t *testing.T, vars map[string]string) {
	t.Helper()

	for _, name := range azureEnvNames {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for name, value := range vars {
		t.Setenv(name, value)
	}
}

// identityEnv are the variables of an Event Hub and a checkpoint store reached with the
// credential.
var identityEnv = map[string]string{
	"AZURE_SUBSCRIPTION_ID":             testConfigSubscriptionID,
	"AZURE_EVENT_HUB_NAMESPACE":         testNamespace,
	"AZURE_EVENT_HUB_NAME":              testEventHub,
	"AZURE_STORAGE_BLOB_ACCOUNT_NAME":   testAccountName,
	"AZURE_STORAGE_BLOB_CONTAINER_NAME": testContainer,
}

func TestNewSourceFromEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	t.Run("every variable", func(t *testing.T) {
		setAzureEnv(t, map[string]string{
			"AZURE_SUBSCRIPTION_ID":                testConfigSubscriptionID,
			"AZURE_EVENT_HUB_CONNECTION_STRING":    testNamespaceConnectionString,
			"AZURE_EVENT_HUB_NAMESPACE":            testNamespace,
			"AZURE_EVENT_HUB_NAME":                 testEventHub,
			"AZURE_EVENT_HUB_CONSUMER_GROUP":       testConsumerGroup,
			"AZURE_STORAGE_BLOB_CONNECTION_STRING": testBlobConnectionString,
			"AZURE_STORAGE_BLOB_ACCOUNT_NAME":      testAccountName,
			"AZURE_STORAGE_BLOB_CONTAINER_NAME":    testContainer,
		})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		assert.NotNil(t, src.azureCredentials, "the default credential chain")
		assert.NotNil(t, src.clients.consumer)
		src.azureCredentials = nil
		src.clients = clientConstructors{}
		assert.Equal(t, sourceSettings{
			SubscriptionID:             testConfigSubscriptionID,
			EventHubConnectionString:   testNamespaceConnectionString,
			EventHubNamespace:          testNamespace,
			EventHubName:               testEventHub,
			EventHubConsumerGroup:      testConsumerGroup,
			CheckpointConnectionString: testBlobConnectionString,
			CheckpointStorageAccount:   testAccountName,
			CheckpointContainerName:    testContainer,
			credentials:                credentials{method: AuthMethodDefault},
		}, src.sourceSettings)
	})

	t.Run("no variable", func(t *testing.T) {
		setAzureEnv(t, nil)

		src, err := NewSourceFromEnv()
		require.NoError(t, err, "the variables are checked when they are needed")
		assert.Equal(t, DefaultConsumerGroup, src.EventHubConsumerGroup)
		require.EqualError(t, src.syncError, missingSubscriptionEnvMessage)
		require.ErrorIs(t, src.syncError, ErrMissingEnvVariable)
		require.EqualError(t, src.streamError, missingSubscriptionEnvMessage)
		require.ErrorIs(t, src.streamError, ErrMissingEnvVariable)
	})

	t.Run("empty consumer group", func(t *testing.T) {
		setAzureEnv(t, map[string]string{"AZURE_EVENT_HUB_CONSUMER_GROUP": ""})

		src, err := NewSourceFromEnv()
		require.NoError(t, err)
		assert.Equal(t, DefaultConsumerGroup, src.EventHubConsumerGroup, "an empty variable takes the default")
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
			expectedSyncError:   missingSubscriptionEnvMessage,
			expectedStreamError: missingSubscriptionEnvMessage,
		},
		"empty subscription": {
			vars:                map[string]string{"AZURE_SUBSCRIPTION_ID": ""},
			expectedSyncError:   missingSubscriptionEnvMessage,
			expectedStreamError: missingSubscriptionEnvMessage,
		},
		"subscription only": {
			vars:                map[string]string{"AZURE_SUBSCRIPTION_ID": testConfigSubscriptionID},
			expectedStreamError: missingEventHubEnvMessage,
		},
		"namespace without an Event Hub": {
			vars: map[string]string{
				"AZURE_SUBSCRIPTION_ID":     testConfigSubscriptionID,
				"AZURE_EVENT_HUB_NAMESPACE": testNamespace,
			},
			expectedStreamError: missingEventHubNameEnvMessage,
		},
		"namespace without an Event Hub, with a connection string": {
			vars: map[string]string{
				"AZURE_SUBSCRIPTION_ID":             testConfigSubscriptionID,
				"AZURE_EVENT_HUB_CONNECTION_STRING": testEventHubConnectionString,
				"AZURE_EVENT_HUB_NAMESPACE":         testNamespace,
			},
			expectedStreamError: missingEventHubNameEnvMessage,
		},
		"Event Hub without a checkpoint store": {
			vars: map[string]string{
				"AZURE_SUBSCRIPTION_ID":             testConfigSubscriptionID,
				"AZURE_EVENT_HUB_CONNECTION_STRING": testEventHubConnectionString,
			},
			expectedStreamError: missingCheckpointEnvMessage,
		},
		"storage account without a container": {
			vars: map[string]string{
				"AZURE_SUBSCRIPTION_ID":             testConfigSubscriptionID,
				"AZURE_EVENT_HUB_CONNECTION_STRING": testEventHubConnectionString,
				"AZURE_STORAGE_BLOB_ACCOUNT_NAME":   testAccountName,
			},
			expectedStreamError: missingContainerEnvMessage,
		},
		"checkpoint connection string without a container": {
			vars: map[string]string{
				"AZURE_SUBSCRIPTION_ID":                testConfigSubscriptionID,
				"AZURE_EVENT_HUB_CONNECTION_STRING":    testEventHubConnectionString,
				"AZURE_STORAGE_BLOB_CONNECTION_STRING": testBlobConnectionString,
			},
		},
		"azure identity": {
			vars: identityEnv,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setAzureEnv(t, tc.vars)

			src, err := NewSourceFromEnv()
			require.NoError(t, err)

			if tc.expectedSyncError == "" {
				require.NoError(t, src.syncError)
			} else {
				err = src.StartSyncProcess(t.Context(), nil, make(chan<- source.Data))
				require.ErrorIs(t, err, ErrAzureSource)
				require.EqualError(t, err, "azure source: "+tc.expectedSyncError)
			}

			if tc.expectedStreamError == "" {
				require.NoError(t, src.streamError)
			} else {
				err = src.StartEventStream(t.Context(), nil, make(chan<- source.Data))
				require.ErrorIs(t, err, ErrAzureSource)
				require.EqualError(t, err, "azure source: "+tc.expectedStreamError)
			}
		})
	}
}

// TestDocumentMatchesEnv checks that a document without credentials gives the settings the
// variables give, with the Event Hub and the checkpoint store reached either way.
func TestDocumentMatchesEnv(t *testing.T) {
	// No t.Parallel(): the test uses t.Setenv.
	testCases := map[string]struct {
		vars     map[string]string
		document string
	}{
		"connection strings": {
			vars: map[string]string{
				"AZURE_SUBSCRIPTION_ID":                testConfigSubscriptionID,
				"AZURE_EVENT_HUB_CONNECTION_STRING":    testNamespaceConnectionString,
				"AZURE_EVENT_HUB_NAME":                 testEventHub,
				"AZURE_EVENT_HUB_CONSUMER_GROUP":       testConsumerGroup,
				"AZURE_STORAGE_BLOB_CONNECTION_STRING": testBlobConnectionString,
				"AZURE_STORAGE_BLOB_CONTAINER_NAME":    testContainer,
			},
			document: `{"subscriptionId": "` + testConfigSubscriptionID + `", "eventHub": {"consumerGroup": "` + testConsumerGroup + `"}, "connections": {
				"eventHub": {"authMethod": "connection-string", "parameters": {"name": "` + testEventHub + `"}, "secrets": {"connection-string": "` + testNamespaceConnectionString + `"}},
				"checkpointStore": {"authMethod": "connection-string", "parameters": {"container": "` + testContainer + `"}, "secrets": {"connection-string": "` + testBlobConnectionString + `"}}}}`,
		},
		"azure identity": {
			vars: identityEnv,
			document: `{"subscriptionId": "` + testConfigSubscriptionID + `", "connections": {
				"eventHub": {"authMethod": "azure-identity", "parameters": {"name": "` + testEventHub + `", "namespace": "` + testNamespace + `"}},
				"checkpointStore": {"authMethod": "azure-identity", "parameters": {"container": "` + testContainer + `", "account-name": "` + testAccountName + `"}}}}`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			setAzureEnv(t, tc.vars)
			fromEnv, err := settingsFromEnv()
			require.NoError(t, err)

			fromDocument := decodeConfig(t, tc.document).resolve()
			assert.Equal(t, fromEnv, fromDocument)
		})
	}
}

func TestEnvValidateForSync(t *testing.T) {
	t.Parallel()

	require.EqualError(t, envConfig{}.validateForSync(), missingSubscriptionEnvMessage)
	require.ErrorIs(t, envConfig{}.validateForSync(), ErrMissingEnvVariable)
	require.NoError(t, envConfig{SubscriptionID: testConfigSubscriptionID}.validateForSync())
}

func TestEnvValidateForEventStream(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		cfg             envConfig
		expectedErr     error
		expectedMessage string
	}{
		"missing subscription id": {
			cfg:             envConfig{},
			expectedErr:     ErrMissingEnvVariable,
			expectedMessage: missingSubscriptionEnvMessage,
		},
		"missing event hub connection string and namespace": {
			cfg:             envConfig{SubscriptionID: testConfigSubscriptionID},
			expectedErr:     ErrInvalidEnvVariable,
			expectedMessage: missingEventHubEnvMessage,
		},
		"namespace present but missing event hub name": {
			cfg: envConfig{
				SubscriptionID:           testConfigSubscriptionID,
				EventHubNamespace:        testNamespace,
				CheckpointStorageAccount: testAccountName,
				CheckpointContainerName:  testContainer,
			},
			expectedErr:     ErrMissingEnvVariable,
			expectedMessage: missingEventHubNameEnvMessage,
		},
		"missing checkpoint connection string and storage account": {
			cfg: envConfig{
				SubscriptionID:    testConfigSubscriptionID,
				EventHubNamespace: testNamespace,
				EventHubName:      testEventHub,
			},
			expectedErr:     ErrInvalidEnvVariable,
			expectedMessage: missingCheckpointEnvMessage,
		},
		"storage account present but missing container name": {
			cfg: envConfig{
				SubscriptionID:           testConfigSubscriptionID,
				EventHubNamespace:        testNamespace,
				EventHubName:             testEventHub,
				CheckpointStorageAccount: testAccountName,
			},
			expectedErr:     ErrMissingEnvVariable,
			expectedMessage: missingContainerEnvMessage,
		},
		"valid": {
			cfg: envConfig{
				SubscriptionID:           testConfigSubscriptionID,
				EventHubNamespace:        testNamespace,
				EventHubName:             testEventHub,
				CheckpointStorageAccount: testAccountName,
				CheckpointContainerName:  testContainer,
			},
		},
		"valid with connection strings": {
			cfg: envConfig{
				SubscriptionID:             testConfigSubscriptionID,
				EventHubConnectionString:   testEventHubConnectionString,
				CheckpointConnectionString: testBlobConnectionString,
			},
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()

			err := test.cfg.validateForEventStream()
			if test.expectedErr == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, test.expectedErr)
			require.EqualError(t, err, test.expectedMessage)
		})
	}
}
