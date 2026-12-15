// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration && unix

package integration

import (
	"net/http"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	levelDebug = "debug"

	// secondSignalTimeout bounds the end of a process that receives a second signal: it is killed
	// at once, well before the grace period would end.
	secondSignalTimeout = 10 * time.Second
)

// TestSyncInterruptedBySIGTERM stops a sync while the source waits for its second page: the items
// of the first page still reach the Catalog, and the exit status is 128 + 15.
func TestSyncInterruptedBySIGTERM(t *testing.T) {
	t.Parallel()

	secondPage := newGate(t)
	heldPage := route{Method: http.MethodGet, Path: githubReposPath, Query: map[string]string{"type": "all", "page": "2"}, gate: secondPage}
	upstream := newFakeUpstream(t, slices.Insert(loadRoutes(t, githubUpstreamDir), 0, heldPage), githubAPIVersionHeader)
	catalog := newFakeCatalog(t)
	proc := launchIBDM(t, githubEnv(upstream, catalog), "sync", "github", "--include-internal-mappings=repositories")

	secondPage.waitArrived(t, commandTimeout)
	proc.signal(t, syscall.SIGTERM)

	status := proc.wait(t, commandTimeout)
	stderr := proc.stderr.String()
	require.Equal(t, exitStatus{code: 128 + int(syscall.SIGTERM)}, status, "stderr:\n%s", stderr)
	assert.Equal(t, []string{"gizmo-service", "sprocket-ui"}, sortedSpecValues(t, catalog.received(), "name"),
		"the repositories of the first page are written")
	assert.Equal(t, 1, countLogs(proc.logs(), levelInfo, "signal received"), "stderr:\n%s", stderr)
	assert.Equal(t, 1, countLogs(proc.logs(), levelInfo, "shutting down"), "stderr:\n%s", stderr)
	assert.Contains(t, stderr, "interrupted")
}

// TestWebhookDrainsOnSIGTERM stops ibdm run github while the item of a delivery waits for the
// Catalog: the server refuses new connections at once, the item is still written once the Catalog
// answers, and ibdm exits 0.
func TestWebhookDrainsOnSIGTERM(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, loadRoutes(t, githubUpstreamDir), githubAPIVersionHeader)
	catalog := newFakeCatalog(t)
	held := catalog.hold(t)
	proc := startIBDM(t, githubEnv(upstream, catalog), "run", "github", "--include-internal-mappings=repositories")

	body := webhookPayload(t, "github", "repository-created.json")
	header := http.Header{githubEventHeader: {"repository"}, githubSignatureKey: {githubSignature(body, webhookSecret)}}
	require.Equal(t, http.StatusNoContent, postWebhook(t, proc, githubWebhookPath, header, body))

	held.waitArrived(t, webhookTimeout)
	proc.signal(t, syscall.SIGTERM)
	proc.waitLog(t, levelInfo, "shutting down", webhookTimeout)

	client := &http.Client{Timeout: time.Second}
	require.Eventually(t, func() bool {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, proc.baseURL+readyPath, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		if err != nil {
			return true
		}
		resp.Body.Close()
		return false
	}, webhookTimeout, pollInterval, "the readiness route still answers after the signal")
	assert.Empty(t, catalog.received(), "the item is still held")

	held.open()
	status := proc.wait(t, commandTimeout)
	stderr := proc.stderr.String()
	require.Equal(t, exitStatus{code: 0}, status, "stderr:\n%s", stderr)
	items := catalog.received()
	require.Len(t, items, 1, "the item read before the signal is written")
	assert.Equal(t, "upsert", items[0]["operation"])
	assert.Equal(t, 1, countLogs(proc.logs(), levelDebug, "shutdown complete"), "stderr:\n%s", stderr)
}

// TestSecondSignalKillsAtOnce sends a second SIGINT while a sync drains towards a Catalog that does
// not answer: the process is killed by the signal without waiting for the grace period.
func TestSecondSignalKillsAtOnce(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, loadRoutes(t, githubUpstreamDir), githubAPIVersionHeader)
	catalog := newFakeCatalog(t)
	held := catalog.hold(t)
	proc := launchIBDM(t, githubEnv(upstream, catalog), "sync", "github", "--include-internal-mappings=repositories")

	held.waitArrived(t, commandTimeout)
	proc.signal(t, os.Interrupt)
	// logged once the default action of the signals is restored
	proc.waitLog(t, levelInfo, "signal received", commandTimeout)
	proc.signal(t, os.Interrupt)

	status := proc.wait(t, secondSignalTimeout)
	assert.Equal(t, exitStatus{code: -1, signal: syscall.SIGINT}, status, "stderr:\n%s", proc.stderr.String())
	assert.Empty(t, catalog.received())
}
