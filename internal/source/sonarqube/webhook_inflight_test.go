// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sonarqube

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// TestWebhookWorkStopsWhenContextIsDone checks that the work started by the handler returns when
// its context is done while nobody reads the results channel. The analysis emits its run and two
// issues: once the run is read, the work is blocked sending the first issue.
func TestWebhookWorkStopsWhenContextIsDone(t *testing.T) {
	t.Parallel()

	s := newTestSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != issuesSearchPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		issuePage(t, w, []string{"AZa1", "AZa2"}, 2)
	}))

	group := new(inflight.Group)
	ctx, cancel := context.WithCancel(inflight.WithGroup(logger.WithContext(t.Context(), logger.NewLogger(io.Discard)), group))
	defer cancel()

	results := make(chan source.Data)
	webhook, err := s.GetWebhook(ctx, issueAndRunTypes, results)
	require.NoError(t, err)

	body := []byte(`{
		"serverUrl": "https://sonar.example.com", "taskId": "AZaTask", "status": "SUCCESS",
		"analysedAt": "2026-09-15T10:00:00+0200", "revision": "` + testRevision + `",
		"project": { "key": "my-project" },
		"branch": { "name": "main", "type": "BRANCH", "isMain": true }
	}`)
	require.NoError(t, webhook.Handler(ctx, signedHeaders(body), body))

	select {
	case data := <-results:
		require.Equal(t, runType, data.Type)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the run")
	}

	cancel()
	waitCtx, waitCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer waitCancel()
	require.NoError(t, group.Wait(waitCtx), "the webhook work did not return after its context was done")
}
