// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration && unix

package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	p4samdWebhookPath   = "/p4samd/webhook"
	p4samdWebhookKey    = "test-webhook-secret"
	p4samdRequirementID = "00000013-0000-4000-8000-000000000000"
	p4samdRiskID        = "00000021-0000-4000-8000-000000000000"
	p4samdTestID        = "00000041-0000-4000-8000-000000000000"
	p4samdUnitItemID    = "00000052-0000-4000-8000-000000000000"
	p4samdMeasureID     = "00000031-0000-4000-8000-000000000000"
	p4samdFindingID     = "00000061-0000-4000-8000-000000000000"
	p4samdGoneID        = "000000ff-0000-4000-8000-000000000000"
)

// p4samdItemRoutes returns the routes that only the webhook reads: every item of the lists by its
// id, and the trace links of the items named in linked, both built from the fixtures of the sync.
func p4samdItemRoutes(t *testing.T, linked ...string) []route {
	t.Helper()

	rows := func(file string) []map[string]any {
		content, err := os.ReadFile(filepath.Join(p4samdUpstreamDir, file))
		require.NoError(t, err)
		var list struct {
			Data struct {
				Items []map[string]any `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(content, &list))
		return list.Data.Items
	}
	answer := func(path string, query map[string]string, data any) route {
		body, err := json.Marshal(map[string]any{"data": data})
		require.NoError(t, err)
		return route{
			Method: http.MethodGet, Path: p4samdProductPath + path, Query: query,
			RequestHeaders: map[string]string{"Authorization": "Bearer test-token"}, body: body,
		}
	}

	var routes []route
	for path, file := range map[string]string{"/requirements/": "requirements.json", "/test-cases/": "test-cases.json", "/software-items/": "software-items.json"} {
		for _, row := range rows(file) {
			id, ok := row["id"].(string)
			require.True(t, ok)
			routes = append(routes, answer(path+id, nil, row))
		}
	}
	links := slices.Concat(rows("links-1.json"), rows("links-2.json"))
	for _, id := range linked {
		found := slices.DeleteFunc(slices.Clone(links), func(link map[string]any) bool {
			return link["itemId"] != id && link["targetId"] != id
		})
		routes = append(routes, answer("/traceability-links", map[string]string{"itemId": id}, map[string]any{"items": found, "total": len(found)}))
	}
	return routes
}

// p4samdEvent returns an event as P4SaMD sends it, with changes applied to its data.
func p4samdEvent(t *testing.T, entityType, operation, id string, changes map[string]any) []byte {
	t.Helper()

	data := map[string]any{
		"tenantId": p4samdGoneID, "projectId": filepath.Base(p4samdProductPath), "versionId": "000000b1-0000-4000-8000-000000000000",
		"versionType": "workspace", "entityType": entityType, "entityId": id, "displayId": nil, "operation": operation,
		"actorId": p4samdGoneID, "link": nil, "scope": nil,
	}
	for key, value := range changes {
		data[key] = value
	}
	body, err := json.Marshal(map[string]any{
		"specversion": "1.0", "id": p4samdGoneID, "source": "/p4samd", "type": "io.mia-care.p4samd." + entityType + "." + operation,
		"time": "2026-12-01T10:00:00.000Z", "datacontenttype": "application/json", "data": data,
	})
	require.NoError(t, err)
	return body
}

// postP4SaMDEvent signs body with key, as Standard Webhooks asks, and returns the status.
func postP4SaMDEvent(t *testing.T, proc *process, key string, body []byte) int {
	t.Helper()

	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("evt_1." + timestamp + "." + string(body)))
	header := http.Header{}
	header.Set("webhook-id", "evt_1")
	header.Set("webhook-timestamp", timestamp)
	header.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return postWebhook(t, proc, p4samdWebhookPath, header, body)
}

// TestP4SaMDWebhook covers ibdm run p4samd, and the claims of docs/how-to/160_p4samd-source.md
// about the events.
func TestP4SaMDWebhook(t *testing.T) {
	t.Parallel()

	testLink := map[string]any{"link": map[string]any{
		"linkId": p4samdGoneID, "linkType": "verifies", "sourceType": "test", "sourceId": p4samdTestID,
		"targetType": "requirement", "targetId": p4samdRequirementID,
	}}
	testCases := map[string]struct {
		linked []string
		events func(t *testing.T) [][]byte
		// upserts and deletes count the items by type.
		upserts map[string]int
		deletes map[string]int
		golden  string
	}{
		"changed items are read again": {
			linked: []string{p4samdRequirementID, p4samdUnitItemID, p4samdFindingID},
			events: func(t *testing.T) [][]byte {
				t.Helper()
				return [][]byte{
					p4samdEvent(t, "requirement", "updated", p4samdRequirementID, nil),
					p4samdEvent(t, "risk", "created", p4samdRiskID, nil),
					p4samdEvent(t, "software_item", "updated", p4samdUnitItemID, map[string]any{"versionId": nil}),
				}
			},
			upserts: map[string]int{
				p4samdLabel("requirements"): 1, p4samdLabel("risks"): 1, p4samdLabel("softwareitems"): 1,
				p4samdRelationsLabel: 5,
			},
			deletes: map[string]int{p4samdRelationsLabel: 2},
			golden:  "p4samd/webhook-changes",
		},
		"a deleted risk takes its control measures": {
			linked: []string{p4samdMeasureID},
			events: func(t *testing.T) [][]byte {
				t.Helper()
				return [][]byte{
					p4samdEvent(t, "risk", "deleted", p4samdRiskID, nil),
					p4samdEvent(t, "requirement", "deleted", p4samdRequirementID, nil),
				}
			},
			deletes: map[string]int{
				p4samdLabel("risks"): 1, p4samdLabel("controlmeasures"): 1, p4samdLabel("requirements"): 1,
			},
			golden: "p4samd/webhook-deletions",
		},
		"a new link brings its test case": {
			linked: []string{p4samdTestID},
			events: func(t *testing.T) [][]byte {
				t.Helper()
				return [][]byte{p4samdEvent(t, "traceability_link", "linked", p4samdGoneID, testLink)}
			},
			upserts: map[string]int{p4samdLabel("testcases"): 1, p4samdRelationsLabel: 3},
			golden:  "p4samd/webhook-link",
		},
		"a deleted link": {
			linked: []string{p4samdRequirementID},
			events: func(t *testing.T) [][]byte {
				t.Helper()
				return [][]byte{p4samdEvent(t, "traceability_link", "unlinked", p4samdGoneID, map[string]any{"link": map[string]any{
					"linkId": p4samdGoneID, "linkType": "mitigates", "sourceType": "requirement", "sourceId": p4samdRequirementID,
					"targetType": "risk", "targetId": p4samdRiskID,
				}})}
			},
			deletes: map[string]int{p4samdRelationsLabel: 1},
			golden:  "p4samd/webhook-unlink",
		},
		"a test report": {
			events: func(t *testing.T) [][]byte {
				t.Helper()
				return [][]byte{p4samdEvent(t, "project", "bulk_changed", filepath.Base(p4samdProductPath), map[string]any{
					"scope": map[string]any{"entityTypes": []string{"test"}, "count": 3, "reason": "import"},
				})}
			},
			upserts: map[string]int{p4samdLabel("testcases"): 1, p4samdRelationsLabel: 3},
			golden:  "p4samd/webhook-test-report",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, append(p4samdItemRoutes(t, test.linked...), loadRoutes(t, p4samdUpstreamDir)...))
			catalog := newFakeCatalog(t)
			proc := startP4SaMDWebhook(t, upstream, catalog, "500ms")
			for _, body := range test.events(t) {
				require.Equal(t, http.StatusOK, postP4SaMDEvent(t, proc, p4samdWebhookKey, body))
			}

			expected := 0
			for _, count := range test.upserts {
				expected += count
			}
			for _, count := range test.deletes {
				expected += count
			}
			catalog.waitFor(t, expected, webhookTimeout)
			proc.signal(t, syscall.SIGTERM)
			status := proc.wait(t, commandTimeout)
			stderr := proc.stderr.String()
			require.Equal(t, exitStatus{code: 0}, status, "stderr:\n%s", stderr)
			assert.Zero(t, countLogsAtLevel(proc.logs(), levelError), "stderr:\n%s", stderr)

			items := catalog.received()
			byOperation := func(operation string) map[string]int {
				counts := countItems(slices.DeleteFunc(slices.Clone(items), func(item map[string]any) bool { return item["operation"] != operation }))
				if len(counts) == 0 {
					return nil
				}
				return counts
			}
			assert.Equal(t, test.upserts, byOperation("upsert"))
			assert.Equal(t, test.deletes, byOperation("delete"))
			assert.NotContains(t, canonical(items)+stderr, "REGULATED-TEXT", "regulated text never leaves P4SaMD")
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}

// startP4SaMDWebhook starts ibdm run p4samd with every internal mapping.
func startP4SaMDWebhook(t *testing.T, upstream *fakeUpstream, catalog *fakeCatalog, debounce string) *process {
	t.Helper()

	env := p4samdEnv(upstream, catalog)
	env["P4SAMD_WEBHOOK_SECRET"] = "whsec_" + base64.StdEncoding.EncodeToString([]byte(p4samdWebhookKey))
	env["P4SAMD_WEBHOOK_DEBOUNCE"] = debounce
	return startIBDM(t, env, "run", "p4samd", "--include-internal-mappings=all")
}

// TestP4SaMDWebhookRefusesOtherSignatures checks that a delivery signed with another secret is
// refused with a status P4SaMD sends again for.
func TestP4SaMDWebhookRefusesOtherSignatures(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, loadRoutes(t, p4samdUpstreamDir))
	catalog := newFakeCatalog(t)
	proc := startP4SaMDWebhook(t, upstream, catalog, "0s")

	body := p4samdEvent(t, "requirement", "deleted", p4samdRequirementID, nil)
	assert.Equal(t, http.StatusInternalServerError, postP4SaMDEvent(t, proc, "another-secret", body))
	assertNothingArrives(t, catalog)
}

// TestP4SaMDWebhookStop stops ibdm run p4samd while the changes wait for the events that could
// follow: they are written at once, and ibdm exits 0.
func TestP4SaMDWebhookStop(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, loadRoutes(t, p4samdUpstreamDir))
	catalog := newFakeCatalog(t)
	proc := startP4SaMDWebhook(t, upstream, catalog, "10m")

	require.Equal(t, http.StatusOK, postP4SaMDEvent(t, proc, p4samdWebhookKey, p4samdEvent(t, "risk", "updated", p4samdRiskID, nil)))
	assertNothingArrives(t, catalog)
	proc.signal(t, syscall.SIGTERM)
	status := proc.wait(t, commandTimeout)
	require.Equal(t, exitStatus{code: 0}, status, "stderr:\n%s", proc.stderr.String())
	assert.Equal(t, map[string]int{p4samdLabel("risks"): 1, p4samdRelationsLabel: 1}, countItems(catalog.received()))
}

// TestP4SaMDWebhookStopDuringSetup stops ibdm run p4samd while it still lists the products, before
// the server starts: ibdm exits 0.
func TestP4SaMDWebhookStopDuringSetup(t *testing.T) {
	t.Parallel()

	products := newGate(t)
	heldProducts := route{Method: http.MethodGet, Path: "/api/v1/projects", gate: products}
	upstream := newFakeUpstream(t, slices.Insert(loadRoutes(t, p4samdUpstreamDir), 0, heldProducts))
	catalog := newFakeCatalog(t)
	env := p4samdEnv(upstream, catalog)
	env["P4SAMD_WEBHOOK_SECRET"] = "whsec_" + base64.StdEncoding.EncodeToString([]byte(p4samdWebhookKey))
	proc := launchIBDM(t, env, "run", "p4samd", "--include-internal-mappings=all")

	products.waitArrived(t, commandTimeout)
	proc.signal(t, syscall.SIGTERM)

	status := proc.wait(t, commandTimeout)
	stderr := proc.stderr.String()
	require.Equal(t, exitStatus{code: 0}, status, "stderr:\n%s", stderr)
	assert.Equal(t, 1, countLogs(proc.logs(), levelDebug, "webhook setup interrupted"), "stderr:\n%s", stderr)
	assert.Zero(t, countLogsAtLevel(proc.logs(), levelError), "stderr:\n%s", stderr)
	assert.Empty(t, catalog.received())
}
