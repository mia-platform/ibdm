// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	webhookTestSecret = "whsec_dGVzdC13ZWJob29rLXNlY3JldA=="

	sectionID          = "00000010-0000-4000-8000-000000000000"
	manualFindingID    = "00000062-0000-4000-8000-000000000000"
	deletedRiskID      = "0000002f-0000-4000-8000-000000000000"
	orphanMeasureID    = "0000003f-0000-4000-8000-000000000000"
	goneID             = "000000ff-0000-4000-8000-000000000000"
	otherVersionID     = "000000b0-0000-4000-8000-000000000000"
	changeRequestID    = "000000c1-0000-4000-8000-000000000000"
	webhookTestTimeout = 10 * time.Second
)

// signedHeaders returns the headers P4SaMD sends with body.
func signedHeaders(key []byte, id, timestamp string, body []byte) http.Header {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + timestamp + "." + string(body)))

	headers := http.Header{}
	headers.Set(webhookIDHeader, id)
	headers.Set(webhookTimestampHeader, timestamp)
	headers.Set(webhookSignatureHeader, "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return headers
}

// safeBuffer is a buffer that the webhook can write to while a test reads it.
type safeBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// webhookRun is a webhook under test.
type webhookRun struct {
	stream *webhookStream
	ctx    context.Context //nolint:containedctx // the context of the handler, for the whole test
	stop   context.CancelFunc
	logs   *safeBuffer

	mu   sync.Mutex
	data []source.Data
}

// startWebhook sets up the webhook of a source that reads fake, with every data type and the
// configuration changed by configure.
func startWebhook(t *testing.T, fake *fakeP4SaMD, types map[string]source.MappingExtras, configure func(*config)) *webhookRun {
	t.Helper()

	cfg := testConfig(fake.server.URL)
	cfg.WebhookSecret = webhookTestSecret
	cfg.WebhookPath = "/p4samd/webhook"
	cfg.WebhookDebounce = time.Millisecond
	if configure != nil {
		configure(&cfg)
	}

	run := &webhookRun{logs: &safeBuffer{}}
	log := logger.NewLogger(run.logs)
	log.SetLevel(logger.TRACE)
	run.ctx = logger.WithContext(t.Context(), log)

	intake, stop := context.WithCancel(run.ctx)
	t.Cleanup(stop)
	run.stop = stop

	stream, err := newTestSource(cfg).newWebhookStream(intake, types, nil)
	require.NoError(t, err)
	stream.send = func(ctx context.Context, data source.Data) error {
		run.mu.Lock()
		defer run.mu.Unlock()
		run.data = append(run.data, data)
		return ctx.Err()
	}
	run.stream = stream
	t.Cleanup(func() { run.settle(t) })
	return run
}

// deliver sends a signed event to the webhook.
func (r *webhookRun) deliver(t *testing.T, eventType string, data map[string]any) {
	t.Helper()
	require.NoError(t, r.deliverBody(t, map[string]any{"specversion": "1.0", "type": eventType, "data": data}))
}

// deliverBody signs body and sends it to the webhook.
func (r *webhookRun) deliverBody(t *testing.T, body any) error {
	t.Helper()

	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	headers := signedHeaders(r.stream.key, "evt_1", strconv.FormatInt(time.Now().Unix(), 10), encoded)
	return r.stream.handle(r.ctx, headers, encoded)
}

// change sends the event of an operation on an entity of the active version.
func (r *webhookRun) change(t *testing.T, entityType, operation, id string) {
	t.Helper()
	r.deliver(t, "io.mia-care.p4samd."+entityType+"."+operation, changeEvent(entityType, operation, id))
}

// link sends the event of an operation on a trace link.
func (r *webhookRun) link(t *testing.T, operation, sourceType, sourceID, linkType, targetType, targetID string) {
	t.Helper()
	data := changeEvent(entityLink, operation, goneID)
	data["versionId"] = nil
	data["link"] = map[string]any{
		"linkId": goneID, "linkType": linkType, "sourceType": sourceType, "sourceId": sourceID, "targetType": targetType, "targetId": targetID,
	}
	r.deliver(t, "io.mia-care.p4samd.traceability_link."+operation, data)
}

// bulk sends the event of an operation that changed many entities of the given types.
func (r *webhookRun) bulk(t *testing.T, entityTypes ...string) {
	t.Helper()
	data := changeEvent(entityProject, operationBulkChanged, cardioID)
	data["scope"] = map[string]any{"entityTypes": entityTypes, "count": 60, "reason": "batch"}
	r.deliver(t, "io.mia-care.p4samd.project.bulk_changed", data)
}

// changeEvent returns the data of an event, with every key P4SaMD sends.
func changeEvent(entityType, operation, id string) map[string]any {
	return map[string]any{
		"tenantId": goneID, "projectId": cardioID, "versionId": versionID, "versionType": "workspace", "entityType": entityType,
		"entityId": id, "displayId": nil, "operation": operation, "actorId": goneID, "link": nil, "scope": nil,
	}
}

// settle waits until the webhook has nothing left to do, and returns what it emitted since the last
// call.
func (r *webhookRun) settle(t *testing.T) syncResult {
	t.Helper()

	require.Eventually(t, func() bool {
		r.stream.mu.Lock()
		defer r.stream.mu.Unlock()
		for _, queue := range r.stream.products {
			queue.mu.Lock()
			busy := queue.changesRunning || queue.resyncRunning
			queue.mu.Unlock()
			if busy {
				return false
			}
		}
		return true
	}, webhookTestTimeout, time.Millisecond)
	return r.emitted()
}

// emitted returns what the webhook emitted since the last call.
func (r *webhookRun) emitted() syncResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	data := r.data
	r.data = nil
	return syncResult{data: data, logs: r.logs.String()}
}

// summary describes what was emitted, one line per emission.
func summary(result syncResult) []string {
	lines := make([]string, 0, len(result.data))
	for _, data := range result.data {
		sign := "+"
		if data.Operation == source.DataOperationDelete {
			sign = "-"
		}
		id := func(key string) string {
			return data.Values[key].(map[string]any)[keyID].(string)[6:8]
		}
		switch data.Type {
		case traceLinkType:
			lines = append(lines, sign+id("source")+" "+data.Values["relationshipType"].(string)+" "+id("target"))
		case requirementParentType:
			line := sign + "parent of " + id("requirement")
			if data.Operation == source.DataOperationUpsert {
				line += " is " + id("parent")
			}
			lines = append(lines, line)
		default:
			lines = append(lines, sign+data.Type+" "+id(itemKeys[data.Type]))
		}
	}
	return lines
}

func TestWebhookEvents(t *testing.T) {
	t.Parallel()

	change := func(entityType, operation, id string) func(*testing.T, *webhookRun) {
		return func(t *testing.T, run *webhookRun) {
			t.Helper()
			run.change(t, entityType, operation, id)
		}
	}
	link := func(operation, sourceType, sourceID, linkType, targetType, targetID string) func(*testing.T, *webhookRun) {
		return func(t *testing.T, run *webhookRun) {
			t.Helper()
			run.link(t, operation, sourceType, sourceID, linkType, targetType, targetID)
		}
	}
	scope := func(value string) func(*config) {
		return func(cfg *config) { cfg.TestScope = value }
	}

	testCases := map[string]struct {
		configure func(*config)
		act       func(t *testing.T, run *webhookRun)
		expected  []string
	}{
		"a product": {act: change(entityProject, operationUpdated, cardioID), expected: []string{"+product a1"}},
		"a requirement whose parent makes a stored link redundant": {
			act:      change(entityRequirement, operationUpdated, softwareRequirementID),
			expected: []string{"+requirement 13", "+parent of 13 is 12", "-13 satisfaction 12"},
		},
		"a requirement under a section": {
			act: change(entityRequirement, operationCreated, usersRequirementID), expected: []string{"+requirement 11", "-parent of 11"},
		},
		"a section":                           {act: change(entityRequirement, operationUpdated, sectionID)},
		"a deleted requirement":               {act: change(entityRequirement, operationDeleted, softwareRequirementID), expected: []string{"-requirement 13"}},
		"a requirement deleted since":         {act: change(entityRequirement, operationUpdated, goneID), expected: []string{"-requirement ff"}},
		"a risk":                              {act: change(entityRisk, operationUpdated, riskID), expected: []string{"+risk 21"}},
		"a deleted risk takes its measures":   {act: change(entityRisk, operationDeleted, deletedRiskID), expected: []string{"-risk 2f", "-controlMeasure 3f"}},
		"a control measure":                   {act: change(entityControlMeasure, operationUpdated, controlMeasureID), expected: []string{"+controlMeasure 31"}},
		"a control measure of a deleted risk": {act: change(entityControlMeasure, operationUpdated, orphanMeasureID), expected: []string{"-controlMeasure 3f"}},
		"a control measure deleted since":     {act: change(entityControlMeasure, operationUpdated, goneID), expected: []string{"-controlMeasure ff"}},
		"a test case":                         {act: change(entityTest, operationUpdated, linkedTestID), expected: []string{"+testCase 41"}},
		"a test case out of scope":            {act: change(entityTest, operationUpdated, unitTestID)},
		"a test case deleted since":           {act: change(entityTest, operationUpdated, goneID), expected: []string{"-testCase ff"}},
		"a unit test with every test in scope": {
			configure: scope(testScopeAll), act: change(entityTest, operationUpdated, unitTestID), expected: []string{"+testCase 42"},
		},
		"a test case with no test in scope":         {configure: scope(testScopeNone), act: change(entityTest, operationDeleted, linkedTestID)},
		"a software item":                           {act: change(entitySoftwareItem, operationUpdated, unitItemID), expected: []string{"+softwareItem 52", "+52 association 61", "-61 affect 52"}},
		"a software item deleted since":             {act: change(entitySoftwareItem, operationUpdated, goneID), expected: []string{"-softwareItem ff"}},
		"a finding":                                 {act: change(entityFinding, operationUpdated, scanFindingID), expected: []string{"+vulnerabilityFinding 61"}},
		"a finding of a git ref that is not active": {act: change(entityFinding, operationUpdated, goneID), expected: []string{"-vulnerabilityFinding ff"}},
		"an SBOM":                           {act: change(entitySbom, operationCreated, sbomID), expected: []string{"+sbom 71"}},
		"a generated document":              {act: change(entityDocument, operationCreated, generatedDocumentID), expected: []string{"+document 81"}},
		"a design file":                     {act: change(entityDesignFile, operationUpdated, designFileID), expected: []string{"+document 91", "+softwareItem 52"}},
		"an SBOM that is not completed yet": {act: change(entitySbom, operationCreated, goneID)},
		"a deleted design file":             {act: change(entityDesignFile, operationDeleted, designFileID), expected: []string{"-document 91"}},
		"a link that brings a test case into scope": {
			act:      link(operationLinked, entityTest, linkedTestID, "verifies", entityRequirement, softwareRequirementID),
			expected: []string{"+testCase 41", "+41 verification 13", "+41 verification 52"},
		},
		"a deleted link that P4SaMD also stores from the other end": {
			act:      link(operationUnlinked, entityRequirement, softwareRequirementID, "verified_by", entityTest, linkedTestID),
			expected: []string{"+testCase 41", "+41 verification 13", "+41 verification 52"},
		},
		"a deleted link that takes a test case out of scope": {
			act:      link(operationUnlinked, entityTest, unitTestID, "verifies", entityRequirement, softwareRequirementID),
			expected: []string{"-testCase 42", "-42 verification 13"},
		},
		"a deleted link of a test case with every test in scope": {
			configure: scope(testScopeAll),
			act:       link(operationUnlinked, entityTest, unitTestID, "verifies", entityRequirement, softwareRequirementID),
			expected:  []string{"-42 verification 13"},
		},
		"a link of a test case with no test in scope": {
			configure: scope(testScopeNone), act: link(operationLinked, entityTest, linkedTestID, "verifies", entityRequirement, softwareRequirementID),
		},
		"a new link": {
			act:      link(operationLinked, entitySoftwareItem, unitItemID, "implements", entityRequirement, softwareRequirementID),
			expected: []string{"+52 implementation 13"},
		},
		"a deleted link": {
			act:      link(operationUnlinked, entitySoftwareItem, unitItemID, "implements", entityRequirement, usersRequirementID),
			expected: []string{"-52 implementation 11"},
		},
		"a link that repeats the parent": {
			act:      link(operationLinked, entityRequirement, systemRequirementID, "satisfied_by", entityRequirement, softwareRequirementID),
			expected: []string{"-13 satisfaction 12"},
		},
		"a link to an item that was deleted": {
			act:      link(operationLinked, entityControlMeasure, orphanMeasureID, "implements", entityRequirement, usersRequirementID),
			expected: []string{"-3f implementation 11"},
		},
		"a link between a finding and a SOUP": {
			act:      link(operationLinked, entityFinding, scanFindingID, "related_to", entitySoftwareItem, soupItemID),
			expected: []string{"+61 affect 53", "-53 association 61"},
		},
		"a link between a finding and the item it was found in": {
			act:      link(operationLinked, entityFinding, scanFindingID, "related_to", entitySoftwareItem, unitItemID),
			expected: []string{"+52 association 61", "-61 affect 52"},
		},
		"a deleted link between a finding and a software item": {
			act:      link(operationUnlinked, entityFinding, manualFindingID, "related_to", entitySoftwareItem, soupItemID),
			expected: []string{"-53 association 62", "-62 affect 53"},
		},
		"a deleted link of another type between a finding and a SOUP": {
			act:      link(operationUnlinked, entitySoftwareItem, soupItemID, "implements", entityFinding, scanFindingID),
			expected: []string{"-53 implementation 61"},
		},
		"a link to a change request": {act: link(operationLinked, entityRisk, riskID, "related_to", entityChangeRequest, changeRequestID)},
		"a link of an unknown type":  {act: link(operationLinked, entityRequirement, usersRequirementID, "supersedes", entityRequirement, systemRequirementID)},
		"a change request":           {act: change(entityChangeRequest, operationCreated, changeRequestID)},
		"an unknown entity type":     {act: change("hazard_log", operationCreated, goneID)},
		"an unknown operation":       {act: change(entityRequirement, "archived", softwareRequirementID)},
		"an item of another version": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				for _, entityType := range []string{entityRequirement, entityRisk, entityControlMeasure, entityTest, entityFinding, entitySbom, entityDocument} {
					data := changeEvent(entityType, operationUpdated, goneID)
					data["versionId"] = otherVersionID
					run.deliver(t, "x", data)
				}
			},
		},
		"the deletion of an item of another version, and a software item, which has no version": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				for _, data := range []map[string]any{
					changeEvent(entityRequirement, operationDeleted, softwareRequirementID),
					changeEvent(entitySoftwareItem, operationUpdated, soupItemID),
				} {
					data["versionId"] = otherVersionID
					run.deliver(t, "x", data)
				}
			},
			expected: []string{"-requirement 13", "+softwareItem 53", "+61 affect 53", "-53 association 61"},
		},
		"a product that is not configured": {
			configure: func(cfg *config) { cfg.ProjectIDs = []string{glucoseID} },
			act:       change(entityRequirement, operationDeleted, softwareRequirementID),
		},
		"a product without an active version": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				for _, data := range []map[string]any{
					changeEvent(entityProject, operationUpdated, glucoseID),
					changeEvent(entitySoftwareItem, operationUpdated, unitItemID),
				} {
					data["projectId"] = glucoseID
					run.deliver(t, "x", data)
				}
			},
			expected: []string{"+product a2"},
		},
		"an update that comes after the deletion": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.stream.config.WebhookDebounce = time.Hour
				run.change(t, entityRisk, operationDeleted, riskID)
				run.change(t, entityRisk, operationUpdated, riskID)
				run.stop()
			},
			expected: []string{"-risk 21", "-controlMeasure 31"},
		},
		"requirements added in bulk": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.bulk(t, entityRequirement)
			},
			expected: []string{"+requirement 11", "+requirement 12", "+requirement 13", "+parent of 12 is 11", "+parent of 13 is 12"},
		},
		"a test report": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.bulk(t, entityTest)
			},
			expected: []string{"+testCase 41", "+41 verification 13", "+41 verification 52"},
		},
		"a test report with no test in scope": {
			configure: scope(testScopeNone),
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.bulk(t, entityTest)
			},
		},
		"links added in bulk": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.bulk(t, entityLink, "hazard_log")
			},
			expected: []string{
				"+testCase 41", "+41 verification 13", "+52 implementation 13", "+13 specification 31", "+31 mitigation 21", "+61 cause 21",
				"+61 affect 53", "+52 association 61", "+11 association 13", "+41 verification 52",
			},
		},
		"unknown entities changed in bulk": {
			act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.bulk(t, "hazard_log")
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := startWebhook(t, newFakeP4SaMD(t, nil), allTypes(), test.configure)
			test.act(t, run)
			result := run.settle(t)
			assert.ElementsMatch(t, test.expected, summary(result))
			assert.NotContains(t, result.logs, `"level":"error"`)
			assert.NotContains(t, strings.ToLower(result.logs), "error applying")
		})
	}
}

// TestWebhookEmitsWhatASyncEmits sends one event for everything in the product and compares the
// result with a sync.
func TestWebhookEmitsWhatASyncEmits(t *testing.T) {
	t.Parallel()

	index := func(result syncResult) map[string]map[string]any {
		values := make(map[string]map[string]any)
		for _, data := range result.data {
			if data.Operation == source.DataOperationUpsert {
				key, _ := emissionKeys(data)
				values[key] = data.Values
			}
		}
		return values
	}

	fake := newFakeP4SaMD(t, nil)
	run := startWebhook(t, fake, allTypes(), func(cfg *config) { cfg.ProjectIDs = []string{cardioID} })
	cfg := testConfig(fake.server.URL)
	cfg.ProjectIDs = []string{cardioID}
	synced := runSync(t, newTestSource(cfg), allTypes())
	require.NoError(t, synced.err)

	run.change(t, entityProject, operationUpdated, cardioID)
	for entityType, ids := range map[string][]string{
		entityRequirement:    {sectionID, usersRequirementID, systemRequirementID, softwareRequirementID},
		entityRisk:           {riskID},
		entityControlMeasure: {controlMeasureID},
		entityTest:           {linkedTestID, unitTestID, changeTestID},
		entitySoftwareItem:   {systemItemID, unitItemID, soupItemID},
		entityFinding:        {scanFindingID, manualFindingID},
		entitySbom:           {sbomID},
		entityDocument:       {generatedDocumentID},
		entityDesignFile:     {designFileID},
	} {
		for _, id := range ids {
			run.change(t, entityType, operationUpdated, id)
		}
	}
	for _, file := range []string{"links-1.json", "links-2.json"} {
		for _, link := range fixtureLinks(t, file) {
			run.link(t, operationLinked, link.ItemType, link.ItemID, link.LinkType, link.TargetType, link.TargetID)
		}
	}
	result := run.settle(t)

	assert.Equal(t, index(synced), index(result))
	encoded, err := json.Marshal(result.data)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), regulatedMarker)
	assert.NotContains(t, result.logs, regulatedMarker)
	assert.NotContains(t, result.logs, "test-secret")
	assert.NotContains(t, result.logs, webhookTestSecret)
}

// fixtureLinks returns the trace links of a fixture.
func fixtureLinks(t *testing.T, file string) []traceabilityLink {
	t.Helper()

	recorder := newFakeP4SaMD(t, nil)
	query := "?versionId=" + versionID
	if file == "links-2.json" {
		query += "&cursor=cursor-2"
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, recorder.server.URL+cardioPath+"/traceability-links/export"+query, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	var page envelope[linkPage]
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&page))
	require.NotEmpty(t, page.Data.Items)
	return page.Data.Items
}

// TestWebhookFailuresDeleteNothing checks that a failed read is never taken for a missing item.
func TestWebhookFailuresDeleteNothing(t *testing.T) {
	t.Parallel()

	answers := map[string]http.HandlerFunc{
		"status 500": answer(http.StatusInternalServerError, `{"error":{"code":"internal","message":"`+regulatedMarker+`"}}`),
		// P4SaMD always gives a code: this is a proxy without a route to it.
		"status 404": answer(http.StatusNotFound, "<html>"+regulatedMarker+"</html>"),
	}
	testCases := map[string]struct {
		path     string
		act      func(t *testing.T, run *webhookRun)
		expected []string
	}{
		"the product": {
			path: "", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
			},
		},
		"a requirement": {
			path: "/requirements/" + softwareRequirementID, act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
			},
		},
		"the parent of a requirement": {
			path: "/requirements/" + systemRequirementID, act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
			},
			expected: []string{"+requirement 13"},
		},
		"the risk of a control measure": {
			path: "/risks/" + riskID, act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityControlMeasure, operationUpdated, controlMeasureID)
			},
		},
		"the control measures of a deleted risk": {
			path: "/control-measures", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityRisk, operationDeleted, riskID)
			},
			expected: []string{"-risk 21"},
		},
		"the links of a test case": {
			path: "/traceability-links", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.link(t, operationUnlinked, entityTest, linkedTestID, "verifies", entityRequirement, softwareRequirementID)
			},
		},
		"the links of a changed requirement": {
			path: "/traceability-links", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
			},
			expected: []string{"+requirement 13", "+parent of 13 is 12"},
		},
		"an item a test case traces to": {
			path: "/requirements/" + softwareRequirementID, act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.link(t, operationLinked, entityTest, linkedTestID, "verifies", entityRequirement, softwareRequirementID)
			},
		},
		"the container of a software item": {
			path: "/software-items/" + systemItemID, act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entitySoftwareItem, operationUpdated, unitItemID)
			},
			expected: []string{"+52 association 61", "-61 affect 52"},
		},
		"a deletion with an unreadable product": {
			path: "", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityRequirement, operationDeleted, softwareRequirementID)
			},
			expected: []string{"-requirement 13"},
		},
		"the software item of a finding": {
			path: "/software-items/" + unitItemID, act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityFinding, operationUpdated, scanFindingID)
			},
		},
		"the findings": {
			path: "/security/vulnerabilities", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entityFinding, operationUpdated, scanFindingID)
			},
		},
		"the software items an SBOM can belong to": {
			path: "/software-items", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entitySbom, operationCreated, sbomID)
			},
		},
		"the SBOMs of another software item": {
			path: "/software-items/" + systemItemID + "/sbom/scans", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.change(t, entitySbom, operationCreated, sbomID)
			},
		},
		"the requirements of a bulk operation": {
			path: "/requirements", act: func(t *testing.T, run *webhookRun) {
				t.Helper()
				run.bulk(t, entityRequirement)
			},
		},
	}

	for name, test := range testCases {
		for status, broken := range answers {
			t.Run(name+", "+status, func(t *testing.T) {
				t.Parallel()

				fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{cardioPath + test.path: broken})
				run := startWebhook(t, fake, allTypes(), nil)
				test.act(t, run)
				result := run.settle(t)
				assert.ElementsMatch(t, test.expected, summary(result))
				assert.Contains(t, result.logs, status)
				assert.NotContains(t, result.logs, regulatedMarker)
			})
		}
	}
}

// TestWebhookTokenFailures checks that a refusal of the token endpoint, whatever its status, is not
// taken for one of what was to be read.
func TestWebhookTokenFailures(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			var refused atomic.Bool
			fake := newFakeP4SaMD(t, nil)
			fake.override(tokenPath, func(w http.ResponseWriter, r *http.Request) {
				if refused.Load() {
					answer(status, `{"error":"access_denied"}`)(w, r)
					return
				}
				// Already expired for the client, so that every request asks for a token.
				answer(http.StatusOK, `{"access_token":"test-token","token_type":"Bearer","expires_in":1}`)(w, r)
			})
			fake.override(cardioPath, func(w http.ResponseWriter, r *http.Request) {
				refused.Store(true)
				http.ServeFile(w, r, fixturesDir+"/project-cardio.json")
			})

			run := startWebhook(t, fake, allTypes(), nil)
			run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
			result := run.settle(t)
			assert.Empty(t, result.data)
			assert.Contains(t, result.logs, tokenPath+" returned status "+strconv.Itoa(status))
		})
	}
}

func TestWebhookOfAnUnreadableProduct(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]int{"not a member": http.StatusForbidden, "gone": http.StatusNotFound} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{cardioPath: answer(status, `{"error":{"code":"refused"}}`)})
			run := startWebhook(t, fake, allTypes(), nil)
			run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
			run.bulk(t, entityTest)
			result := run.settle(t)
			assert.Empty(t, result.data)
			assert.Contains(t, result.logs, "ignoring the changes of a product")
			assert.Zero(t, fake.calls(cardioPath+"/test-cases"))
		})
	}
}

// TestWebhookReadsABurstOnce checks that the events of a burst share their reads.
func TestWebhookReadsABurstOnce(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	run := startWebhook(t, fake, allTypes(), func(cfg *config) { cfg.WebhookDebounce = time.Hour })
	for range 5 {
		run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
		run.change(t, entityRequirement, operationUpdated, systemRequirementID)
	}
	run.stop()
	run.settle(t)
	for _, path := range []string{"", "/requirements/" + softwareRequirementID, "/requirements/" + systemRequirementID} {
		assert.Equal(t, 1, fake.calls(cardioPath+path), path)
	}
}

// TestWebhookEditDuringAResync checks that a resync, which read the product before some edits, does
// not undo them.
func TestWebhookEditDuringAResync(t *testing.T) {
	t.Parallel()

	reading, finish := make(chan struct{}), make(chan struct{})
	fake := newFakeP4SaMD(t, nil)
	staleList, err := io.ReadAll(openFixture(t, "requirements.json"))
	require.NoError(t, err)
	fake.override(cardioPath+"/requirements", func(w http.ResponseWriter, _ *http.Request) {
		close(reading)
		<-finish
		_, _ = w.Write(staleList)
	})

	run := startWebhook(t, fake, typesNamed(requirementType, requirementParentType), nil)
	run.bulk(t, entityRequirement)
	<-reading
	run.change(t, entityRequirement, operationDeleted, systemRequirementID)
	run.change(t, entityRequirement, operationUpdated, usersRequirementID)
	require.Eventually(t, func() bool {
		run.mu.Lock()
		defer run.mu.Unlock()
		return len(run.data) == 3
	}, webhookTestTimeout, time.Millisecond, "the edits do not wait for the resync")
	assert.ElementsMatch(t, []string{"-requirement 12", "+requirement 11", "-parent of 11"}, summary(run.emitted()))

	close(finish)
	assert.Equal(t, []string{"+requirement 13"}, summary(run.settle(t)),
		"neither the edited items, nor the relationships of the deleted one, are written again")
}

// TestWebhookEditsDoNotWaitForAResync checks that a resync with many reads leaves room for those of
// an edit.
func TestWebhookEditsDoNotWaitForAResync(t *testing.T) {
	t.Parallel()

	const risks, latency = 100, 20 * time.Millisecond
	items := make([]string, 0, risks)
	for i := range risks {
		items = append(items, fmt.Sprintf(`{"id":"%08x-0000-4000-8000-000000000000"}`, 0x1000+i))
	}
	fake := newFakeP4SaMD(t, nil)
	fake.override(cardioPath+"/risks", answer(http.StatusOK, fmt.Sprintf(`{"data":{"items":[%s],"total":%d}}`, strings.Join(items, ","), risks)))
	var details atomic.Int32
	reading := make(chan struct{})
	for i := range risks {
		id := fmt.Sprintf("%08x-0000-4000-8000-000000000000", 0x1000+i)
		fake.override(cardioPath+"/risks/"+id, func(w http.ResponseWriter, _ *http.Request) {
			if details.Add(1) == 1 {
				close(reading)
			}
			time.Sleep(latency)
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"versionId":%q}}`, id, versionID)
		})
	}

	run := startWebhook(t, fake, typesNamed(riskType, softwareItemType), nil)
	run.bulk(t, entityRisk)
	<-reading
	run.change(t, entitySoftwareItem, operationUpdated, systemItemID)
	require.Eventually(t, func() bool {
		run.mu.Lock()
		defer run.mu.Unlock()
		return len(run.data) > 0
	}, webhookTestTimeout, time.Millisecond)
	assert.Equal(t, []string{"+softwareItem 51"}, summary(run.emitted()))
	assert.Less(t, details.Load(), int32(risks/2), "most of the resync is still to be read")
	assert.Len(t, run.settle(t).data, risks)
}

// TestWebhookDeletionDuringAResync checks that nothing that refers to an item deleted during a
// resync is written, even when the item itself is not requested.
func TestWebhookDeletionDuringAResync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		types    []string
		entities []string
		slow     string
		deleted  map[string]string
		expected []string
	}{
		"what a software item contains": {
			types:    []string{softwareItemType, findingType, sbomType, documentType},
			entities: []string{entitySoftwareItem, entityFinding, entitySbom, entityDocument},
			slow:     "vulnerabilities",
			deleted:  map[string]string{unitItemID: entitySoftwareItem},
			expected: []string{"-softwareItem 52", "+softwareItem 51", "+softwareItem 53", "+document 81"},
		},
		"relationships without their items": {
			types:    []string{traceLinkType, requirementParentType},
			entities: []string{entityRequirement, entityLink},
			slow:     "links-1",
			deleted:  map[string]string{softwareRequirementID: entityRequirement, riskID: entityRisk},
			expected: []string{"+parent of 12 is 11", "+61 affect 53", "+52 association 61", "+41 verification 52"},
		},
	}
	paths := map[string]string{"vulnerabilities": "/security/vulnerabilities", "links-1": "/traceability-links/export"}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reading, finish := make(chan struct{}), make(chan struct{})
			fake := newFakeP4SaMD(t, nil)
			var once sync.Once
			fake.override(cardioPath+paths[test.slow], func(w http.ResponseWriter, r *http.Request) {
				once.Do(func() {
					close(reading)
					<-finish
				})
				file := test.slow
				if r.URL.Query().Get("cursor") != "" {
					file = "links-2"
				}
				http.ServeFile(w, r, fixturesDir+"/"+file+".json")
			})

			run := startWebhook(t, fake, typesNamed(test.types...), nil)
			run.bulk(t, test.entities...)
			<-reading
			for id, entityType := range test.deleted {
				run.change(t, entityType, operationDeleted, id)
			}
			close(finish)
			assert.ElementsMatch(t, test.expected, summary(run.settle(t)))
		})
	}
}

// TestWebhookResyncWaitsForTheBatch checks that a resync does not start while a batch, which could
// have read older data, is handled.
func TestWebhookResyncWaitsForTheBatch(t *testing.T) {
	t.Parallel()

	reading, finish := make(chan struct{}), make(chan struct{})
	fake := newFakeP4SaMD(t, nil)
	var once sync.Once
	fake.override(cardioPath+"/risks/"+riskID, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(reading)
			<-finish
		})
		http.ServeFile(w, r, fixturesDir+"/risk-0001.json")
	})

	run := startWebhook(t, fake, typesNamed(riskType, requirementType), nil)
	run.change(t, entityRisk, operationUpdated, riskID)
	<-reading
	run.bulk(t, entityRequirement)
	time.Sleep(50 * time.Millisecond)
	assert.Zero(t, fake.calls(cardioPath+"/requirements"))

	close(finish)
	assert.Equal(t, []string{"+risk 21", "+requirement 11", "+requirement 12", "+requirement 13"}, summary(run.settle(t)))
}

// TestWebhookDeletedRiskAndItsTests checks that the test cases linked only to the control measures of
// a deleted risk leave the linked scope with them.
func TestWebhookDeletedRiskAndItsTests(t *testing.T) {
	t.Parallel()

	for _, types := range [][]string{{riskType, controlMeasureType, testCaseType}, {testCaseType}} {
		fake := newFakeP4SaMD(t, nil)
		fake.override(cardioPath+"/traceability-links", answer(http.StatusOK, `{"data":{"items":[{"itemType":"test","itemId":"`+unitTestID+
			`","linkType":"verifies","targetType":"control_measure","targetId":"`+controlMeasureID+`"}],"total":1}}`))
		gone := answer(http.StatusNotFound, `{"error":{"code":"risk_not_found"}}`)

		run := startWebhook(t, fake, typesNamed(types...), nil)
		run.change(t, entityTest, operationUpdated, unitTestID)
		assert.Equal(t, []string{"+testCase 42"}, summary(run.settle(t)))

		fake.override(cardioPath+"/risks/"+riskID, gone)
		run.change(t, entityRisk, operationDeleted, riskID)
		expected := []string{"-testCase 42"}
		if len(types) > 1 {
			expected = append(expected, "-risk 21", "-controlMeasure 31")
		}
		assert.ElementsMatch(t, expected, summary(run.settle(t)))
	}
}

// TestWebhookSoupChange checks that the relationship with a finding follows the type of the software
// item.
func TestWebhookSoupChange(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	fake.override(cardioPath+"/software-items/"+soupItemID, answer(http.StatusOK, `{"data":{"id":"`+soupItemID+`","itemType":"software_unit"}}`))
	run := startWebhook(t, fake, typesNamed(traceLinkType), nil)
	run.change(t, entitySoftwareItem, operationUpdated, soupItemID)
	assert.ElementsMatch(t, []string{"+53 association 61", "-61 affect 53"}, summary(run.settle(t)))
}

// TestWebhookLinkToAnotherVersion checks that a link does not bring in an item of another version.
func TestWebhookLinkToAnotherVersion(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	fake.override(cardioPath+"/requirements/"+softwareRequirementID, answer(http.StatusOK,
		`{"data":{"id":"`+softwareRequirementID+`","itemType":"requirement","versionId":"`+otherVersionID+`"}}`))
	run := startWebhook(t, fake, allTypes(), nil)
	run.link(t, operationLinked, entitySoftwareItem, unitItemID, "implements", entityRequirement, softwareRequirementID)
	assert.Equal(t, []string{"-52 implementation 13"}, summary(run.settle(t)))
}

// TestWebhookResyncDuringAResync checks that an operation on many items that comes while another is
// read is read too, and that the requests stay within the limit, even of one.
func TestWebhookResyncDuringAResync(t *testing.T) {
	t.Parallel()

	reading, finish := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var inFlight, highest atomic.Int32
	fake := newFakeP4SaMD(t, nil)
	serve := func(file string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			highest.Store(max(highest.Load(), inFlight.Add(1)))
			defer inFlight.Add(-1)
			time.Sleep(5 * time.Millisecond)
			http.ServeFile(w, r, fixturesDir+"/"+file)
		}
	}
	requirements := serve("requirements.json")
	fake.override(cardioPath+"/requirements", func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(reading)
			<-finish
		})
		requirements(w, r)
	})
	fake.override(cardioPath+"/software-items", serve("software-items.json"))
	fake.override(cardioPath+"/risks/"+riskID, serve("risk-0001.json"))

	run := startWebhook(t, fake, typesNamed(requirementType, softwareItemType, riskType), func(cfg *config) { cfg.MaxConcurrency = 1 })
	run.bulk(t, entityRequirement)
	<-reading
	run.bulk(t, entitySoftwareItem)
	run.change(t, entityRisk, operationUpdated, riskID)
	close(finish)
	assert.ElementsMatch(t, []string{
		"+requirement 11", "+requirement 12", "+requirement 13", "+risk 21", "+softwareItem 51", "+softwareItem 52", "+softwareItem 53",
	}, summary(run.settle(t)))
	assert.Equal(t, int32(1), highest.Load())
}

// TestWebhookStopDuringAResync checks that a resync being read ends at once when ibdm stops.
func TestWebhookStopDuringAResync(t *testing.T) {
	t.Parallel()

	reading, finish := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(finish) })
	fake := newFakeP4SaMD(t, nil)
	fake.override(cardioPath+"/requirements", func(_ http.ResponseWriter, r *http.Request) {
		close(reading)
		select {
		case <-r.Context().Done():
		case <-finish:
		}
	})

	run := startWebhook(t, fake, allTypes(), nil)
	run.bulk(t, entityRequirement)
	<-reading
	run.stop()
	result := run.settle(t)
	assert.Empty(t, result.data)
	assert.Contains(t, result.logs, "left to the next sync")
}

func TestWebhookVersionChanges(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	run := startWebhook(t, fake, typesNamed(productType, softwareItemType), nil)
	everything := []string{"+product a1", "+softwareItem 51", "+softwareItem 52", "+softwareItem 53"}

	product := everything[:1]
	run.change(t, entityProject, operationUpdated, cardioID)
	assert.Equal(t, product, summary(run.settle(t)))

	run.change(t, entityVersion, operationUpdated, versionID)
	assert.Equal(t, append(slices.Clone(product), everything...), summary(run.settle(t)),
		"the version could have changed before the start")

	run.change(t, entityVersion, operationUpdated, versionID)
	assert.Equal(t, product, summary(run.settle(t)), "only the status of the version can have changed")

	for _, changed := range []string{`"name": "Workspace 3.0"`, `"id": "` + otherVersionID + `"`} {
		content, err := io.ReadAll(openFixture(t, "project-cardio.json"))
		require.NoError(t, err)
		key, _, _ := strings.Cut(changed, ":")
		old := map[string]string{`"name"`: `"name": "Workspace 2.0"`, `"id"`: `"id": "` + versionID + `"`}[key]
		require.Contains(t, string(content), old)
		fake.override(cardioPath, answer(http.StatusOK, strings.ReplaceAll(string(content), old, changed)))
		run.change(t, entityProject, operationUpdated, cardioID)
		assert.Equal(t, append([]string{"+product a1"}, everything...), summary(run.settle(t)), "found by any event")
	}
}

func TestWebhookStop(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	run := startWebhook(t, fake, allTypes(), func(cfg *config) { cfg.WebhookDebounce = time.Hour })
	run.change(t, entityRisk, operationUpdated, riskID)
	run.bulk(t, entityTest)
	assert.Empty(t, run.emitted().data)

	run.stop()
	result := run.settle(t)
	assert.Equal(t, []string{"+risk 21"}, summary(result), "the changes do not wait, the resync is dropped")
	assert.Contains(t, result.logs, "left to the next sync")
	assert.NotContains(t, result.logs, "error")
}

// TestWebhookShutdownDeadline checks that nothing hangs when the context of the handler ends while
// the changes are read, and while they wait for the destination.
func TestWebhookShutdownDeadline(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	run := startWebhook(t, fake, allTypes(), nil)
	ctx, cancel := context.WithCancel(run.ctx)
	blocked := make(chan struct{}, 1)
	run.stream.send = func(ctx context.Context, _ source.Data) error {
		select {
		case blocked <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}
	run.ctx = ctx
	run.change(t, entityRisk, operationDeleted, riskID)
	run.change(t, entityRequirement, operationDeleted, softwareRequirementID)
	<-blocked
	run.change(t, entityTest, operationDeleted, linkedTestID)
	cancel()
	assert.NotContains(t, run.settle(t).logs, "error applying a change")
}

func TestWebhookHandlerAnswers(t *testing.T) {
	t.Parallel()

	run := startWebhook(t, newFakeP4SaMD(t, nil), allTypes(), nil)

	t.Run("a ping", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, run.deliverBody(t, map[string]any{"type": pingEventType, "data": map[string]any{"subscriptionId": goneID}}))
		assert.Contains(t, run.logs.String(), "P4SaMD tested the webhook")
	})
	t.Run("a wrong signature", func(t *testing.T) {
		t.Parallel()

		err := run.stream.handle(run.ctx, signedHeaders([]byte("other"), "evt_1", strconv.FormatInt(time.Now().Unix(), 10), nil), nil)
		require.ErrorIs(t, err, errInvalidSignature)
		require.ErrorIs(t, err, ErrP4SaMDSource)
	})

	without := func(key string) map[string]any {
		data := changeEvent(entityRequirement, operationUpdated, goneID)
		delete(data, key)
		return data
	}
	for name, body := range map[string]any{
		"not an object":            "text",
		"no product":               map[string]any{"data": without("projectId")},
		"no entity":                map[string]any{"data": without("entityId")},
		"an id that is not a UUID": map[string]any{"data": map[string]any{"projectId": "../admin"}},
		"a link event without it":  map[string]any{"data": changeEvent(entityLink, operationLinked, goneID)},
		"a bulk event without one": map[string]any{"data": changeEvent(entityProject, operationBulkChanged, goneID)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run.deliverBody(t, body), errInvalidEvent)
			assert.Empty(t, run.stream.products, "nothing is queued")
		})
	}
}

func TestWebhookEmitsOnlyTheRequestedTypes(t *testing.T) {
	t.Parallel()

	fake := newFakeP4SaMD(t, nil)
	run := startWebhook(t, fake, typesNamed(requirementType, "release"), nil)
	run.change(t, entityRequirement, operationUpdated, softwareRequirementID)
	run.change(t, entityRisk, operationUpdated, riskID)
	run.link(t, operationLinked, entityTest, linkedTestID, "verifies", entityRequirement, softwareRequirementID)
	run.bulk(t, entityRequirement, entityTest)
	assert.Equal(t, []string{"+requirement 13", "+requirement 11", "+requirement 12"}, firstAndSorted(summary(run.settle(t))))
	assert.Zero(t, fake.calls(cardioPath+"/risks/"+riskID))
	assert.Zero(t, fake.calls(cardioPath+"/test-cases"))
	assert.Zero(t, fake.calls(cardioPath+"/traceability-links"))
}

// firstAndSorted returns the distinct lines, starting from "+requirement 13".
func firstAndSorted(lines []string) []string {
	distinct := slices.Compact(slices.Sorted(slices.Values(lines)))
	return append([]string{"+requirement 13"}, slices.DeleteFunc(distinct, func(line string) bool { return line == "+requirement 13" })...)
}

func TestGetWebhook(t *testing.T) {
	t.Parallel()

	newSource := func(url string) *Source {
		cfg := testConfig(url)
		cfg.WebhookSecret = webhookTestSecret
		cfg.WebhookPath = "/hooks"
		return newTestSource(cfg)
	}

	t.Run("the route", func(t *testing.T) {
		t.Parallel()

		webhook, err := newSource(newFakeP4SaMD(t, nil).server.URL).GetWebhook(t.Context(), allTypes(), nil)
		require.NoError(t, err)
		assert.Equal(t, http.MethodPost, webhook.Method)
		assert.Equal(t, "/hooks", webhook.Path)
		assert.NotNil(t, webhook.Handler)
	})
	t.Run("no known type needs no connection", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, nil)
		_, err := newSource(fake.server.URL).GetWebhook(t.Context(), typesNamed("release"), nil)
		require.NoError(t, err)
		assert.Empty(t, fake.requests)
	})
	t.Run("no product is a warning", func(t *testing.T) {
		t.Parallel()

		var logs safeBuffer
		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{apiPrefix + "/projects": answer(http.StatusOK, `{"data":{"items":[],"total":0}}`)})
		_, err := newSource(fake.server.URL).GetWebhook(logger.WithContext(t.Context(), logger.NewLogger(&logs)), allTypes(), nil)
		require.NoError(t, err)
		assert.Contains(t, logs.String(), "can read no active product")
	})
	t.Run("a missing secret", func(t *testing.T) {
		t.Parallel()

		s := newSource("http://localhost")
		s.config.WebhookSecret = ""
		_, err := s.GetWebhook(t.Context(), allTypes(), nil)
		require.ErrorIs(t, err, ErrMissingEnvVariable)
		require.EqualError(t, err, "p4samd source: missing environment variable: P4SAMD_WEBHOOK_SECRET")
	})
	t.Run("a malformed secret", func(t *testing.T) {
		t.Parallel()

		s := newSource("http://localhost")
		s.config.WebhookSecret = "hidden"
		_, err := s.GetWebhook(t.Context(), allTypes(), nil)
		require.ErrorIs(t, err, errInvalidSecret)
	})
	t.Run("refused credentials", func(t *testing.T) {
		t.Parallel()

		fake := newFakeP4SaMD(t, map[string]http.HandlerFunc{tokenPath: answer(http.StatusUnauthorized, `{"error":"invalid_client"}`)})
		_, err := newSource(fake.server.URL).GetWebhook(t.Context(), allTypes(), nil)
		require.ErrorIs(t, err, ErrP4SaMDSource)
		require.ErrorContains(t, err, "401")
	})
	t.Run("a stop while it starts", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := newSource("http://localhost").GetWebhook(ctx, allTypes(), nil)
		require.ErrorIs(t, err, context.Canceled)
	})
}

// TestEveryTypeHasItsKeys keeps the tables of the webhook in step with the data types.
func TestEveryTypeHasItsKeys(t *testing.T) {
	t.Parallel()

	items := maps.Clone(dataTypes)
	delete(items, requirementParentType)
	delete(items, traceLinkType)
	assert.ElementsMatch(t, slices.Collect(maps.Keys(items)), slices.Collect(maps.Keys(itemKeys)))
	for itemType, kind := range linkItemKinds {
		assert.Equal(t, itemType, linkItemTypes[kind])
		assert.Equal(t, entityItemTypes[itemType], kindDataTypes[string(kind)])
		assert.Contains(t, entityDataTypes, itemType)
	}
}
