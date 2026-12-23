// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckpointServiceURL(t *testing.T) {
	testCases := map[string]struct {
		storageAccount string
		expectedURL    string
	}{
		"account name": {
			storageAccount: "storage-account",
			expectedURL:    "https://storage-account.blob.core.windows.net/",
		},
		"already qualified url": {
			storageAccount: "https://storage-account.blob.core.windows.net/",
			expectedURL:    "https://storage-account.blob.core.windows.net/",
		},
		"already qualified host": {
			storageAccount: "storage-account.blob.core.windows.net",
			expectedURL:    "storage-account.blob.core.windows.net",
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			cfg := sourceSettings{CheckpointStorageAccount: test.storageAccount}
			assert.Equal(t, test.expectedURL, cfg.checkpointServiceURL())
		})
	}
}

func TestEventHubFullyQualifiedNamespace(t *testing.T) {
	testCases := map[string]struct {
		namespace string
		expected  string
	}{
		"namespace": {
			namespace: "namespace",
			expected:  "namespace.servicebus.windows.net",
		},
		"already qualified": {
			namespace: "namespace.servicebus.windows.net",
			expected:  "namespace.servicebus.windows.net",
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			cfg := sourceSettings{EventHubNamespace: test.namespace}
			assert.Equal(t, test.expected, cfg.eventHubFullyQualifiedNamespace())
		})
	}
}

func TestSetupEventStreamProcessors(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		cfg                 sourceSettings
		expectedErrorString string
	}{
		"valid with connection strings": {
			cfg: sourceSettings{
				EventHubConnectionString:   "Endpoint=sb://namespace.servicebus.windows.net/;SharedAccessKeyName=key-name;SharedAccessKey=a2V5;EntityPath=name",
				CheckpointConnectionString: "DefaultEndpointsProtocol=https;AccountName=account-name;AccountKey=a2V5;EndpointSuffix=core.windows.net",
				CheckpointContainerName:    "container",
			},
		},
		"valid with checkpoint single values": {
			cfg: sourceSettings{
				EventHubConnectionString: "Endpoint=sb://namespace.servicebus.windows.net/;SharedAccessKeyName=key-name;SharedAccessKey=a2V5;EntityPath=hub-name",
				CheckpointStorageAccount: "account",
				CheckpointContainerName:  "container",
			},
		},
		"valid with event hub single values": {
			cfg: sourceSettings{
				EventHubNamespace:          "namespace",
				EventHubName:               "name",
				CheckpointConnectionString: "DefaultEndpointsProtocol=https;AccountName=account-name;AccountKey=a2V5;EndpointSuffix=core.windows.net",
				CheckpointContainerName:    "container",
			},
		},
		"valid with all single values": {
			cfg: sourceSettings{
				EventHubNamespace:        "namespace",
				EventHubName:             "name",
				CheckpointStorageAccount: "account",
				CheckpointContainerName:  "container",
			},
		},
		"wrong hub info": {
			cfg: sourceSettings{
				EventHubConnectionString:   "Endpoint=sb://namespace.servicebus.windows.net/;SharedAccessKeyName=key-name;SharedAccessKey=a2V5;",
				CheckpointConnectionString: "DefaultEndpointsProtocol=https;AccountName=account-name;AccountKey=a2V5;EndpointSuffix=core.windows.net",
			},
			expectedErrorString: "eventHub cannot be an empty string",
		},
		"wrong checkpoint info": {
			cfg: sourceSettings{
				EventHubConnectionString:   "Endpoint=sb://namespace.servicebus.windows.net/;SharedAccessKeyName=key-name;SharedAccessKey=a2V5;EntityPath=hub-name",
				CheckpointConnectionString: "DefaultEndpointsProtocol=https;AccountKey=a2V5;EndpointSuffix=core.windows.net",
			},
			expectedErrorString: "connection string needs either AccountName or BlobEndpoint",
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()

			test.cfg.clients = sdkClientConstructors()
			client, processor, err := test.cfg.setupEventStreamProcessors()
			if len(test.expectedErrorString) > 0 {
				assert.ErrorContains(t, err, test.expectedErrorString)
				assert.Nil(t, client)
				assert.Nil(t, processor)
				return
			}
			defer client.Close(t.Context())

			require.NoError(t, err)
			require.NotNil(t, client)
			require.NotNil(t, processor)
		})
	}
}
