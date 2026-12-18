// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

// allModes are the modes Validate is checked in.
var allModes = []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun}

// runBlock is the part of a source block that makes it valid in every mode: the subscription and
// an Event Hub and a checkpoint store connected with connection strings.
const runBlock = `"subscriptionId": "` + testConfigSubscriptionID + `"`

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{
		Connections: Connections{Credentials: CredentialsConnection{AuthMethod: AuthMethodDefault}},
		EventHub:    EventHubSettings{ConsumerGroup: "$Default"},
	}, DefaultConfig())
}

func TestCredentialsFromDocument(t *testing.T) {
	t.Parallel()

	certificate := testCertificateAndKey(t)
	connections := func(credentials string) string {
		return `"connections": {` + credentials + `
			"eventHub": {"authMethod": "connection-string", "secrets": {"connection-string": "` + testEventHubConnectionString + `"}},
			"checkpointStore": {"authMethod": "connection-string", "parameters": {"container": "` + testContainer + `"}, "secrets": {"connection-string": "` + testBlobConnectionString + `"}}}`
	}

	testCases := map[string]struct {
		credentials         string
		expectedCredentials credentials
	}{
		"no credentials": {
			expectedCredentials: credentials{method: AuthMethodDefault},
		},
		"default": {
			credentials:         `"credentials": {"name": "my-connection", "authMethod": "default"},`,
			expectedCredentials: credentials{method: AuthMethodDefault},
		},
		"client-secret": {
			credentials: `"credentials": {"authMethod": "client-secret",
				"parameters": {"tenant-id": "` + testTenantID + `", "client-id": "` + testClientID + `"},
				"secrets": {"client-secret": "` + testClientSecret + `"}},`,
			expectedCredentials: credentials{
				method:       AuthMethodClientSecret,
				tenantID:     testTenantID,
				clientID:     testClientID,
				clientSecret: testClientSecret,
			},
		},
		"client-certificate": {
			credentials: `"credentials": {"authMethod": "client-certificate",
				"parameters": {"tenant-id": "` + testTenantID + `", "client-id": "` + testClientID + `"},
				"secrets": {"certificate": ` + jsonString(t, certificate) + `}},`,
			expectedCredentials: credentials{
				method:      AuthMethodClientCertificate,
				tenantID:    testTenantID,
				clientID:    testClientID,
				certificate: []byte(certificate),
			},
		},
		"workload-identity": {
			credentials: `"credentials": {"authMethod": "workload-identity",
				"parameters": {"tenant-id": "` + testTenantID + `", "client-id": "` + testClientID + `", "token-file": "` + testTokenFile + `"}},`,
			expectedCredentials: credentials{
				method:    AuthMethodWorkloadIdentity,
				tenantID:  testTenantID,
				clientID:  testClientID,
				tokenFile: testTokenFile,
			},
		},
		"system-assigned managed-identity": {
			credentials:         `"credentials": {"authMethod": "managed-identity"},`,
			expectedCredentials: credentials{method: AuthMethodManagedIdentity},
		},
		"managed-identity with a client id": {
			credentials:         `"credentials": {"authMethod": "managed-identity", "parameters": {"client-id": "` + testClientID + `"}},`,
			expectedCredentials: credentials{method: AuthMethodManagedIdentity, clientID: testClientID},
		},
		"managed-identity with a resource id": {
			credentials:         `"credentials": {"authMethod": "managed-identity", "parameters": {"resource-id": "` + testResourceID + `"}},`,
			expectedCredentials: credentials{method: AuthMethodManagedIdentity, resourceID: testResourceID},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, `{`+connections(tc.credentials)+`, `+runBlock+`}`)
			for _, mode := range allModes {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}

			resolved := cfg.resolve()
			assert.Equal(t, tc.expectedCredentials, resolved.credentials)
			assert.Equal(t, testConfigSubscriptionID, resolved.SubscriptionID)
			assert.Equal(t, DefaultConsumerGroup, resolved.EventHubConsumerGroup)
			require.NoError(t, resolved.syncError)
			require.NoError(t, resolved.streamError)
		})
	}
}

func TestRunConnectionsFromDocument(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		eventHub        string
		checkpointStore string
		expected        sourceSettings
	}{
		"connection strings, Event Hub in the connection string": {
			eventHub:        `{"authMethod": "connection-string", "secrets": {"connection-string": "` + testEventHubConnectionString + `"}}`,
			checkpointStore: `{"authMethod": "connection-string", "parameters": {"container": "` + testContainer + `"}, "secrets": {"connection-string": "` + testBlobConnectionString + `"}}`,
			expected: sourceSettings{
				EventHubConnectionString:   testEventHubConnectionString,
				CheckpointConnectionString: testBlobConnectionString,
				CheckpointContainerName:    testContainer,
			},
		},
		"connection strings, Event Hub by name": {
			eventHub:        `{"authMethod": "connection-string", "parameters": {"name": "` + testEventHub + `"}, "secrets": {"connection-string": "` + testNamespaceConnectionString + `"}}`,
			checkpointStore: `{"authMethod": "connection-string", "parameters": {"container": "` + testContainer + `"}, "secrets": {"connection-string": "` + testBlobConnectionString + `"}}`,
			expected: sourceSettings{
				EventHubConnectionString:   testNamespaceConnectionString,
				EventHubName:               testEventHub,
				CheckpointConnectionString: testBlobConnectionString,
				CheckpointContainerName:    testContainer,
			},
		},
		"azure identity": {
			eventHub:        `{"authMethod": "azure-identity", "parameters": {"name": "` + testEventHub + `", "namespace": "` + testNamespace + `"}}`,
			checkpointStore: `{"authMethod": "azure-identity", "parameters": {"container": "` + testContainer + `", "account-name": "` + testAccountName + `"}}`,
			expected: sourceSettings{
				EventHubNamespace:        testNamespace,
				EventHubName:             testEventHub,
				CheckpointStorageAccount: testAccountName,
				CheckpointContainerName:  testContainer,
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, `{"connections": {"eventHub": `+tc.eventHub+`, "checkpointStore": `+tc.checkpointStore+`},
				"eventHub": {"consumerGroup": "`+testConsumerGroup+`"}, `+runBlock+`}`)
			for _, mode := range allModes {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}

			expected := tc.expected
			expected.SubscriptionID = testConfigSubscriptionID
			expected.EventHubConsumerGroup = testConsumerGroup
			expected.credentials = credentials{method: AuthMethodDefault}
			assert.Equal(t, expected, cfg.resolve())
		})
	}
}

func TestResolveWithoutRunConnections(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()
	cfg.SubscriptionID = testConfigSubscriptionID
	resolved := cfg.resolve()
	require.NoError(t, resolved.syncError)
	require.ErrorIs(t, resolved.streamError, settings.ErrMissingSetting)
	require.EqualError(t, resolved.streamError, "missing setting: /source/connections/eventHub: required in run mode\n"+
		"missing setting: /source/connections/checkpointStore: required in run mode")

	cfg.Connections.EventHub = runConfig(t).Connections.EventHub
	require.EqualError(t, cfg.resolve().streamError, "missing setting: /source/connections/checkpointStore: required in run mode")
}

func TestValidateModeRules(t *testing.T) {
	t.Parallel()

	syncOnly := DefaultConfig()
	syncOnly.SubscriptionID = testConfigSubscriptionID
	require.NoError(t, syncOnly.Validate(settings.ModeNone))
	require.NoError(t, syncOnly.Validate(settings.ModeSync), "sync mode needs no Event Hub")
	require.EqualError(t, syncOnly.Validate(settings.ModeRun), "missing setting: /source/connections/eventHub: required in run mode\n"+
		"missing setting: /source/connections/checkpointStore: required in run mode")

	withoutSubscription := runConfig(t)
	withoutSubscription.SubscriptionID = ""
	for _, mode := range allModes {
		require.EqualError(t, withoutSubscription.Validate(mode), "missing setting: /source/subscriptionId: required", "mode %q", mode)
	}
}

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("valid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := runConfig(t)
		src, err := NewSource(cfg)
		require.NoError(t, err)
		assert.NotNil(t, src.azureCredentials, "the credential is created with the source")
		assert.Equal(t, testConfigSubscriptionID, src.SubscriptionID)
		assert.Equal(t, testEventHubConnectionString, src.EventHubConnectionString)
		assert.Equal(t, testBlobConnectionString, src.CheckpointConnectionString)
		assert.NotNil(t, src.clients.consumerFromConnectionString)
		assert.NotNil(t, src.clients.blob)
	})

	t.Run("a configuration without the run connections", func(t *testing.T) {
		t.Parallel()

		cfg := DefaultConfig()
		cfg.SubscriptionID = testConfigSubscriptionID
		src, err := NewSource(cfg)
		require.NoError(t, err, "the run connections are checked when the event stream starts")
		require.EqualError(t, src.streamError, "missing setting: /source/connections/eventHub: required in run mode\n"+
			"missing setting: /source/connections/checkpointStore: required in run mode")
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := credentialsConfig(t, CredentialsConnection{
			AuthMethod: AuthMethodClientSecret,
			Parameters: CredentialsParameters{TenantID: testTenantID, ClientID: testClientID},
		})
		src, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrAzureSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		require.EqualError(t, err, "azure source: missing setting: /source/connections/credentials/secrets/client-secret: required")
		assert.Nil(t, src)
	})
}

func TestCredentialsAreNotPrinted(t *testing.T) {
	t.Parallel()

	creds := credentials{method: AuthMethodClientSecret, tenantID: testTenantID, clientID: testClientID, clientSecret: testClientSecret}
	assert.Equal(t, "credentials(client-secret)", creds.String())
	assert.Equal(t, "credentials(client-secret)", creds.GoString())
}
