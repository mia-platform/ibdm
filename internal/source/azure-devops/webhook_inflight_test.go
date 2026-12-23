// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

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
		s := &Source{webhook: webhookSettings{WebhookPath: "/azure-devops/webhook"}}
		typesToStream := map[string]source.MappingExtras{
			gitRepositoryType: {testMappingName: {"eventNames": []any{"git.repo.created"}}},
		}

		buffer := new(bytes.Buffer)
		log := logger.NewLogger(buffer)
		log.SetLevel(logger.DEBUG)
		group := new(inflight.Group)
		ctx, cancel := context.WithCancel(inflight.WithGroup(logger.WithContext(t.Context(), log), group))
		defer cancel()

		results := make(chan source.Data) // nobody reads it
		handler := s.webhookHandler(typesToStream, results)
		require.NoError(t, handler(ctx, http.Header{}, []byte(repoCreatedPayload)))

		synctest.Wait() // the work is blocked sending its item
		cancel()
		require.NoError(t, group.Wait(t.Context()))
		require.Contains(t, buffer.String(), "context done before every item of the webhook event was sent")
	})
}
