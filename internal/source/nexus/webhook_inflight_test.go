// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"bytes"
	"context"
	"net/http"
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
		secret := "my-secret"
		// A deleted component is emitted from the payload alone, without calling the API.
		body := []byte(`{"timestamp":"2025-03-01T12:00:00Z","action":"DELETED","repositoryName":"docker-hosted","component":{"id":"08909bf0","componentId":"comp-del-id","format":"docker","name":"my-image","group":"","version":"1.0.0"}}`)
		s := &Source{
			config:        config{URLHost: "nexus.example.com"},
			webhookConfig: webhookConfig{WebhookSecret: secret, WebhookPath: "/nexus/webhook"},
			client:        &client{},
		}

		buffer := new(bytes.Buffer)
		log := logger.NewLogger(buffer)
		log.SetLevel(logger.DEBUG)
		group := new(inflight.Group)
		ctx, cancel := context.WithCancel(inflight.WithGroup(logger.WithContext(t.Context(), log), group))
		defer cancel()

		results := make(chan source.Data) // nobody reads it
		webhook, err := s.GetWebhook(ctx, map[string]source.MappingExtras{dockerImageType: {}}, results)
		require.NoError(t, err)

		headers := http.Header{}
		headers.Set(nexusSignatureHeader, computeNexusSignature(body, secret))
		headers.Set(nexusEventHeader, componentEventKey)
		require.NoError(t, webhook.Handler(ctx, headers, body))

		synctest.Wait() // the work is blocked sending its item
		cancel()
		require.NoError(t, group.Wait(t.Context()))
		require.Contains(t, buffer.String(), "context done before every item of the webhook event was sent")
	})
}
