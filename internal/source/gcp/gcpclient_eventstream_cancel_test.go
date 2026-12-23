// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"cloud.google.com/go/pubsub/v2"
	"cloud.google.com/go/pubsub/v2/pstest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const bucketType = "storage.googleapis.com/Bucket"

func TestHandleMessage(t *testing.T) {
	t.Parallel()

	payload, err := os.ReadFile("testdata/event/original/message-gcp-bucket-modify.json")
	require.NoError(t, err)
	log := logger.FromContext(t.Context())

	testCases := map[string]struct {
		data        []byte
		types       []string
		cancelled   bool
		expectedAck bool
		expectedLen int
	}{
		"requested type is sent and acknowledged": {
			data:        payload,
			types:       []string{bucketType},
			expectedAck: true,
			expectedLen: 1,
		},
		"unrequested type is acknowledged without sending": {
			data:        payload,
			types:       []string{"compute.googleapis.com/Network"},
			expectedAck: true,
		},
		"unreadable message is not acknowledged": {
			data:  []byte(`not json`),
			types: []string{bucketType},
		},
		"cancelled before sending is not acknowledged": {
			data:      payload,
			types:     []string{bucketType},
			cancelled: true,
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			results := make(chan source.Data, 1)
			if test.cancelled {
				cancel()
				// nobody reads the channel: a send ignoring the context would block forever
				results = make(chan source.Data)
			}

			msg := &pubsub.Message{ID: "my-message", Data: test.data}
			ack := handleMessage(ctx, log, msg, test.types, results)
			assert.Equal(t, test.expectedAck, ack)
			assert.Len(t, results, test.expectedLen)
		})
	}
}

func TestStartEventStream_CancelledWithUnreadChannel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	typeToStream := map[string]source.MappingExtras{bucketType: nil}
	config := pubSubSettings{
		ProjectID:      "test-project",
		SubscriptionID: "subscription-id",
	}
	topicName := fmt.Sprintf(testTopicTemplate, config.ProjectID)
	subscriptionName := fmt.Sprintf("projects/%s/subscriptions/%s", config.ProjectID, config.SubscriptionID)

	payload, err := os.ReadFile("testdata/event/original/message-gcp-bucket-modify.json")
	require.NoError(t, err)

	srv, client, cleanup := newFakePubSubClient(t, config, topicName, subscriptionName)
	defer cleanup()

	messageIDs := []string{srv.Publish(topicName, payload, nil), srv.Publish(topicName, payload, nil)}
	gcpInstance := setupInstancesForEventStreamTest(t, config, client)

	results := make(chan source.Data)
	returned := make(chan error, 1)
	go func() {
		returned <- gcpInstance.StartEventStream(ctx, typeToStream, results)
	}()

	// read one item only, then stop the stream while the other message waits to be sent
	select {
	case <-results:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timeout waiting for the first event")
	}
	var unreadID string
	require.Eventually(t, func() bool {
		for i, id := range messageIDs {
			other := messageIDs[1-i]
			if srv.Message(id).Acks > 0 && srv.Message(other).Deliveries > 0 {
				unreadID = other
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	cancel()

	select {
	case err := <-returned:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "StartEventStream did not return after cancellation")
	}

	select {
	case data := <-results:
		assert.Fail(t, "item sent after StartEventStream returned", "data", data)
	default:
	}

	unread := srv.Message(unreadID)
	assert.Zero(t, unread.Acks)
	assert.Eventually(t, func() bool {
		return slices.ContainsFunc(srv.Message(unreadID).Modacks, func(modack pstest.Modack) bool {
			return modack.AckDeadline == 0
		})
	}, 5*time.Second, 10*time.Millisecond, "the message not sent gets no nack")
}
