// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// unreachableTransport fails every request without touching the network.
type unreachableTransport struct{}

func (unreachableTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("upstream unreachable")
}

// TestWebhookWorkStopsWhenContextIsDone checks that the work started by the handler returns when
// its context is done while nobody reads the results channel, instead of staying blocked on the
// send: with a blocked work, the bubble deadlocks and the test fails.
func TestWebhookWorkStopsWhenContextIsDone(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		secret := "my-secret"
		body := []byte(`{"repository":{"full_name":"my-workspace/my-repo","slug":"my-repo"}}`)
		// The repository falls back to the payload when the API cannot be reached.
		s := &Source{
			webhookConfig: webhookConfig{WebhookSecret: secret, WebhookPath: "/bitbucket/webhook"},
			client: &client{
				baseURL:     "https://bitbucket.example.com",
				accessToken: "my-token",
				httpClient:  &http.Client{Transport: unreachableTransport{}},
			},
		}

		buffer := new(bytes.Buffer)
		log := logger.NewLogger(buffer)
		log.SetLevel(logger.DEBUG)
		group := new(inflight.Group)
		ctx, cancel := context.WithCancel(inflight.WithGroup(logger.WithContext(t.Context(), log), group))
		defer cancel()

		results := make(chan source.Data) // nobody reads it
		webhook, err := s.GetWebhook(ctx, map[string]source.MappingExtras{repositoryType: {}}, results)
		require.NoError(t, err)

		headers := http.Header{}
		headers.Set("X-Hub-Signature", computeSignature(body, secret))
		headers.Set(bitbucketEventHeader, repoPushEventKey)
		require.NoError(t, webhook.Handler(ctx, headers, body))

		synctest.Wait() // the work is blocked sending its item
		cancel()
		require.NoError(t, group.Wait(t.Context()))
		require.Contains(t, buffer.String(), "context done before every item of the webhook event was sent")
	})
}
