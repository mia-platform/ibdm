// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// TestWebhookWorkStopsWhenContextIsDone checks that the work started by the handler returns when
// its context is done while nobody reads the results channel, instead of staying blocked on the
// send: with a blocked work, the bubble deadlocks and the test fails.
func TestWebhookWorkStopsWhenContextIsDone(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := Source{c: &webhookClient{config: webhookConfig{WebhookPath: "/webhook", WebhookSecret: "my-secret"}}}

		group := new(inflight.Group)
		ctx, cancel := context.WithCancel(inflight.WithGroup(logger.WithContext(t.Context(), logger.NewLogger(io.Discard)), group))
		defer cancel()

		results := make(chan source.Data) // nobody reads it
		webhook, err := s.GetWebhook(ctx, map[string]source.MappingExtras{"project": {}}, results)
		require.NoError(t, err)

		body, err := json.Marshal(map[string]any{
			"eventName": "project_created",
			"payload":   map[string]any{"name": "my-project"},
		})
		require.NoError(t, err)
		require.NoError(t, webhook.Handler(ctx, signedHeaders(body, "my-secret", "sha256="), body))

		synctest.Wait() // the work is blocked sending its item
		cancel()
		require.NoError(t, group.Wait(t.Context()))
	})
}
