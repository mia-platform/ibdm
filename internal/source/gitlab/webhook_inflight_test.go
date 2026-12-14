// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// TestWebhookWorkStopsWhenContextIsDone checks that the work started by the handler returns when
// its context is done while nobody reads the results channel. The pipeline event emits a project
// and a pipeline: once the first is read, the work is blocked sending the second.
func TestWebhookWorkStopsWhenContextIsDone(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/projects/5":
			jsonResponse(t, w, map[string]any{"id": float64(5), "name": "my-project"})
		case "/api/v4/projects/5/languages":
			jsonResponse(t, w, map[string]any{"Go": 100.0})
		case "/api/v4/projects/5/pipelines/31":
			jsonResponse(t, w, map[string]any{"id": float64(31), "status": "success"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	s := &Source{
		c:             newTestGitLabClient(t, srv),
		webhookConfig: webhookConfig{WebhookPath: "/gitlab/webhook", WebhookToken: "my-token"},
	}

	buffer := new(bytes.Buffer)
	log := logger.NewLogger(buffer)
	log.SetLevel(logger.DEBUG)
	group := new(inflight.Group)
	ctx, cancel := context.WithCancel(inflight.WithGroup(logger.WithContext(t.Context(), log), group))
	defer cancel()

	results := make(chan source.Data)
	webhook, err := s.GetWebhook(ctx, map[string]source.MappingExtras{projectResource: nil, pipelineResource: nil}, results)
	require.NoError(t, err)

	headers := http.Header{}
	headers.Set(gitlabTokenHeader, "my-token")
	headers.Set(gitlabEventHeader, pipelineHookHeaderValue)
	body := []byte(`{"object_kind":"pipeline","object_attributes":{"id":31,"status":"success"},"project":{"id":5}}`)
	require.NoError(t, webhook.Handler(ctx, headers, body))

	select {
	case <-results:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the first item")
	}

	cancel()
	waitCtx, waitCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer waitCancel()
	require.NoError(t, group.Wait(waitCtx), "the webhook work did not return after its context was done")
	require.Contains(t, buffer.String(), "context done before every item of the webhook event was sent")
}
