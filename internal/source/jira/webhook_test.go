// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	testWebhookSecret = "my-webhook-secret"
	testIssueID       = 10001

	// testSignalsJQL is the query of the quality signals mapping of the webhook tests.
	testSignalsJQL = "labels = backend"
	// testNarrowJQL is the query of an issue mapping the updated work item no longer matches.
	testNarrowJQL = "labels = frontend"
)

// fakeClock is the clock of the recompute timers: a timer fires only when the clock is advanced
// past it, in its own goroutine, as a real timer does.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Duration
	timers  []*fakeTimer
	running sync.WaitGroup
}

// fakeTimer is a timer of a fakeClock.
type fakeTimer struct {
	clock   *fakeClock
	at      time.Duration
	f       func()
	stopped bool
	fired   bool
}

func (c *fakeClock) afterFunc(d time.Duration, f func()) timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{clock: c, at: c.now + d, f: f}
	c.timers = append(c.timers, t)
	return t
}

// Stop implements timer.
func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped || t.fired {
		return false
	}
	t.stopped = true
	return true
}

// advance moves the clock by d and starts every timer due by then.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.stopped && !t.fired && t.at <= c.now {
			t.fired = true
			due = append(due, t)
		}
	}
	c.mu.Unlock()

	for _, t := range due {
		c.running.Go(t.f)
	}
}

// started returns the number of timers started so far.
func (c *fakeClock) started() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// settle waits for the timers started by advance to return.
func (c *fakeClock) settle() {
	c.running.Wait()
}

// sign returns the signature header of body.
func sign(body string) http.Header {
	mac := hmac.New(sha256.New, []byte(testWebhookSecret))
	mac.Write([]byte(body))
	header := http.Header{}
	header.Set(signatureHeader, signaturePrefix+hex.EncodeToString(mac.Sum(nil)))
	return header
}

// issueEvent returns a work item event of the work item with id in the project with projectID
// and projectKey, with the people, texts and change log Jira sends, which the source drops.
func issueEvent(event string, id int, projectID, projectKey string) string {
	return fmt.Sprintf(`{"timestamp":1768471200000,"webhookEvent":%q,"issue_event_type_name":"issue_generic",
		"user":{"name":"my-user","displayName":"My User","emailAddress":"my-user@example.com"},
		"issue":{"id":"%d","self":"https://jira.example.com/rest/api/2/issue/%d","key":"%s-%d",
			"fields":{"summary":"my summary","description":"my description","assignee":{"name":"my-user"},
				"project":{"id":"%s","key":"%s","name":"My Project"}}},
		"changelog":{"items":[{"field":"summary","fromString":"my old summary","toString":"my summary"}]},
		"comment":{"body":"my comment","author":{"name":"my-user"}}}`, event, id, id, projectKey, id-10000, projectID, projectKey)
}

// projectEvent returns a project event of the project with id and key, with its lead, which the
// source drops.
func projectEvent(event, id, key string) string {
	return fmt.Sprintf(`{"timestamp":1768471200000,"webhookEvent":%q,
		"project":{"self":"https://jira.example.com/rest/api/2/project/%s","id":%s,"key":%q,"name":"My Project",
			"projectLead":{"name":"my-user","displayName":"My User"},"assigneeType":"admin.assignee.type.unassigned"}}`, event, id, id, key)
}

// worklogEvent returns a worklog event of the work item with issueID started at started, with
// its author and comment, which the source drops.
func worklogEvent(event string, issueID int, started string) string {
	return fmt.Sprintf(`{"timestamp":1768471200000,"webhookEvent":%q,
		"worklog":{"self":"https://jira.example.com/rest/api/2/issue/%d/worklog/10600","author":{"name":"my-user","displayName":"My User"},
			"updateAuthor":{"name":"my-user"},"comment":"my worklog comment","started":%q,"timeSpent":"1h","timeSpentSeconds":3600,
			"id":"10600","issueId":"%d"}}`, event, issueID, started, issueID)
}

// issueReadRoute returns the route of the read of the work item with id asking for fields.
func issueReadRoute(id int, fields []string, body string) map[string][]fakeResponse {
	return map[string][]fakeResponse{
		getRoute(fmt.Sprintf("/issue/%d", id), url.Values{"fields": {strings.Join(fields, ",")}}): {{body: body}},
	}
}

// issueProjectRoute returns the route of the read of the project of the work item with id.
func issueProjectRoute(id int, projectID, projectKey string) map[string][]fakeResponse {
	return issueReadRoute(id, []string{fieldProject}, fmt.Sprintf(`{"id":"%d","key":"%s-1","fields":{"project":{"id":"%s","key":"%s"}}}`, id, projectKey, projectID, projectKey))
}

// membershipQuery returns the count matching the work item 10001 against fragment in PROJ.
func membershipQuery(fragment string) string {
	return fmt.Sprintf("id = %d AND %s", testIssueID, projectQuery(testProjectID, fragment))
}

// membershipValues returns the query of the count of query, naming the work item 10001 for
// reconciliation.
func membershipValues(query string) url.Values {
	values := searchValues(query, idField, idPageSize, "")
	values.Set(queryReconcileIssues, strconv.Itoa(testIssueID))
	return values
}

// membershipRouteKey returns the key of the route of the count of query matching the work item
// 10001.
func membershipRouteKey(query string) string {
	return getRoute(searchPath, membershipValues(query))
}

// membershipRoute returns the route of the count of query matching the work item 10001,
// answering total work items.
func membershipRoute(query string, total int) map[string][]fakeResponse {
	return map[string][]fakeResponse{membershipRouteKey(query): {{body: idPage("", idsFrom(30001, total)...)}}}
}

// projectSearchValues returns the query of the project search reading the project with key.
func projectSearchValues(key string) url.Values {
	return url.Values{
		queryKeys: {key}, queryStatus: projectStatuses, queryExpand: {projectExpand},
		queryMaxResults: {strconv.Itoa(projectSearchBatchSize)}, queryStartAt: {"0"},
	}
}

// qualityMapping is a quality signals mapping counting the work items of testSignalsJQL.
var qualityMapping = source.Extra{"metrics": []any{map[string]any{"name": "backend", "jql": testSignalsJQL, "aggregation": "count"}}}

// webhookRoutes returns the routes of a site with the projects PROJ and OPS, the validation of
// the queries of the webhook mappings, the reads of the work item 10001 of PROJ and the reads
// of the recompute of the signals and of the January hours of both projects.
func webhookRoutes(overrides ...map[string][]fakeResponse) map[string][]fakeResponse {
	january := newHoursMonth(2026, time.January, mustLocation(testTimeZone))
	routes := syncRoutes()
	for _, extra := range []map[string][]fakeResponse{
		issueReadRoute(testIssueID, testIssueFields, issueJSON(testIssueID, testProjectID, testProjectKey)),
		issueProjectRoute(testIssueID, testProjectID, testProjectKey),
		membershipRoute(membershipQuery(defaultIssuesJQL), 1),
		membershipRoute(membershipQuery(testNarrowJQL), 0),
		countRoute(projectQuery(testProjectID, testSignalsJQL), 2),
		countRoute(projectQuery(testOtherProjectID, testSignalsJQL), 5),
		monthSelections(testProjectID, january, "", []int{testIssueID}, nil),
		monthSelections(testOtherProjectID, january, "", nil, nil),
		worklogRoute(testIssueID, testWorklog{started: "2026-01-12T09:00:00.000+0100", seconds: 7200}),
	} {
		maps.Copy(routes, extra)
	}
	for _, override := range overrides {
		maps.Copy(routes, override)
	}
	return routes
}

// mustLocation returns the location of name, panicking when it is unknown.
func mustLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return location
}

// webhookTypes requests the project, issue, quality signals and worklog total data types.
func webhookTypes() map[string]source.MappingExtras {
	return map[string]source.MappingExtras{
		projectType:        {"projects": {}},
		issueType:          {"issues": {}},
		qualitySignalsType: {"quality": qualityMapping},
		worklogTotalType:   {"hours": {}},
	}
}

// withWebhookSecret sets the webhook secret of the settings.
func withWebhookSecret(s *sourceSettings) {
	s.webhook.secret = newCredential(testWebhookSecret)
}

// webhookHarness runs a webhook stream against a fake Jira, with a fake clock for its
// recomputes.
type webhookHarness struct {
	t *testing.T
	// ctx is the context the stream is started with, the context GetWebhook receives; cancel
	// ends it, as the pipeline does when ibdm starts stopping.
	ctx    context.Context
	cancel context.CancelFunc
	// handlerCtx is the context the deliveries are handled with, the context of the webhook
	// handler, which the cancellation of ctx does not reach; cancelHandler ends it, as the
	// pipeline does at the end of the grace period.
	handlerCtx    context.Context
	cancelHandler context.CancelFunc
	fake          *fakeJira
	clock         *fakeClock
	src           *Source
	stream        *webhookStream
	results       chan source.Data
	logs          *lockedBuffer
	// startRequests is the number of requests made to start the stream.
	startRequests int
	// background counts the work started after the deliveries, unless the harness starts it
	// with inflight.Go.
	background *sync.WaitGroup
}

// newWebhookHarness starts a webhook stream for typesToStream against routes, for the projects
// PROJ and OPS, with hours enabled and the settings changed by options. The work started after
// the deliveries is counted by the harness, which waits for it with wait.
func newWebhookHarness(t *testing.T, routes map[string][]fakeResponse, typesToStream map[string]source.MappingExtras, options ...func(*sourceSettings)) *webhookHarness {
	t.Helper()
	return startWebhookHarness(t, nil, routes, typesToStream, options...)
}

// newInflightWebhookHarness is newWebhookHarness with the work started after the deliveries
// started by inflight.Go, as in production: it is tracked by the inflight group of the context
// given to handle, and wait does not see it.
func newInflightWebhookHarness(t *testing.T, routes map[string][]fakeResponse, typesToStream map[string]source.MappingExtras) *webhookHarness {
	t.Helper()
	return startWebhookHarness(t, inflight.Go, routes, typesToStream)
}

// startWebhookHarness starts the harness of newWebhookHarness, starting the work after the
// deliveries with start, or counting it when start is nil.
func startWebhookHarness(t *testing.T, start startFunc, routes map[string][]fakeResponse, typesToStream map[string]source.MappingExtras, options ...func(*sourceSettings)) *webhookHarness {
	t.Helper()

	fake := newFakeJira(routes)
	base := []func(*sourceSettings){withProjects(testProjectKey, testOtherKey), withWebhookSecret, withHours(defaultHoursCloseDay, nil)}
	src, _ := newTestSource(t, fake, append(base, options...)...)
	clock := &fakeClock{}
	src.afterFunc = clock.afterFunc
	background := new(sync.WaitGroup)
	src.background = start
	if start == nil {
		src.background = func(ctx context.Context, work func(context.Context)) {
			background.Go(func() { work(ctx) })
		}
	}

	logCtx, logs := contextWithLogger(t)
	ctx, cancel := context.WithCancel(logCtx)
	handlerCtx, cancelHandler := context.WithCancel(logCtx)
	results := make(chan source.Data, 100)
	stream, err := src.startWebhookStream(ctx, typesToStream, results)
	require.NoError(t, err)

	h := &webhookHarness{
		t: t, ctx: ctx, cancel: cancel, handlerCtx: handlerCtx, cancelHandler: cancelHandler,
		fake: fake, clock: clock, src: src, stream: stream,
		results: results, logs: logs, startRequests: len(fake.recorded()), background: background,
	}
	t.Cleanup(func() {
		cancel()
		cancelHandler()
		h.wait()
		clock.settle()
		h.wait()
	})
	return h
}

// wait waits for the work the harness counted to end.
func (h *webhookHarness) wait() {
	h.background.Wait()
}

// deliver hands body, signed, to the webhook, and waits for its background work to end.
func (h *webhookHarness) deliver(body string) {
	h.t.Helper()

	require.NoError(h.t, h.stream.handle(h.handlerCtx, sign(body), []byte(body)))
	h.wait()
}

// fire lets the recompute delay pass and waits for the recomputes to end.
func (h *webhookHarness) fire() {
	h.clock.advance(h.src.webhook.recomputeDelay)
	h.clock.settle()
	h.wait()
}

// pending returns the number of recomputes waiting for their delay.
func (h *webhookHarness) pending() int {
	h.stream.recomputes.mu.Lock()
	defer h.stream.recomputes.mu.Unlock()
	return len(h.stream.recomputes.pending)
}

// requests returns the requests made since the stream started, as path and query.
func (h *webhookHarness) requests() []string {
	recorded := h.fake.recorded()[h.startRequests:]
	out := make([]string, 0, len(recorded))
	for _, request := range recorded {
		out = append(out, strings.TrimPrefix(request.path, testAPIRoot)+"?"+request.query.Encode())
	}
	return out
}

// emitted returns the data emitted so far.
func (h *webhookHarness) emitted() []source.Data {
	var data []source.Data
	for {
		select {
		case d := <-h.results:
			data = append(data, d)
		default:
			return data
		}
	}
}

// sent is the type, operation and targets of an emitted data.
type sent struct {
	dataType  string
	operation source.DataOperation
	mappings  []string
}

// emissionsOf summarises data.
func emissionsOf(data []source.Data) []sent {
	if len(data) == 0 {
		return nil
	}
	out := make([]sent, 0, len(data))
	for _, d := range data {
		out = append(out, sent{dataType: d.Type, operation: d.Operation, mappings: d.Mappings})
	}
	return out
}

// requestPath returns the path and query of a request for path relative to the API root.
func requestPath(path string, query url.Values) string {
	return path + "?" + query.Encode()
}

func TestGetWebhook(t *testing.T) {
	t.Parallel()

	t.Run("serves the configured path", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(webhookRoutes())
		src, _ := newTestSource(t, fake, withWebhookSecret, func(s *sourceSettings) { s.webhook.path = "/my/jira/webhook" })
		results := make(chan source.Data, 10)

		webhook, err := src.GetWebhook(t.Context(), map[string]source.MappingExtras{projectType: {}}, results)
		require.NoError(t, err)
		assert.Equal(t, http.MethodPost, webhook.Method)
		assert.Equal(t, "/my/jira/webhook", webhook.Path)

		body := projectEvent(eventProjectUpdated, testProjectID, testProjectKey)
		require.NoError(t, webhook.Handler(t.Context(), sign(body), []byte(body)))
		select {
		case d := <-results:
			assert.Equal(t, projectType, d.Type)
			assert.Equal(t, "live", valueAt(t, d, "project.status"))
		case <-time.After(promptly):
			t.Fatal("the project was not emitted")
		}
	})

	t.Run("default path", func(t *testing.T) {
		t.Parallel()

		src, _ := newTestSource(t, newFakeJira(nil), withWebhookSecret)
		webhook, err := src.GetWebhook(t.Context(), nil, make(chan source.Data))
		require.NoError(t, err)
		assert.Equal(t, "/jira/webhook", webhook.Path)
	})

	t.Run("missing secret", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(webhookRoutes())
		src, _ := newTestSource(t, fake)
		_, err := src.GetWebhook(t.Context(), webhookTypes(), make(chan source.Data))
		require.ErrorIs(t, err, ErrJiraSource)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		require.EqualError(t, err, "jira source: missing setting: /source/webhook/secret: required in run mode")
		assert.Empty(t, fake.recorded(), "nothing is read")
	})

	t.Run("failing connection check", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(connectionRoutes(fakeResponse{body: testServerInfo}, fakeResponse{status: http.StatusUnauthorized}))
		src, _ := newTestSource(t, fake, withWebhookSecret)
		_, err := src.GetWebhook(t.Context(), webhookTypes(), make(chan source.Data))
		require.ErrorIs(t, err, ErrJiraSource)
		assert.NotContains(t, err.Error(), testToken)
	})

	t.Run("hours without a time zone", func(t *testing.T) {
		t.Parallel()

		serverInfo := `{"deploymentType":"Cloud"}`
		fake := newFakeJira(withRoutes(webhookRoutes(), connectionRoutes(fakeResponse{body: serverInfo}, fakeResponse{body: testFieldList})))
		src, _ := newTestSource(t, fake, withWebhookSecret, withHours(defaultHoursCloseDay, nil))
		_, err := src.GetWebhook(t.Context(), webhookTypes(), make(chan source.Data))
		require.ErrorIs(t, err, ErrInvalidSettings)
	})

	t.Run("rate limited while validating", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(withRoutes(webhookRoutes(), map[string][]fakeResponse{
			parseRoute: {rateLimitedResponse},
		}))
		src, _ := newTestSource(t, fake, withWebhookSecret)
		_, err := src.GetWebhook(t.Context(), webhookTypes(), make(chan source.Data))
		require.ErrorIs(t, err, ErrRateLimited)
	})

	t.Run("cancelled while starting", func(t *testing.T) {
		t.Parallel()

		fake := newFakeJira(webhookRoutes())
		fake.hold = make(chan struct{})
		src, _ := newTestSource(t, fake, withWebhookSecret)
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			assert.Eventually(t, func() bool { return fake.currentInFlight() > 0 }, promptly, time.Millisecond)
			cancel()
		}()
		_, err := src.GetWebhook(ctx, webhookTypes(), make(chan source.Data))
		require.ErrorIs(t, err, ErrJiraSource)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("nothing requested reads nothing", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), map[string]source.MappingExtras{"unknown": {}})
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		h.deliver(projectEvent(eventProjectUpdated, testProjectID, testProjectKey))
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
		assert.Empty(t, h.fake.recorded())
		assert.Empty(t, h.emitted())
		assert.Zero(t, h.pending())
	})

	t.Run("invalid mapping is skipped", func(t *testing.T) {
		t.Parallel()

		types := map[string]source.MappingExtras{issueType: {"issues": {}, "broken": {"unknown": true}}}
		h := newWebhookHarness(t, webhookRoutes(), types)
		entries := entriesWithMessage(t, h.logs.String(), "a mapping is invalid, it is skipped")
		require.Len(t, entries, 1)
		assert.Equal(t, "broken", entries[0]["mapping"])

		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Equal(t, []sent{{issueType, source.DataOperationUpsert, []string{"issues"}}}, emissionsOf(h.emitted()))
	})
}

func TestWebhookRefusesUnsignedDeliveries(t *testing.T) {
	t.Parallel()

	body := issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey)
	otherMAC := hmac.New(sha256.New, []byte("my-other-secret"))
	otherMAC.Write([]byte(body))

	testCases := map[string]string{
		"missing":       "",
		"other secret":  signaturePrefix + hex.EncodeToString(otherMAC.Sum(nil)),
		"no prefix":     strings.TrimPrefix(sign(body).Get(signatureHeader), signaturePrefix),
		"other prefix":  "sha1=" + strings.TrimPrefix(sign(body).Get(signatureHeader), signaturePrefix),
		"not hex":       signaturePrefix + "my-signature",
		"other body":    sign(body + " ").Get(signatureHeader),
		"truncated mac": sign(body).Get(signatureHeader)[:20],
	}

	for name, signature := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
			headers := http.Header{}
			if signature != "" {
				headers.Set(signatureHeader, signature)
			}

			err := h.stream.handle(h.handlerCtx, headers, []byte(body))
			require.ErrorIs(t, err, ErrJiraSource)
			require.ErrorIs(t, err, errInvalidSignature)
			h.wait()

			assert.Empty(t, h.requests(), "nothing is read")
			assert.Empty(t, h.emitted())
			assert.Zero(t, h.pending())
			assert.Len(t, entriesWithMessage(t, h.logs.String(), "a webhook delivery has a missing or invalid signature, it is refused"), 1)
			assert.NotContains(t, h.logs.String(), "my summary")
			assert.NotContains(t, err.Error(), testWebhookSecret)
		})
	}
}

func TestWebhookRefusesUndecodableBodies(t *testing.T) {
	t.Parallel()

	h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
	body := `{"webhookEvent": "my secret words`
	err := h.stream.handle(h.handlerCtx, sign(body), []byte(body))
	require.ErrorIs(t, err, ErrJiraSource)
	assert.NotContains(t, err.Error(), "my secret words")
	assert.NotContains(t, h.logs.String(), "my secret words")
	assert.Empty(t, h.requests())
}

func TestWebhookIgnoresOtherEvents(t *testing.T) {
	t.Parallel()

	h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
	h.deliver(`{"webhookEvent":"comment_created","comment":{"body":"my comment"},"issue":{"id":"10001"}}`)
	assert.Empty(t, h.requests())
	assert.Empty(t, h.emitted())
	assert.Zero(t, h.pending())
	assert.Len(t, entriesWithMessage(t, h.logs.String(), "ignoring a webhook event the source does not act on"), 1)
}

func TestWebhookEvents(t *testing.T) {
	t.Parallel()

	issueRead := requestPath(issuePath+"10001", url.Values{"fields": {strings.Join(testIssueFields, ",")}})
	membership := requestPath(searchPath, membershipValues(membershipQuery(defaultIssuesJQL)))
	projectSearch := requestPath(projectSearchPath, projectSearchValues(testProjectKey))
	projectRead := requestPath(issuePath+"10001", url.Values{"fields": {fieldProject}})
	signalsCount := requestPath(searchPath, url.Values{"jql": {projectQuery(testProjectID, testSignalsJQL)}, "fields": {idField}, "maxResults": {"5000"}})
	worklogRead := requestPath(issuePath+"10001"+worklogPath, worklogQuery(0, testMonth(t, 2026, time.January)))

	signalsAndHours := []sent{
		{qualitySignalsType, source.DataOperationUpsert, nil},
		{worklogTotalType, source.DataOperationUpsert, nil},
	}

	testCases := map[string]struct {
		body              string
		requests          []string
		emissions         []sent
		recomputes        bool
		recomputeRequests []string
		recomputed        []sent
	}{
		eventProjectCreated: {
			body:      projectEvent(eventProjectCreated, testProjectID, testProjectKey),
			requests:  []string{projectSearch},
			emissions: []sent{{projectType, source.DataOperationUpsert, nil}},
		},
		eventProjectUpdated: {
			body:      projectEvent(eventProjectUpdated, testProjectID, testProjectKey),
			requests:  []string{projectSearch},
			emissions: []sent{{projectType, source.DataOperationUpsert, nil}},
		},
		eventProjectArchived: {
			body:      projectEvent(eventProjectArchived, testProjectID, testProjectKey),
			requests:  []string{projectSearch},
			emissions: []sent{{projectType, source.DataOperationUpsert, nil}},
		},
		eventProjectRestoredArchived: {
			body:      projectEvent(eventProjectRestoredArchived, testProjectID, testProjectKey),
			requests:  []string{projectSearch},
			emissions: []sent{{projectType, source.DataOperationUpsert, nil}},
		},
		eventProjectSoftDeleted: {
			body:      projectEvent(eventProjectSoftDeleted, testProjectID, testProjectKey),
			requests:  []string{projectSearch},
			emissions: []sent{{projectType, source.DataOperationUpsert, nil}},
		},
		eventProjectRestoredDeleted: {
			body:      projectEvent(eventProjectRestoredDeleted, testProjectID, testProjectKey),
			requests:  []string{projectSearch},
			emissions: []sent{{projectType, source.DataOperationUpsert, nil}},
		},
		eventProjectDeleted: {
			body: projectEvent(eventProjectDeleted, testProjectID, testProjectKey),
			emissions: []sent{
				{projectType, source.DataOperationDelete, nil},
				{qualitySignalsType, source.DataOperationDelete, nil},
				{worklogTotalType, source.DataOperationDelete, nil},
			},
		},
		eventIssueCreated: {
			body:              issueEvent(eventIssueCreated, testIssueID, testProjectID, testProjectKey),
			requests:          []string{issueRead, projectSearch, membership},
			emissions:         []sent{{issueType, source.DataOperationUpsert, nil}},
			recomputes:        true,
			recomputeRequests: []string{projectSearch, signalsCount},
			recomputed:        signalsAndHours,
		},
		eventIssueUpdated: {
			body:              issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey),
			requests:          []string{issueRead, projectSearch, membership},
			emissions:         []sent{{issueType, source.DataOperationUpsert, nil}},
			recomputes:        true,
			recomputeRequests: []string{projectSearch, signalsCount},
			recomputed:        signalsAndHours,
		},
		eventIssueDeleted: {
			body:              issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey),
			emissions:         []sent{{issueType, source.DataOperationDelete, nil}},
			recomputes:        true,
			recomputeRequests: []string{projectSearch, signalsCount},
			recomputed:        signalsAndHours,
		},
		eventWorklogCreated: {
			body:              worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"),
			requests:          []string{projectRead},
			recomputes:        true,
			recomputeRequests: []string{projectSearch, worklogRead},
			recomputed:        []sent{{worklogTotalType, source.DataOperationUpsert, nil}},
		},
		eventWorklogUpdated: {
			body:              worklogEvent(eventWorklogUpdated, testIssueID, "2026-01-12T09:00:00.000+0100"),
			requests:          []string{projectRead},
			recomputes:        true,
			recomputeRequests: []string{projectSearch, worklogRead},
			recomputed:        []sent{{worklogTotalType, source.DataOperationUpsert, nil}},
		},
		eventWorklogDeleted: {
			body:              worklogEvent(eventWorklogDeleted, testIssueID, "2026-01-12T09:00:00.000+0100"),
			requests:          []string{projectRead},
			recomputes:        true,
			recomputeRequests: []string{projectSearch, worklogRead},
			recomputed:        []sent{{worklogTotalType, source.DataOperationUpsert, nil}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
			h.deliver(tc.body)

			assert.Equal(t, tc.requests, nonNilList(h.requests()))
			data := h.emitted()
			assert.Equal(t, tc.emissions, emissionsOf(data))
			for _, d := range data {
				assert.Equal(t, testProjectKey, valueAt(t, d, "project.key"))
				assert.Equal(t, testProjectID, valueAt(t, d, "project.id"))
				assert.NotEmpty(t, valueAt(t, d, "site.key"))
				assert.Equal(t, testFixedTime, d.Time)
			}

			if !tc.recomputes {
				assert.Zero(t, h.pending())
				assert.Zero(t, h.clock.started())
				return
			}
			require.Equal(t, 1, h.pending())
			before := len(h.requests())
			h.fire()
			assert.Zero(t, h.pending())
			for _, request := range tc.recomputeRequests {
				assert.Contains(t, h.requests()[before:], request)
			}
			assert.Equal(t, tc.recomputed, emissionsOf(h.emitted()))
		})
	}
}

// nonNilList returns list, or an empty list when it is nil.
func nonNilList(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	return list
}

func TestWebhookEventValues(t *testing.T) {
	t.Parallel()

	t.Run("work item", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		data := h.emitted()
		require.Len(t, data, 1)
		assert.Equal(t, "10001", valueAt(t, data[0], "issue.id"))
		assert.Equal(t, "PROJ-1", valueAt(t, data[0], "issue.key"))
		assert.Equal(t, "/browse/PROJ-1", strings.TrimPrefix(valueAt(t, data[0], "issue.url").(string), h.src.site.url))
		assert.Equal(t, map[string]any{}, valueAt(t, data[0], "fields"))
	})

	t.Run("deleted work item", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		data := h.emitted()
		require.Len(t, data, 1)
		assert.Equal(t, map[string]any{keyID: "10001"}, data[0].Values[issueType])
	})

	t.Run("deleted project", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(projectEvent(eventProjectDeleted, testProjectID, testProjectKey))
		hours := byType(h.emitted(), worklogTotalType)
		require.Len(t, hours, 1)
		assert.Equal(t, "2026-01", valueAt(t, hours[0], "month"))
	})

	t.Run("recomputed hours", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
		h.fire()
		hours := byType(h.emitted(), worklogTotalType)
		require.Len(t, hours, 1)
		assert.Equal(t, "2026-01", valueAt(t, hours[0], "month"))
		assert.Equal(t, int64(7200), valueAt(t, hours[0], "totalSeconds"))
	})
}

func TestWebhookIssueLeavesAMappingQuery(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{issueType: {
		"stories":  {},
		"frontend": {"jql": testNarrowJQL},
	}}
	h := newWebhookHarness(t, webhookRoutes(), types)
	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))

	data := h.emitted()
	assert.ElementsMatch(t, []sent{
		{issueType, source.DataOperationUpsert, []string{"stories"}},
		{issueType, source.DataOperationDelete, []string{"frontend"}},
	}, emissionsOf(data))
	for _, d := range data {
		assert.Equal(t, "10001", valueAt(t, d, "issue.id"))
	}
	assert.Equal(t, 1, countPaths(h.requests(), issuePath+"10001?"), "the work item is read once for every mapping")
	assert.Zero(t, h.pending(), "nothing is recomputed without signals or hours")
}

func TestWebhookIssueSelectedFields(t *testing.T) {
	t.Parallel()

	fields := slices.Sorted(slices.Values(append(slices.Clone(testIssueFields), "customfield_10010")))
	types := map[string]source.MappingExtras{issueType: {"estimate": {"fields": []any{"customfield_10010"}}}}
	routes := webhookRoutes(issueReadRoute(testIssueID, fields, issueJSON(testIssueID, testProjectID, testProjectKey)))
	h := newWebhookHarness(t, routes, types)
	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))

	data := h.emitted()
	require.Len(t, data, 1)
	assert.Equal(t, map[string]any{"customfield_10010": float64(3)}, valueAt(t, data[0], "fields"))
}

func TestWebhookIssueSelectedFieldsPerGroup(t *testing.T) {
	t.Parallel()

	fields := slices.Sorted(slices.Values(append(slices.Clone(testIssueFields), "customfield_10010")))
	types := map[string]source.MappingExtras{issueType: {
		"stories":  {},
		"frontend": {"jql": testNarrowJQL, "fields": []any{"customfield_10010"}},
	}}
	routes := webhookRoutes(
		issueReadRoute(testIssueID, fields, issueJSON(testIssueID, testProjectID, testProjectKey)),
		membershipRoute(membershipQuery(testNarrowJQL), 1),
	)
	h := newWebhookHarness(t, routes, types)
	h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))

	data := h.emitted()
	require.Len(t, data, 2)
	for _, d := range data {
		if slices.Equal(d.Mappings, []string{"frontend"}) {
			assert.Equal(t, map[string]any{"customfield_10010": float64(3)}, valueAt(t, d, "fields"))
			continue
		}
		assert.Equal(t, map[string]any{}, valueAt(t, d, "fields"), "a mapping gets only the fields it asked for")
	}
}

func TestWebhookIgnoresProjectsOutsideTheScope(t *testing.T) {
	t.Parallel()

	testCases := map[string]string{
		eventProjectCreated:          projectEvent(eventProjectCreated, "10009", "OTHER"),
		eventProjectUpdated:          projectEvent(eventProjectUpdated, "10009", "OTHER"),
		eventProjectDeleted:          projectEvent(eventProjectDeleted, "10009", "OTHER"),
		eventProjectArchived:         projectEvent(eventProjectArchived, "10009", "OTHER"),
		eventProjectRestoredArchived: projectEvent(eventProjectRestoredArchived, "10009", "OTHER"),
		eventProjectSoftDeleted:      projectEvent(eventProjectSoftDeleted, "10009", "OTHER"),
		eventProjectRestoredDeleted:  projectEvent(eventProjectRestoredDeleted, "10009", "OTHER"),
		eventIssueCreated:            issueEvent(eventIssueCreated, 10090, "10009", "OTHER"),
		eventIssueUpdated:            issueEvent(eventIssueUpdated, 10090, "10009", "OTHER"),
		eventIssueDeleted:            issueEvent(eventIssueDeleted, 10090, "10009", "OTHER"),
	}

	for name, body := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
			h.deliver(body)
			assert.Empty(t, h.requests(), "no request")
			assert.Empty(t, h.emitted())
			assert.Zero(t, h.pending())
			assert.Len(t, entriesWithMessage(t, h.logs.String(), "the event concerns a project outside the configured ones, it is ignored"), 1)
		})
	}

	t.Run("worklog of a work item of another project", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(issueProjectRoute(10090, "10009", "OTHER")), webhookTypes())
		h.deliver(worklogEvent(eventWorklogCreated, 10090, "2026-01-12T09:00:00.000+0100"))
		assert.Equal(t, []string{requestPath(issuePath+"10090", url.Values{"fields": {fieldProject}})}, h.requests(),
			"only the project of the work item is read")
		assert.Zero(t, h.pending())
	})

	t.Run("work item moved to another project", func(t *testing.T) {
		t.Parallel()

		moved := issueReadRoute(testIssueID, testIssueFields, issueJSON(testIssueID, "10009", "OTHER"))
		h := newWebhookHarness(t, webhookRoutes(moved), webhookTypes())
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.emitted())
		assert.Zero(t, h.pending())
	})
}

func TestWebhookProjectDeleted(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{
		projectType:         {"projects": {}},
		qualitySignalsType:  {"quality": qualityMapping},
		securitySignalsType: {"security": qualityMapping, "per-component": {"scope": "component", "metrics": qualityMapping["metrics"]}},
		issueAggregateType:  {"aggregates": qualityMapping},
		componentType:       {"components": {}},
		issueType:           {"issues": {}},
		worklogTotalType:    {"hours": {}},
	}
	h := newWebhookHarness(t, webhookRoutes(), types, withHours(testWideCloseDay, nil))

	h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
	h.emitted()
	require.Equal(t, 1, h.pending())
	before := len(h.requests())

	h.deliver(projectEvent(eventProjectDeleted, testProjectID, testProjectKey))
	data := h.emitted()
	assert.Equal(t, []sent{
		{projectType, source.DataOperationDelete, nil},
		{qualitySignalsType, source.DataOperationDelete, nil},
		{securitySignalsType, source.DataOperationDelete, []string{"security"}},
		{issueAggregateType, source.DataOperationDelete, nil},
		{worklogTotalType, source.DataOperationDelete, nil},
		{worklogTotalType, source.DataOperationDelete, nil},
	}, emissionsOf(data), "the items of component scope stay")
	months := []any{valueAt(t, data[4], "month"), valueAt(t, data[5], "month")}
	assert.Equal(t, []any{"2025-12", "2026-01"}, months, "the open months only")
	for _, d := range data {
		assert.Equal(t, map[string]any{keyID: testProjectID, keyKey: testProjectKey}, d.Values[projectValuesKey])
	}
	assert.Empty(t, h.requests()[before:], "a deleted project is not read")

	assert.Zero(t, h.pending(), "the pending recompute of the project is dropped")
	h.fire()
	assert.Empty(t, h.requests()[before:])
	assert.Empty(t, h.emitted())
}

func TestWebhookWorklogMonths(t *testing.T) {
	t.Parallel()

	t.Run("frozen month", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		for _, event := range []string{eventWorklogCreated, eventWorklogUpdated, eventWorklogDeleted} {
			h.deliver(worklogEvent(event, testIssueID, "2025-12-30T09:00:00.000+0100"))
		}
		assert.Empty(t, h.requests(), "no request")
		assert.Zero(t, h.pending(), "no recompute")
		assert.Zero(t, h.clock.started())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the worklog is in a frozen month, nothing is recomputed"), 3)
	})

	t.Run("future month", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-02-02T09:00:00.000+0100"))
		assert.Zero(t, h.pending())
	})

	t.Run("previous month still open", func(t *testing.T) {
		t.Parallel()

		december := newHoursMonth(2025, time.December, mustLocation(testTimeZone))
		routes := webhookRoutes(monthSelections(testProjectID, december, "", []int{testIssueID}, nil))
		h := newWebhookHarness(t, routes, webhookTypes(), withHours(testWideCloseDay, nil))
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2025-12-30T09:00:00.000+0100"))
		h.fire()
		hours := byType(h.emitted(), worklogTotalType)
		require.Len(t, hours, 1, "only the month of the worklog")
		assert.Equal(t, "2025-12", valueAt(t, hours[0], "month"))
	})

	t.Run("month frozen before the recompute", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes(), withHours(testWideCloseDay, nil))
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2025-12-30T09:00:00.000+0100"))
		require.Equal(t, 1, h.pending())
		h.src.hours.closeDay = 10
		h.fire()
		assert.Empty(t, h.emitted())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the months of the changes are frozen, no hours are recomputed"), 1)
	})

	t.Run("hours not requested", func(t *testing.T) {
		t.Parallel()

		types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}
		h := newWebhookHarness(t, webhookRoutes(), types)
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
		assert.Empty(t, h.requests())
		assert.Zero(t, h.pending())
	})

	t.Run("hours disabled", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes(), func(s *sourceSettings) { s.hours.enabled = false })
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "hours are disabled, the worklogTotal data type is not read"), 1)
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
		assert.Empty(t, h.requests())
		assert.Zero(t, h.pending())
	})

	t.Run("worklog without a start time", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes(), withHours(testWideCloseDay, nil))
		h.deliver(`{"webhookEvent":"worklog_deleted","worklog":{"id":"10600","issueId":"10001"}}`)
		require.Equal(t, 1, h.pending())
		h.stream.recomputes.mu.Lock()
		for _, entry := range h.stream.recomputes.pending {
			assert.True(t, entry.request.allMonths, "every open month")
			assert.False(t, entry.request.signals)
		}
		h.stream.recomputes.mu.Unlock()
	})
}

func TestWebhookDebounce(t *testing.T) {
	t.Parallel()

	t.Run("ten events of one project", func(t *testing.T) {
		t.Parallel()

		types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}
		h := newWebhookHarness(t, webhookRoutes(), types)
		for range 10 {
			h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
			h.clock.advance(time.Second)
		}
		assert.Equal(t, 1, h.clock.started(), "the events join one timer")
		assert.Empty(t, h.emitted(), "nothing is recomputed before the delay")

		h.clock.advance(h.src.webhook.recomputeDelay - 10*time.Second)
		h.clock.settle()
		h.wait()
		data := h.emitted()
		assert.Equal(t, []sent{{qualitySignalsType, source.DataOperationUpsert, nil}}, emissionsOf(data))
		assert.Equal(t, 1, countPaths(h.requests(), searchPath+"?"), "one recompute")

		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Equal(t, 2, h.clock.started(), "an event after the recompute starts a new timer")
	})

	t.Run("delay not passed", func(t *testing.T) {
		t.Parallel()

		types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}
		h := newWebhookHarness(t, webhookRoutes(), types)
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		h.clock.advance(h.src.webhook.recomputeDelay - time.Second)
		h.clock.settle()
		h.wait()
		assert.Empty(t, h.emitted())
		assert.Equal(t, 1, h.pending())
	})

	t.Run("two projects", func(t *testing.T) {
		t.Parallel()

		types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}
		h := newWebhookHarness(t, webhookRoutes(), types)
		for range 3 {
			h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
			h.deliver(issueEvent(eventIssueDeleted, 10010, testOtherProjectID, testOtherKey))
		}
		assert.Equal(t, 2, h.pending())
		h.fire()

		data := h.emitted()
		require.Len(t, data, 2)
		keys := []any{valueAt(t, data[0], "project.key"), valueAt(t, data[1], "project.key")}
		assert.ElementsMatch(t, []any{testProjectKey, testOtherKey}, keys)
		assert.Equal(t, 2, countPaths(h.requests(), searchPath+"?"), "one recompute per project")
	})

	t.Run("duplicate delivery", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		body := issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey)
		h.deliver(body)
		first := h.emitted()
		h.deliver(body)
		second := h.emitted()
		assert.Equal(t, first, second, "the same delivery emits the same data")
		assert.Equal(t, 1, h.pending(), "and joins the same recompute")

		h.fire()
		assert.Equal(t, []sent{
			{qualitySignalsType, source.DataOperationUpsert, nil},
			{worklogTotalType, source.DataOperationUpsert, nil},
		}, emissionsOf(h.emitted()))
	})

	t.Run("signals and months are merged", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		h.emitted()
		require.Equal(t, 1, h.pending())
		h.fire()
		assert.Equal(t, []sent{
			{qualitySignalsType, source.DataOperationUpsert, nil},
			{worklogTotalType, source.DataOperationUpsert, nil},
		}, emissionsOf(h.emitted()))
	})
}

// countPaths counts the requests starting with prefix.
func countPaths(requests []string, prefix string) int {
	count := 0
	for _, request := range requests {
		if strings.HasPrefix(request, prefix) {
			count++
		}
	}
	return count
}

func TestWebhookAnswersBeforeTheWorkEnds(t *testing.T) {
	t.Parallel()

	h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
	hold := make(chan struct{})
	h.fake.mu.Lock()
	h.fake.hold = hold
	h.fake.mu.Unlock()

	body := projectEvent(eventProjectUpdated, testProjectID, testProjectKey)
	require.NoError(t, h.stream.handle(h.handlerCtx, sign(body), []byte(body)))
	require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond,
		"the project is read after the answer")
	assert.Empty(t, h.emitted())

	close(hold)
	h.wait()
	assert.Equal(t, []sent{{projectType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()))
}

// TestWebhookHandlerContextEnd checks that the work of a delivery and a recompute stop when the
// context of the handler ends, as it does at the end of the grace period.
func TestWebhookHandlerContextEnd(t *testing.T) {
	t.Parallel()

	t.Run("stops a running recompute", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		h.emitted()
		h.fake.mu.Lock()
		h.fake.hold = make(chan struct{})
		h.fake.mu.Unlock()

		h.clock.advance(h.src.webhook.recomputeDelay)
		require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond)

		h.cancelHandler()
		done := make(chan struct{})
		go func() {
			h.clock.settle()
			h.wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(promptly):
			t.Fatal("the recompute did not stop with the handler context")
		}
		assert.Empty(t, h.emitted())
		assert.Empty(t, entriesWithMessage(t, h.logs.String(), "a signals item cannot be computed, it is withheld"),
			"a recompute stopped by the end of its context is not reported as a failure")
	})

	t.Run("stops an event in progress", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.fake.mu.Lock()
		h.fake.hold = make(chan struct{})
		h.fake.mu.Unlock()

		body := issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey)
		require.NoError(t, h.stream.handle(h.handlerCtx, sign(body), []byte(body)))
		require.Eventually(t, func() bool { return h.fake.currentInFlight() == 1 }, promptly, time.Millisecond)
		h.cancelHandler()

		done := make(chan struct{})
		go func() {
			h.wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(promptly):
			t.Fatal("the event did not stop with the handler context")
		}
		assert.Empty(t, h.emitted())
		assert.Zero(t, h.pending())
	})
}

func TestWebhookStartupNamesWhatItDoesNotKeepCurrent(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{
		componentType:      {"components": {}},
		projectType:        {"projects": {}},
		qualitySignalsType: {"quality": qualityMapping},
		issueAggregateType: {"aged": {"metrics": []any{map[string]any{"name": "oldest", "jql": testSignalsJQL, "aggregation": "oldest"}}}},
	}
	h := newWebhookHarness(t, webhookRoutes(), types)

	entries := entriesWithMessage(t, h.logs.String(), notKeptCurrentMessage)
	require.Len(t, entries, 2)
	assert.Equal(t, componentType, entries[0]["type"])
	assert.Equal(t, "components", entries[0]["mapping"])
	assert.Equal(t, "INFO", strings.ToUpper(fmt.Sprint(entries[0]["@level"])))
	assert.Equal(t, issueAggregateType, entries[1]["type"])
	assert.Equal(t, "aged", entries[1]["mapping"])

	t.Run("without mappings", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), map[string]source.MappingExtras{componentType: {}})
		entries := entriesWithMessage(t, h.logs.String(), notKeptCurrentMessage)
		require.Len(t, entries, 1)
		assert.Equal(t, componentType, entries[0]["type"])
		assert.NotContains(t, entries[0], "mapping")
	})
}

func TestWebhookEventFailures(t *testing.T) {
	t.Parallel()

	t.Run("project read fails", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(map[string][]fakeResponse{getRoute(projectSearchPath, nil): {failingResponse}}), webhookTypes())
		h.deliver(projectEvent(eventProjectUpdated, testProjectID, testProjectKey))
		assert.Empty(t, h.emitted())
		entries := entriesWithMessage(t, h.logs.String(), "the project cannot be read, it is not emitted")
		require.Len(t, entries, 1)
		assert.Equal(t, testProjectKey, entries[0]["project"])
		assert.Equal(t, eventProjectUpdated, entries[0]["event"])
	})

	t.Run("work item read fails", func(t *testing.T) {
		t.Parallel()

		failing := map[string][]fakeResponse{getRoute(issuePath+"10001", url.Values{"fields": {strings.Join(testIssueFields, ",")}}): {failingResponse}}
		h := newWebhookHarness(t, webhookRoutes(failing), webhookTypes())
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.emitted())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the work item cannot be read, it is not emitted"), 1)
		assert.Equal(t, 1, h.pending(), "the project is still recomputed")
	})

	t.Run("work item not found", func(t *testing.T) {
		t.Parallel()

		types := map[string]source.MappingExtras{
			issueType:          {"stories": {}, "frontend": {"jql": testNarrowJQL}},
			qualitySignalsType: {"quality": qualityMapping},
		}
		notFound := map[string][]fakeResponse{
			getRoute(issuePath+"10001", url.Values{"fields": {strings.Join(testIssueFields, ",")}}): {{status: http.StatusNotFound, body: `{"errorMessages":["Issue Does Not Exist"]}`}},
		}
		for _, event := range []string{eventIssueCreated, eventIssueUpdated} {
			h := newWebhookHarness(t, webhookRoutes(notFound), types)
			h.deliver(issueEvent(event, testIssueID, testProjectID, testProjectKey))
			data := h.emitted()
			assert.ElementsMatch(t, []sent{
				{issueType, source.DataOperationDelete, []string{"frontend"}},
				{issueType, source.DataOperationDelete, []string{"stories"}},
			}, emissionsOf(data), event)
			for _, d := range data {
				assert.Equal(t, map[string]any{keyID: "10001"}, d.Values[issueType])
				assert.Equal(t, map[string]any{keyID: testProjectID, keyKey: testProjectKey}, d.Values[projectValuesKey])
			}
			assert.Equal(t, 1, h.pending(), "the project is recomputed")
			assert.Empty(t, entriesWithMessage(t, h.logs.String(), "the work item cannot be read, it is not emitted"))
			assert.Equal(t, 0, countPaths(h.requests(), searchPath+"?"), "no query is matched")
		}
	})

	t.Run("work item not found without event project", func(t *testing.T) {
		t.Parallel()

		notFound := map[string][]fakeResponse{
			getRoute(issuePath+"10001", url.Values{"fields": {strings.Join(testIssueFields, ",")}}): {{status: http.StatusNotFound}},
		}
		h := newWebhookHarness(t, webhookRoutes(notFound), webhookTypes())
		h.deliver(`{"webhookEvent":"jira:issue_updated","issue":{"id":"10001"}}`)
		data := h.emitted()
		assert.Equal(t, []sent{{issueType, source.DataOperationDelete, nil}}, emissionsOf(data))
		assert.Equal(t, map[string]any{keyID: "10001"}, data[0].Values[issueType])
		assert.NotContains(t, data[0].Values, projectValuesKey)
		assert.Zero(t, h.pending(), "no project to recompute")
	})

	t.Run("work item without project", func(t *testing.T) {
		t.Parallel()

		body := `{"id":"10001","key":"PROJ-1","fields":{"issuetype":{"id":"10001","name":"Story"}}}`
		h := newWebhookHarness(t, webhookRoutes(issueReadRoute(testIssueID, testIssueFields, body)), webhookTypes())
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.emitted())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the work item cannot be placed in a project, it is ignored"), 1)
	})

	t.Run("membership count fails", func(t *testing.T) {
		t.Parallel()

		failing := map[string][]fakeResponse{
			membershipRouteKey(membershipQuery(defaultIssuesJQL)): {failingResponse},
		}
		h := newWebhookHarness(t, webhookRoutes(failing), webhookTypes())
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.emitted())
		entries := entriesWithMessage(t, h.logs.String(), "the work item cannot be matched against the query of its mappings, it is not emitted")
		require.Len(t, entries, 1)
		assert.Equal(t, "issues", entries[0]["mapping"])
		assert.Equal(t, "10001", entries[0]["issue"])
	})

	t.Run("worklog work item read fails", func(t *testing.T) {
		t.Parallel()

		failing := map[string][]fakeResponse{getRoute(issuePath+"10001", url.Values{"fields": {fieldProject}}): {failingResponse}}
		h := newWebhookHarness(t, webhookRoutes(failing), webhookTypes())
		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
		assert.Zero(t, h.pending())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the project of the work item cannot be read, the event is ignored"), 1)
	})

	t.Run("signals and hours withheld", func(t *testing.T) {
		t.Parallel()

		failing := map[string][]fakeResponse{
			idRoute(projectQuery(testProjectID, testSignalsJQL), ""): {failingResponse},
			worklogRouteKey(testIssueID):                             {failingResponse},
		}
		h := newWebhookHarness(t, webhookRoutes(failing), webhookTypes())
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		h.emitted()
		h.fire()
		assert.Empty(t, h.emitted(), "nothing is emitted from a failed read")

		signals := entriesWithMessage(t, h.logs.String(), "a signals item cannot be computed, it is withheld")
		require.Len(t, signals, 1)
		assert.Equal(t, "backend", signals[0]["metric"])
		assert.Equal(t, "quality", signals[0]["mapping"])
		hours := entriesWithMessage(t, h.logs.String(), "an hours item cannot be computed, it is withheld")
		require.Len(t, hours, 1)
		assert.Equal(t, "2026-01", hours[0]["month"])
	})

	t.Run("component signals withheld", func(t *testing.T) {
		t.Parallel()

		types := map[string]source.MappingExtras{qualitySignalsType: {"per-component": {"scope": "component", "metrics": qualityMapping["metrics"]}}}
		failing := map[string][]fakeResponse{
			idRoute(projectQuery(testProjectID, testSignalsJQL)+" AND component = 10100", ""): {failingResponse},
			idRoute(projectQuery(testProjectID, testSignalsJQL)+" AND component = 10101", ""): {{body: `{"total":1}`}},
		}
		h := newWebhookHarness(t, webhookRoutes(failing), types)
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		h.fire()

		data := h.emitted()
		require.Len(t, data, 1)
		assert.Equal(t, "10101", valueAt(t, data[0], "component.id"))
		entries := entriesWithMessage(t, h.logs.String(), "a signals item cannot be computed, it is withheld")
		require.Len(t, entries, 1)
		assert.Equal(t, "10100", entries[0]["component"])
	})

	t.Run("invalid ids", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		for _, body := range []string{
			`{"webhookEvent":"jira:issue_updated","issue":{"id":"PROJ-1"}}`,
			`{"webhookEvent":"jira:issue_deleted"}`,
			`{"webhookEvent":"worklog_created","worklog":{"issueId":"x"}}`,
			`{"webhookEvent":"project_updated"}`,
			`{"webhookEvent":"project_deleted","project":{"key":"PROJ"}}`,
		} {
			h.deliver(body)
		}
		assert.Empty(t, h.requests())
		assert.Empty(t, h.emitted())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the event names no valid work item id, it is ignored"), 3)
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the event names no project, it is ignored"), 2)
	})

	t.Run("deleted work item without project", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(`{"webhookEvent":"jira:issue_deleted","issue":{"id":"10001"}}`)
		assert.Empty(t, h.emitted())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the event names no project for the work item, it is ignored"), 1)
	})
}

func TestWebhookWorkItemEventsWithoutIssueMappings(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{qualitySignalsType: {"quality": qualityMapping}}

	t.Run("project named by the event", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), types)
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.requests(), "the work item is not read")
		assert.Equal(t, 1, h.pending())
	})

	t.Run("project read from the work item", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), types)
		h.deliver(`{"webhookEvent":"jira:issue_updated","issue":{"id":"10001"}}`)
		assert.Equal(t, []string{requestPath(issuePath+"10001", url.Values{"fields": {fieldProject}})}, h.requests())
		assert.Equal(t, 1, h.pending())
	})

	t.Run("project of the work item outside the scope", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(issueProjectRoute(testIssueID, "10009", "OTHER")), types)
		h.deliver(`{"webhookEvent":"jira:issue_updated","issue":{"id":"10001"}}`)
		assert.Zero(t, h.pending())
	})

	t.Run("project of the work item unreadable", func(t *testing.T) {
		t.Parallel()

		failing := map[string][]fakeResponse{getRoute(issuePath+"10001", url.Values{"fields": {fieldProject}}): {failingResponse}}
		h := newWebhookHarness(t, webhookRoutes(failing), types)
		h.deliver(`{"webhookEvent":"jira:issue_updated","issue":{"id":"10001"}}`)
		assert.Zero(t, h.pending())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the project of the work item cannot be read, the event is ignored"), 1)
	})

	t.Run("nothing depends on work items", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), map[string]source.MappingExtras{projectType: {}})
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.requests())
		assert.Empty(t, h.emitted())
		assert.Zero(t, h.pending())
	})
}

func TestVerifySignature(t *testing.T) {
	t.Parallel()

	body := []byte(`{"webhookEvent":"project_updated"}`)
	valid := sign(string(body)).Get(signatureHeader)

	testCases := map[string]struct {
		signature string
		secret    string
		expected  bool
	}{
		"valid":            {signature: valid, secret: testWebhookSecret, expected: true},
		"surrounded":       {signature: " " + valid + " ", secret: testWebhookSecret, expected: true},
		"uppercase hex":    {signature: signaturePrefix + strings.ToUpper(strings.TrimPrefix(valid, signaturePrefix)), secret: testWebhookSecret, expected: true},
		"empty":            {signature: "", secret: testWebhookSecret},
		"prefix only":      {signature: signaturePrefix, secret: testWebhookSecret},
		"other secret":     {signature: valid, secret: "my-other-secret"},
		"no secret":        {signature: valid, secret: ""},
		"odd hex":          {signature: valid[:len(valid)-1], secret: testWebhookSecret},
		"uppercase prefix": {signature: "SHA256=" + strings.TrimPrefix(valid, signaturePrefix), secret: testWebhookSecret},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.expected, verifySignature(body, tc.signature, tc.secret))
		})
	}
}

func TestWebhookSettings(t *testing.T) {
	t.Parallel()

	s := newSettings("https://jira.example.com", testAuth(), testProjectKey)
	assert.Equal(t, "/jira/webhook", s.webhook.path)
	assert.Equal(t, time.Minute, s.webhook.recomputeDelay)
	assert.True(t, s.webhook.secret.isEmpty())

	testCases := map[string]struct {
		change  func(*sourceSettings)
		message string
	}{
		"relative path": {change: func(s *sourceSettings) { s.webhook.path = "jira/webhook" }, message: "the webhook path must start with /"},
		"zero delay":    {change: func(s *sourceSettings) { s.webhook.recomputeDelay = 0 }, message: "the recompute delay must be positive"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newSettings("https://jira.example.com", testAuth(), testProjectKey)
			tc.change(&s)
			err := s.validate()
			require.ErrorIs(t, err, ErrInvalidSettings)
			require.ErrorContains(t, err, tc.message)
		})
	}

	t.Run("secret is redacted", func(t *testing.T) {
		t.Parallel()

		s := newSettings("https://jira.example.com", testAuth(), testProjectKey)
		withWebhookSecret(&s)
		src, err := newSource(s)
		require.NoError(t, err)
		for _, printed := range []string{fmt.Sprintf("%v %+v %#v", s, s, s), fmt.Sprintf("%v %+v %#v", src, src, src)} {
			assert.NotContains(t, printed, testWebhookSecret)
		}
	})
}

func TestWebhookEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("time zone lost after start", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), webhookTypes())
		h.deliver(issueEvent(eventIssueDeleted, testIssueID, testProjectID, testProjectKey))
		h.emitted()
		h.src.server.timeZone = ""

		h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
		h.fire()
		assert.Equal(t, []sent{{qualitySignalsType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()), "the hours are not recomputed")
		h.deliver(projectEvent(eventProjectDeleted, testProjectID, testProjectKey))
		assert.NotContains(t, countByType(h.emitted()), worklogTotalType)

		logs := h.logs.String()
		assert.Len(t, entriesWithMessage(t, logs, "the open months are unknown, the event is ignored"), 1)
		assert.Len(t, entriesWithMessage(t, logs, "the open months are unknown, the hours are not recomputed"), 1)
		assert.Len(t, entriesWithMessage(t, logs, "the open months are unknown, the hours items are not deleted"), 1)
	})

	t.Run("deleted project without hours", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), map[string]source.MappingExtras{projectType: {}})
		h.deliver(projectEvent(eventProjectDeleted, testProjectID, testProjectKey))
		assert.Equal(t, []sent{{projectType, source.DataOperationDelete, nil}}, emissionsOf(h.emitted()))
	})

	t.Run("project id not a number", func(t *testing.T) {
		t.Parallel()

		body := strings.Replace(issueJSON(testIssueID, testProjectID, testProjectKey), `"id":"10000","key":"PROJ"`, `"id":"my-id","key":"PROJ"`, 1)
		h := newWebhookHarness(t, webhookRoutes(issueReadRoute(testIssueID, testIssueFields, body)), map[string]source.MappingExtras{issueType: {}})
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, testProjectID, testProjectKey))
		assert.Empty(t, h.emitted())
		entries := entriesWithMessage(t, h.logs.String(), "the work item cannot be emitted")
		require.Len(t, entries, 1)
		assert.Equal(t, errInvalidProjectID.Error(), entries[0]["error"])
	})

	t.Run("event project without key", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), map[string]source.MappingExtras{issueType: {}})
		h.deliver(`{"webhookEvent":"jira:issue_updated","issue":{"id":"10001","fields":{"project":{"id":"10000"}}}}`)
		assert.Equal(t, []sent{{issueType, source.DataOperationUpsert, nil}}, emissionsOf(h.emitted()), "the work item tells its project")
	})

	t.Run("work item unreadable without event project", func(t *testing.T) {
		t.Parallel()

		failing := map[string][]fakeResponse{getRoute(issuePath+"10001", url.Values{"fields": {strings.Join(testIssueFields, ",")}}): {failingResponse}}
		h := newWebhookHarness(t, webhookRoutes(failing), webhookTypes())
		h.deliver(`{"webhookEvent":"jira:issue_updated","issue":{"id":"10001"}}`)
		entries := entriesWithMessage(t, h.logs.String(), "the work item cannot be read, it is not emitted")
		require.Len(t, entries, 1)
		assert.NotContains(t, entries[0], "project")
		assert.Zero(t, h.pending(), "no project to recompute")
	})

	t.Run("project of a work item not decodable", func(t *testing.T) {
		t.Parallel()

		for body, message := range map[string]string{
			`["my-value"]`:                    "failed to decode the project of a work item",
			`{"id":"10001","fields":{}}`:      errNoProject.Error(),
			`{"fields":{"project":{"id":1}}}`: errNoProject.Error(),
		} {
			h := newWebhookHarness(t, webhookRoutes(issueReadRoute(testIssueID, []string{fieldProject}, body)), webhookTypes())
			h.deliver(worklogEvent(eventWorklogCreated, testIssueID, "2026-01-12T09:00:00.000+0100"))
			entries := entriesWithMessage(t, h.logs.String(), "the project of the work item cannot be read, the event is ignored")
			require.Len(t, entries, 1)
			assert.Contains(t, entries[0]["error"], message)
			assert.NotContains(t, entries[0]["error"], "my-value")
		}
	})
}

// movedEvent returns a jira:issue_updated event of the work item 10001 moved from PROJ to the
// project with projectID and projectKey, with the change log Jira sends, whose values the source
// drops. withProject leaves the project out of the work item when false.
func movedEvent(projectID, projectKey string, withProject bool) string {
	project := ""
	if withProject {
		project = fmt.Sprintf(`,"project":{"id":"%s","key":"%s","name":"My Project"}`, projectID, projectKey)
	}
	return fmt.Sprintf(`{"timestamp":1768471200000,"webhookEvent":"jira:issue_updated","issue_event_type_name":"issue_moved",
		"user":{"name":"my-user","displayName":"My User"},
		"issue":{"id":"%d","key":"%s-1","fields":{"summary":"my summary"%s}},
		"changelog":{"id":"10700","items":[
			{"field":"Key","fieldtype":"jira","from":null,"fromString":"PROJ-1","to":null,"toString":"%s-1"},
			{"field":"project","fieldtype":"jira","fieldId":"project","from":"10000","fromString":"My Project","to":"%s","toString":"My Other Project"}]}}`,
		testIssueID, projectKey, project, projectKey, projectID)
}

func TestWebhookWorkItemMoved(t *testing.T) {
	t.Parallel()

	types := map[string]source.MappingExtras{
		issueType:          {"stories": {}, "frontend": {"jql": testNarrowJQL}},
		qualitySignalsType: {"quality": qualityMapping},
		worklogTotalType:   {"hours": {}},
	}
	deletes := []sent{
		{issueType, source.DataOperationDelete, []string{"frontend"}},
		{issueType, source.DataOperationDelete, []string{"stories"}},
	}

	t.Run("out of the configured projects", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), types)
		h.deliver(movedEvent("10009", "OTHER", true))
		data := h.emitted()
		assert.ElementsMatch(t, deletes, emissionsOf(data))
		for _, d := range data {
			assert.Equal(t, map[string]any{keyID: "10001"}, d.Values[issueType])
			assert.NotContains(t, d.Values, projectValuesKey)
		}
		assert.Empty(t, h.requests(), "no request")
		assert.Zero(t, h.pending(), "no recompute")
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the work item moved to a project outside the configured ones, it is deleted"), 1)
		assert.NotContains(t, h.logs.String(), "My Other Project")
	})

	t.Run("out of the configured projects, told by the work item", func(t *testing.T) {
		t.Parallel()

		moved := issueReadRoute(testIssueID, testIssueFields, issueJSON(testIssueID, "10009", "OTHER"))
		h := newWebhookHarness(t, webhookRoutes(moved), types)
		h.deliver(movedEvent("", "", false))
		assert.ElementsMatch(t, deletes, emissionsOf(h.emitted()))
		assert.Equal(t, 1, countPaths(h.requests(), issuePath+"10001?"))
		assert.Zero(t, h.pending())
	})

	t.Run("between configured projects", func(t *testing.T) {
		t.Parallel()

		routes := webhookRoutes(
			issueReadRoute(testIssueID, testIssueFields, issueJSON(testIssueID, testOtherProjectID, testOtherKey)),
			membershipRoute(fmt.Sprintf("id = %d AND %s", testIssueID, projectQuery(testOtherProjectID, defaultIssuesJQL)), 1),
			membershipRoute(fmt.Sprintf("id = %d AND %s", testIssueID, projectQuery(testOtherProjectID, testNarrowJQL)), 0),
		)
		h := newWebhookHarness(t, routes, types)
		h.deliver(movedEvent(testOtherProjectID, testOtherKey, true))
		data := h.emitted()
		assert.ElementsMatch(t, []sent{
			{issueType, source.DataOperationUpsert, []string{"stories"}},
			{issueType, source.DataOperationDelete, []string{"frontend"}},
		}, emissionsOf(data))
		for _, d := range data {
			assert.Equal(t, testOtherKey, valueAt(t, d, "project.key"))
		}

		require.Equal(t, 1, h.pending())
		h.fire()
		recomputed := h.emitted()
		require.NotEmpty(t, recomputed)
		for _, d := range recomputed {
			assert.Equal(t, testOtherKey, valueAt(t, d, "project.key"), "the new project is recomputed")
		}
	})

	t.Run("other events of a project outside the scope", func(t *testing.T) {
		t.Parallel()

		h := newWebhookHarness(t, webhookRoutes(), types)
		moved := movedEvent("10009", "OTHER", true)
		for _, event := range []string{eventIssueCreated, eventIssueDeleted} {
			h.deliver(strings.Replace(moved, eventIssueUpdated, event, 1))
		}
		h.deliver(issueEvent(eventIssueUpdated, testIssueID, "10009", "OTHER"))
		assert.Empty(t, h.requests(), "no request")
		assert.Empty(t, h.emitted())
		assert.Zero(t, h.pending())
		assert.Len(t, entriesWithMessage(t, h.logs.String(), "the event concerns a project outside the configured ones, it is ignored"), 3)
	})
}

func TestWebhookPayloadChangesProject(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		body     string
		expected bool
	}{
		"no change log":   {body: `{"webhookEvent":"jira:issue_updated"}`},
		"other fields":    {body: `{"changelog":{"items":[{"field":"summary"},{"field":"status","fieldId":"status"}]}}`},
		"project by name": {body: `{"changelog":{"items":[{"field":"Project"}]}, "webhookEvent":"jira:issue_updated"}`, expected: true},
		"project by id":   {body: `{"changelog":{"items":[{"field":"my field","fieldId":"project"}]}}`, expected: true},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			payload, err := decodeWebhookPayload([]byte(tc.body))
			require.NoError(t, err)
			assert.Equal(t, tc.expected, payload.changesProject())
		})
	}
}
