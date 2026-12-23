// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	fakeazcore "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

func TestInvalidEventStreamProcess(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()
	cfg.SubscriptionID = testConfigSubscriptionID
	azureSource := &Source{
		sourceSettings: cfg.resolve(),
	}

	err := azureSource.StartEventStream(t.Context(), nil, nil)
	require.ErrorIs(t, err, ErrAzureSource)
	assert.ErrorIs(t, err, settings.ErrMissingSetting)
}

func TestCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	azureSource := &Source{
		sourceSettings: sourceSettings{
			SubscriptionID:             "00000000-0000-0000-0000-000000000000",
			EventHubConnectionString:   "Endpoint=sb://example.servicebus.windows.net/;SharedAccessKeyName=keyname;SharedAccessKey=keyvalue;EntityPath=eventhubname",
			CheckpointConnectionString: "BlobEndpoint=https://account-name.blob.core.windows.net/container;SharedAccessSignature=signature",
			clients:                    sdkClientConstructors(),
		},
	}

	err := azureSource.StartEventStream(ctx, nil, nil)
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
	assert.NoError(t, err)
}

func TestPartitionEventHandler(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		contextFunc   func(tb testing.TB) (context.Context, context.CancelFunc)
		typesToFilter map[string]source.MappingExtras
		azureData     *azeventhubs.ReceivedEventData
		expectedData  []source.Data
	}{
		"no events": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				"Microsoft.Resources/resourceGroups": {testMappingName: {"apiVersion": "2021-04-01"}},
				"Microsoft.Compute/virtualMachines":  {testMappingName: {"apiVersion": "2021-07-01"}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: json.RawMessage(`[]`),
				},
			},
		},
		"multiple valid events": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				"Microsoft.Resources/resourceGroups": {testMappingName: {"apiVersion": "2021-04-01"}},
				"Microsoft.Compute/virtualMachines":  {testMappingName: {"apiVersion": "2021-07-01"}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataResourcesTestBody,
				},
			},
			expectedData: eventDataResourcesExpectedData,
		},
		"missing apiVersion": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				"Microsoft.Resources/resourceGroups": {},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: json.RawMessage(`[{"id":"00000000-0000-0000-0000-00000-0000000","source":"/subscriptions/00000000-0000-0000-0000-00000-0000000","specversion":"1.0","type":"Microsoft.Resources.ResourceWriteSuccess","subject":"/subscriptions/00000000-0000-0000-0000-00000-0000000/resourceGroups/myResourceGroup"}]`),
				},
			},
		},
		"not a CloudEvent": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: json.RawMessage(`"not a cloudevent"`),
				},
			},
		},
		"missing subject": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				"Microsoft.Resources/resourceGroups": {testMappingName: {"apiVersion": "2021-04-01"}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: json.RawMessage(`[{"id":"00000000-0000-0000-0000-00000-0000000","source":"/subscriptions/00000000-0000-0000-0000-00000-0000000","specversion":"1.0","type":"Microsoft.Resources.ResourceWriteSuccess"}]`),
				},
			},
		},
		"resource provider returning a divergently cased id": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				managedClustersType: {testMappingName: {"apiVersion": managedClustersAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataManagedClusterWriteBody,
				},
			},
			expectedData: []source.Data{
				{
					Type:      managedClustersType,
					Operation: source.DataOperationUpsert,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values: map[string]any{
						"id":   normalizedManagedClusterID,
						"type": managedClustersType,
					},
				},
			},
		},
		"non canonical subject type is not dropped": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				managedClustersType: {testMappingName: {"apiVersion": managedClustersAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataLowerTypeManagedClusterWriteBody,
				},
			},
			expectedData: []source.Data{
				{
					Type:      managedClustersType,
					Operation: source.DataOperationUpsert,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values: map[string]any{
						"id":   normalizedManagedClusterID,
						"type": managedClustersType,
					},
				},
			},
		},
		"a site carrying the functionapp kind emits its item and the one of its sub-type": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				websitesType:     {testMappingName: {apiVersionKey: websitesAPIVersion}},
				functionAppsType: {testMappingName: {apiVersionKey: websitesAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataFunctionAppWriteBody,
				},
			},
			expectedData: []source.Data{
				{
					Type:      websitesType,
					Operation: source.DataOperationUpsert,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values:    streamedFunctionAppValues(),
				},
				{
					// the sub-type carries the payload of its parent, whose type stays the Azure
					// provider type: a sub-type key is a dispatch key and never reaches the item
					Type:      functionAppsType,
					Operation: source.DataOperationUpsert,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values:    streamedFunctionAppValues(),
				},
			},
		},
		"a site not carrying the functionapp kind emits its item alone": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				websitesType:     {testMappingName: {apiVersionKey: websitesAPIVersion}},
				functionAppsType: {testMappingName: {apiVersionKey: websitesAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataWebsiteWriteBody,
				},
			},
			expectedData: []source.Data{
				{
					Type:      websitesType,
					Operation: source.DataOperationUpsert,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values: map[string]any{
						"id":   normalizedWebsiteID,
						"kind": webAppKindValue,
						"type": websitesType,
					},
				},
			},
		},
		"deleting a site broadcasts to every configured sub-type": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				websitesType:     {testMappingName: {apiVersionKey: websitesAPIVersion}},
				functionAppsType: {testMappingName: {apiVersionKey: websitesAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataFunctionAppDeleteBody,
				},
			},
			// the event carries only the resource id, so the kind check cannot run and the sub-type
			// is deleted whether or not the site ever produced it
			expectedData: []source.Data{
				{
					Type:      websitesType,
					Operation: source.DataOperationDelete,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values: map[string]any{
						"id":   normalizedFunctionAppID,
						"type": websitesType,
					},
				},
				{
					Type:      functionAppsType,
					Operation: source.DataOperationDelete,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values: map[string]any{
						"id":   normalizedFunctionAppID,
						"type": websitesType,
					},
				},
			},
		},
		"deleting a site without the sub-type mapping loaded keeps the previous behaviour": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				websitesType: {testMappingName: {apiVersionKey: websitesAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataFunctionAppDeleteBody,
				},
			},
			expectedData: []source.Data{
				{
					Type:      websitesType,
					Operation: source.DataOperationDelete,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values: map[string]any{
						"id":   normalizedFunctionAppID,
						"type": websitesType,
					},
				},
			},
		},
		"a sub-type mapping loaded without its parent produces nothing": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				functionAppsType: {testMappingName: {apiVersionKey: websitesAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataFunctionAppWriteBody,
				},
			},
		},
		"delete with non canonical subject casing": {
			contextFunc: func(tb testing.TB) (context.Context, context.CancelFunc) {
				tb.Helper()
				return context.WithTimeout(tb.Context(), 1*time.Second)
			},
			typesToFilter: map[string]source.MappingExtras{
				managedClustersType: {testMappingName: {"apiVersion": managedClustersAPIVersion}},
			},
			azureData: &azeventhubs.ReceivedEventData{
				EventData: azeventhubs.EventData{
					Body: eventDataManagedClusterDeleteBody,
				},
			},
			expectedData: []source.Data{
				{
					Type:      managedClustersType,
					Operation: source.DataOperationDelete,
					Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
					Values: map[string]any{
						"id":   normalizedManagedClusterID,
						"type": managedClustersType,
					},
				},
			},
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := test.contextFunc(t)
			defer cancel()

			client, err := armresources.NewClient("sub-id", &fakeazcore.TokenCredential{}, &arm.ClientOptions{
				ClientOptions: policy.ClientOptions{
					Transport: fakeClientTransport(t),
				},
			})
			require.NoError(t, err)

			dataChannel := make(chan source.Data, 100)
			handler := partitionEventHandler(client, test.typesToFilter, dataChannel)

			require.NoError(t, handler(ctx, test.azureData))
			close(dataChannel)

			var receivedData []source.Data
			for data := range dataChannel {
				receivedData = append(receivedData, data)
			}

			require.NotErrorIs(t, ctx.Err(), context.DeadlineExceeded)
			// a fake branch keyed on the wrong resource ID silently emits nothing, so assert the
			// received count before comparing the elements
			require.Len(t, receivedData, len(test.expectedData))
			assert.ElementsMatch(t, test.expectedData, receivedData)
		})
	}
}
