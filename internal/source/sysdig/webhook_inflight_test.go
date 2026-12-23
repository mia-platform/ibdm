// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// TestWebhookWorkStopsWhenContextIsDone checks that the work started by the handler returns when
// its context is done while nobody reads the results channel. The result holds two
// vulnerabilities: once the first is read, the work is blocked sending the second.
func TestWebhookWorkStopsWhenContextIsDone(t *testing.T) {
	t.Parallel()

	vulnerability := func(name string) map[string]any {
		return map[string]any{"name": name, "severity": map[string]any{"value": "High", "sourceName": "nvd"}}
	}
	vc := newTestVulnerabilityClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(resultResponse{
			Result: resultData{
				Type:                    "dockerImage",
				Metadata:                resultMetadata{PullString: "registry.example.com/my-service:v1.0.0"},
				Packages:                []resultPackage{{Vulns: []map[string]any{vulnerability("CVE-2025-00001"), vulnerability("CVE-2025-00002")}}},
				PolicyEvaluationsResult: failedPolicyResult,
			},
		}))
	}))
	s := &Source{
		webhook:    webhookSettings{WebhookPath: "/sysdig/webhook", VulnerabilityURL: vc.baseURL, VulnerabilityToken: vc.bearerToken},
		vulnClient: vc,
	}

	buffer := new(bytes.Buffer)
	log := logger.NewLogger(buffer)
	log.SetLevel(logger.DEBUG)
	group := new(inflight.Group)
	ctx, cancel := context.WithCancel(inflight.WithGroup(logger.WithContext(t.Context(), log), group))
	defer cancel()

	results := make(chan source.Data)
	webhook, err := s.GetWebhook(ctx, map[string]source.MappingExtras{vulnerabilityType: {}}, results)
	require.NoError(t, err)

	body, err := json.Marshal(webhookPayload{
		Event: webhookEvent{
			ID:  pipelineFailureAlertKey,
			URL: "https://sysdig.example.com/secure/#/vulnerabilities/results/0123456789abcdef0123456789abcdef/overview",
		},
		Timestamp: 1767225600000000,
	})
	require.NoError(t, err)
	require.NoError(t, webhook.Handler(ctx, http.Header{}, body))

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
