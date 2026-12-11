// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	fakeazcore "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// resourceGroupDeleteEvent returns an event deleting the resource group named name.
func resourceGroupDeleteEvent(name string) *azeventhubs.ReceivedEventData {
	body := json.RawMessage(`[{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceDeleteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/` + name + `",
		"time": "2020-01-01T00:00:00.0000000Z"
	}]`)

	return &azeventhubs.ReceivedEventData{EventData: azeventhubs.EventData{Body: body}}
}

// resourceGroupMappings maps the resource groups with a single mapping.
func resourceGroupMappings() map[string]source.MappingExtras {
	return map[string]source.MappingExtras{
		resourceGroupsType: {testMappingName: {apiVersionKey: "2021-04-01"}},
	}
}

// fakePartitionClient hands out events once, then waits for its context like an idle partition. It
// records the checkpointed events, and its Close waits for release when release is not nil.
type fakePartitionClient struct {
	release <-chan struct{}

	mu           sync.Mutex
	events       []*azeventhubs.ReceivedEventData
	checkpointed []*azeventhubs.ReceivedEventData
	closed       bool
}

func (f *fakePartitionClient) PartitionID() string { return "0" }

func (f *fakePartitionClient) ReceiveEvents(ctx context.Context, _ int, _ *azeventhubs.ReceiveEventsOptions) ([]*azeventhubs.ReceivedEventData, error) {
	f.mu.Lock()
	events := f.events
	f.events = nil
	f.mu.Unlock()
	if len(events) > 0 {
		return events, nil
	}

	<-ctx.Done()
	return nil, ctx.Err()
}

func (f *fakePartitionClient) UpdateCheckpoint(_ context.Context, event *azeventhubs.ReceivedEventData, _ *azeventhubs.UpdateCheckpointOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkpointed = append(f.checkpointed, event)
	return nil
}

func (f *fakePartitionClient) Close(_ context.Context) error {
	if f.release != nil {
		<-f.release
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakePartitionClient) checkpoints() []*azeventhubs.ReceivedEventData {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checkpointed
}

func (f *fakePartitionClient) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func TestPartitionEventHandlerStopsOnCancellation(t *testing.T) {
	t.Parallel()

	testCases := map[string]*azeventhubs.ReceivedEventData{
		"delete": resourceGroupDeleteEvent("my-rg"),
		"upsert": {EventData: azeventhubs.EventData{Body: eventDataResourcesTestBody}},
	}

	for testName, event := range testCases {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()

			client, err := armresources.NewClient("sub-id", &fakeazcore.TokenCredential{}, &arm.ClientOptions{
				ClientOptions: policy.ClientOptions{Transport: fakeClientTransport(t)},
			})
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			// nobody reads the channel: a send ignoring the context would block forever
			dataChannel := make(chan source.Data)
			err = partitionEventHandler(client, resourceGroupMappings(), dataChannel)(ctx, event)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestReceivePartitionEventsDoesNotCheckpointUnsentEvent(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		sentEvent := resourceGroupDeleteEvent("my-rg")
		unsentEvent := resourceGroupDeleteEvent("my-other-rg")
		pc := &fakePartitionClient{events: []*azeventhubs.ReceivedEventData{sentEvent, unsentEvent}}

		// the delete events fetch nothing, so no Azure client is needed
		dataChannel := make(chan source.Data)
		handler := partitionEventHandler(nil, resourceGroupMappings(), dataChannel)

		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			receivePartitionEvents(ctx, pc, handler)
		}()

		// read the item of the first event only, then stop the stream while the second one waits
		received := <-dataChannel
		cancel()
		<-stopped

		assert.Equal(t, source.DataOperationDelete, received.Operation)
		assert.Equal(t, []*azeventhubs.ReceivedEventData{sentEvent}, pc.checkpoints())
		assert.True(t, pc.isClosed())

		select {
		case data := <-dataChannel:
			assert.Fail(t, "item sent after the partition client stopped", "data", data)
		default:
		}
	})
}

func TestStartPartitionClientsWaitsForPartitions(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		release := make(chan struct{})
		clients := []*fakePartitionClient{{release: release}, {release: release}}
		pending := []partitionClient{clients[0], clients[1]}
		next := func(ctx context.Context) partitionClient {
			if len(pending) > 0 {
				pc := pending[0]
				pending = pending[1:]
				return pc
			}

			<-ctx.Done()
			return nil
		}
		handler := func(context.Context, *azeventhubs.ReceivedEventData) error {
			assert.Fail(t, "no event expected")
			return nil
		}

		returned := make(chan struct{})
		go func() {
			defer close(returned)
			startPartitionClients(ctx, next, handler)
		}()

		cancel()
		synctest.Wait()
		select {
		case <-returned:
			require.Fail(t, "returned while partition clients were still closing")
		default:
		}

		close(release)
		synctest.Wait()
		select {
		case <-returned:
		default:
			require.Fail(t, "did not return after every partition client stopped")
		}
		for _, pc := range clients {
			assert.True(t, pc.isClosed())
		}
	})
}
