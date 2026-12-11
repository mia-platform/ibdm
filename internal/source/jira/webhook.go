// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// signatureHeader carries the signature of a delivery: sha256= followed by the hex
	// HMAC-SHA256 of the raw body keyed with the webhook secret.
	signatureHeader = "X-Hub-Signature"
	// signaturePrefix starts the value of signatureHeader.
	signaturePrefix = "sha256="

	eventProjectCreated = "project_created"
	eventProjectUpdated = "project_updated"
	eventProjectDeleted = "project_deleted"
	eventIssueCreated   = "jira:issue_created"
	eventIssueUpdated   = "jira:issue_updated"
	eventIssueDeleted   = "jira:issue_deleted"
	eventWorklogCreated = "worklog_created"
	eventWorklogUpdated = "worklog_updated"
	eventWorklogDeleted = "worklog_deleted"

	// notKeptCurrentMessage is the start-up line naming the selected mappings that webhook
	// events do not keep current.
	notKeptCurrentMessage = "webhook events do not keep these mappings current, schedule a sync to refresh them"
)

var (
	// errMissingWebhookSecret is returned when the webhook is set up without a secret: every
	// delivery is signed, and the route has no other authentication.
	errMissingWebhookSecret = fmt.Errorf("%w: %s: the webhook secret is required to verify the deliveries", ErrMissingEnvVariable, webhookSecretEnvName)
	// errInvalidSignature is returned for a delivery whose signature is missing or does not
	// match its body.
	errInvalidSignature = errors.New("missing or invalid webhook signature")
	// errNoProject is returned for a work item read without its project.
	errNoProject = errors.New("the work item has no project")
)

// eventHandlers maps every Jira event the webhook acts on to its handler. Every other event is
// ignored.
var eventHandlers = map[string]func(*webhookStream, context.Context, webhookPayload){
	eventProjectCreated: (*webhookStream).projectChanged,
	eventProjectUpdated: (*webhookStream).projectChanged,
	eventProjectDeleted: (*webhookStream).projectDeleted,
	eventIssueCreated:   (*webhookStream).issueChanged,
	eventIssueUpdated:   (*webhookStream).issueChanged,
	eventIssueDeleted:   (*webhookStream).issueDeleted,
	eventWorklogCreated: (*webhookStream).worklogChanged,
	eventWorklogUpdated: (*webhookStream).worklogChanged,
	eventWorklogDeleted: (*webhookStream).worklogChanged,
}

// clockAggregations lists the aggregations whose values change with the passing of time alone.
var clockAggregations = []string{aggregationOldest, aggregationCountOlderThan, aggregationCountInWindow, aggregationAverageResolutionDays}

// GetWebhook implements source.WebhookSource. It checks the connection and validates the extra
// of every mapping as a sync does, then returns the webhook Jira calls on every change. A
// delivery is refused unless it carries a valid signature; an accepted one is answered at once
// and handled in the background, bound to ctx: when ctx ends, the recomputes waiting for their
// delay are dropped and the work in progress stops.
//
// Projects and work items are re-read and emitted, or deleted, as their events arrive; the
// signals and hours of a project are recomputed once the recompute delay has passed since the
// first change of the project. An invalid mapping is logged and skipped. A webhook secret is
// required, and the connection check must pass.
func (s *Source) GetWebhook(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) (source.Webhook, error) {
	stream, err := s.startWebhookStream(ctx, typesToStream, results)
	if err != nil {
		return source.Webhook{}, err
	}

	return source.Webhook{
		Method: http.MethodPost,
		Path:   s.webhook.path,
		Handler: func(requestCtx context.Context, headers http.Header, body []byte) error {
			return stream.handle(ctx, requestCtx, headers, body)
		},
	}, nil
}

// startWebhookStream checks the webhook settings, prepares the reads of typesToStream and
// starts the recomputes, bound to ctx.
func (s *Source) startWebhookStream(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) (*webhookStream, error) {
	log := logger.FromContext(ctx).WithName(loggerName)

	if s.webhook.secret.isEmpty() {
		return nil, fmt.Errorf("%w: %w: %w", ErrJiraSource, ErrInvalidSettings, errMissingWebhookSecret)
	}

	stream := &webhookStream{source: s, results: results}
	if s.requestedTypes(log, typesToStream) {
		if err := stream.prepare(ctx, log, typesToStream); err != nil {
			return nil, err
		}
	}

	stream.recomputes = newDebouncer(s.webhook.recomputeDelay, s.afterFunc, func(project jiraProject, request recomputeRequest) {
		stream.recompute(ctx, project, request)
	})
	context.AfterFunc(ctx, stream.recomputes.stop)
	return stream, nil
}

// requestedTypes reports whether typesToStream requests any data type the source emits, logging
// the data types it does not read.
func (s *Source) requestedTypes(log logger.Logger, typesToStream map[string]source.MappingExtras) bool {
	requested := false
	for dataType := range typesToStream {
		if dataType == worklogTotalType && !s.hours.enabled {
			log.Info("hours are disabled, the worklogTotal data type is not read", "type", dataType)
			continue
		}
		if _, ok := summaryKeys[dataType]; ok {
			requested = true
			continue
		}
		log.Debug("skipping unknown data type", "type", dataType)
	}
	return requested
}

// webhookStream is the state of the webhook: what it reads, validated once at start, and the
// recomputes waiting for their delay.
type webhookStream struct {
	source  *Source
	results chan<- source.Data
	reads   syncReads
	// recomputes coalesces the recomputes of the signals and hours of every project.
	recomputes *debouncer
	// work counts the deliveries being handled in the background.
	work sync.WaitGroup
}

// prepare checks the connection and validates the mappings of typesToStream, as a sync does
// before reading the projects. A failing connection check, a time zone the hours cannot be cut
// in, or a Retry-After longer than the maximum wait during the validation fail the start; an
// invalid mapping is logged and skipped.
func (w *webhookStream) prepare(ctx context.Context, log logger.Logger, typesToStream map[string]source.MappingExtras) error {
	s := w.source
	if err := s.CheckConnection(ctx); err != nil {
		return startError(ctx, err)
	}
	if _, ok := typesToStream[worklogTotalType]; ok && s.hours.enabled {
		if _, err := s.hoursWindowAt(timeSource()); err != nil {
			return startError(ctx, err)
		}
	}

	prepareCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	run := &syncRun{
		source:    s,
		log:       log,
		cancel:    cancel,
		emitted:   make(map[string]int),
		validated: make(map[string]error),
	}
	w.reads = run.prepare(prepareCtx, typesToStream)
	switch {
	case run.stopErr != nil:
		return startError(ctx, run.stopErr)
	case ctx.Err() != nil:
		return startError(ctx, ctx.Err())
	}

	logNotKeptCurrent(log, typesToStream, w.reads)
	return nil
}

// startError wraps err, which keeps the webhook from starting, with ErrJiraSource. Unlike
// handleErr it keeps a cancellation: a webhook that did not start must not look set up.
func startError(ctx context.Context, err error) error {
	if wrapped := handleErr(err); wrapped != nil {
		return wrapped
	}
	return fmt.Errorf("%w: the webhook was not set up: %w", ErrJiraSource, context.Cause(ctx))
}

// logNotKeptCurrent logs, at start, the selected mappings that webhook events do not keep
// current: Jira sends no component events, and some metrics change with the passing of time
// alone.
func logNotKeptCurrent(log logger.Logger, typesToStream map[string]source.MappingExtras, reads syncReads) {
	if reads.component.enabled {
		fields := []any{"type", componentType, "reason", "jira sends no component events"}
		if names := typesToStream[componentType].Names(); len(names) > 0 {
			fields = append(fields, "mapping", strings.Join(names, ", "))
		}
		log.Info(notKeptCurrentMessage, fields...)
	}

	byType := make(map[string][]string)
	for _, group := range reads.signals {
		if slices.ContainsFunc(group.spec.Metrics, func(metric metricSpec) bool {
			return slices.Contains(clockAggregations, metric.Aggregation)
		}) {
			byType[group.dataType] = append(byType[group.dataType], group.mappings...)
		}
	}
	for _, dataType := range signalsTypes {
		if names, found := byType[dataType]; found {
			slices.Sort(names)
			log.Info(notKeptCurrentMessage, "type", dataType, "mapping", strings.Join(names, ", "),
				"reason", "some of their metrics change with the passing of time")
		}
	}
}

// handle checks the signature of a delivery and hands it to the background, bound to lifetime,
// the context of the source. It returns an error, which refuses the delivery, only for a
// missing or invalid signature and for a body that is not a webhook payload. The body never
// reaches a log line or an error.
func (w *webhookStream) handle(lifetime, requestCtx context.Context, headers http.Header, body []byte) error {
	log := logger.FromContext(requestCtx).WithName(loggerName)

	if !verifySignature(body, headers.Get(signatureHeader), w.source.webhook.secret.reveal()) {
		log.Error("a webhook delivery has a missing or invalid signature, it is refused")
		return fmt.Errorf("%w: %w", ErrJiraSource, errInvalidSignature)
	}

	payload, err := decodeWebhookPayload(body)
	if err != nil {
		log.Error("a webhook delivery cannot be decoded, it is refused", "error", err.Error())
		return fmt.Errorf("%w: %w", ErrJiraSource, err)
	}

	process, found := eventHandlers[payload.WebhookEvent]
	if !found {
		log.Debug("ignoring a webhook event the source does not act on", "event", payload.WebhookEvent)
		return nil
	}
	if lifetime.Err() != nil {
		return nil
	}

	// The work goes on after the answer, so it is bound to the source, and it logs with the
	// logger of the request.
	workCtx := logger.WithContext(lifetime, logger.FromContext(requestCtx))
	w.work.Go(func() { process(w, workCtx, payload) })
	return nil
}

// verifySignature reports whether signature, the value of signatureHeader, is the HMAC-SHA256
// of body keyed with secret. The comparison takes constant time; a missing value, another
// algorithm or a value that is not hex is a mismatch.
func verifySignature(body []byte, signature, secret string) bool {
	hexDigest, found := strings.CutPrefix(strings.TrimSpace(signature), signaturePrefix)
	if !found || secret == "" {
		return false
	}
	provided, err := hex.DecodeString(hexDigest)
	if err != nil {
		return false
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(provided, mac.Sum(nil))
}

// eventLog returns the logger of the handling of event.
func eventLog(ctx context.Context, event string) logger.Logger {
	return logger.FromContext(ctx).WithName(loggerName).With("event", event)
}

// inScope reports whether key names one of the configured projects. An event of any other
// project is ignored: the scope of the webhook registered in Jira is not trusted.
func (w *webhookStream) inScope(log logger.Logger, key string) bool {
	if _, found := slices.BinarySearch(w.source.projectKeys, key); found {
		return true
	}
	log.Debug("the event concerns a project outside the configured ones, it is ignored", "project", key)
	return false
}

// recomputesAnything reports whether the webhook recomputes signals or hours.
func (w *webhookStream) recomputesAnything() bool {
	return len(w.reads.signals) > 0 || len(w.reads.hours) > 0
}

// projectChanged re-reads and emits the project of a project_created or project_updated
// event.
func (w *webhookStream) projectChanged(ctx context.Context, payload webhookPayload) {
	log := eventLog(ctx, payload.WebhookEvent)
	if payload.Project == nil || payload.Project.Key == "" {
		log.Warn("the event names no project, it is ignored")
		return
	}
	key := payload.Project.Key
	if !w.inScope(log, key) {
		return
	}
	if !w.reads.project.enabled {
		log.Debug("the project data type is not requested, nothing is read", "project", key)
		return
	}

	project, err := w.source.client.getProject(ctx, key)
	if err != nil {
		w.fail(ctx, log, "the project cannot be read, it is not emitted", key, projectType, nil, err)
		return
	}
	w.emit(ctx, projectType, source.DataOperationUpsert, w.source.projectValues(project), w.reads.project.targets)
}

// projectDeleted emits the deletes of the project of a project_deleted event, of its signals
// and aggregate items of project scope and of its hours items of the open months, and drops its
// pending recompute. Its components, work items, items of component scope and hours of frozen
// months stay.
func (w *webhookStream) projectDeleted(ctx context.Context, payload webhookPayload) {
	log := eventLog(ctx, payload.WebhookEvent)
	if payload.Project == nil || payload.Project.Key == "" || payload.Project.ID == "" {
		log.Warn("the event names no project, it is ignored")
		return
	}
	project := jiraProject{ID: payload.Project.ID, Key: payload.Project.Key}
	if !w.inScope(log, project.Key) {
		return
	}
	w.recomputes.cancel(string(project.ID))

	if w.reads.project.enabled {
		w.emit(ctx, projectType, source.DataOperationDelete, map[string]any{projectValuesKey: projectRef(project)}, w.reads.project.targets)
	}
	for _, group := range w.reads.signals {
		if group.spec.Scope != scopeProject {
			continue
		}
		w.emit(ctx, group.dataType, source.DataOperationDelete, map[string]any{projectValuesKey: projectRef(project)}, group.targets)
	}
	if len(w.reads.hours) == 0 {
		return
	}
	window, err := w.source.hoursWindowAt(timeSource())
	if err != nil {
		w.fail(ctx, log, "the open months are unknown, the hours items are not deleted", project.Key, worklogTotalType, nil, err)
		return
	}
	for _, month := range window.months {
		for _, group := range w.reads.hours {
			values := map[string]any{projectValuesKey: projectRef(project), monthValuesKey: month.label()}
			w.emit(ctx, worklogTotalType, source.DataOperationDelete, values, group.targets)
		}
	}
}

// issueChanged handles a jira:issue_created or jira:issue_updated event: it re-reads the work
// item and, for every group of issue mappings, emits it when the query of the group still
// selects it and a delete otherwise. A work item Jira no longer finds, deleted or no longer
// visible to the account, is deleted from every group. Then it asks for a recompute of the signals and hours of
// the project.
func (w *webhookStream) issueChanged(ctx context.Context, payload webhookPayload) {
	log := eventLog(ctx, payload.WebhookEvent)
	id, project, ok := w.issueOf(log, payload)
	if !ok {
		return
	}
	if project != nil && w.outOfScope(ctx, log, payload, id, project.Key) {
		return
	}
	if len(w.reads.issues) == 0 {
		w.recomputeIssueProject(ctx, log, id, project)
		return
	}

	selection := unionSelection(w.reads.issues)
	record, err := w.readIssue(ctx, id, selection)
	if code, ok := statusCode(err); ok && code == http.StatusNotFound {
		// The work item is gone, or the account can no longer see it.
		log.Debug("the work item is not found or not visible, it is deleted", "issue", id, "project", projectKey(project))
		w.deleteIssue(ctx, id, project)
		if project != nil {
			w.scheduleRecompute(ctx, log, jiraProject{ID: project.ID, Key: project.Key}, recomputeRequest{signals: true, allMonths: true})
		}
		return
	}
	if err != nil {
		w.fail(ctx, log, "the work item cannot be read, it is not emitted", projectKey(project), issueType, nil, err, "issue", id)
		if project != nil {
			w.scheduleRecompute(ctx, log, jiraProject{ID: project.ID, Key: project.Key}, recomputeRequest{signals: true, allMonths: true})
		}
		return
	}
	if record.Project == nil || record.Project.Key == "" {
		w.fail(ctx, log, "the work item cannot be placed in a project, it is ignored", projectKey(project), issueType, nil, errNoProject, "issue", id)
		return
	}
	current := jiraProject{ID: record.Project.ID, Key: record.Project.Key}
	if w.outOfScope(ctx, log, payload, id, current.Key) {
		return
	}

	for _, group := range w.reads.issues {
		w.emitIssue(ctx, log, current, record, group)
	}
	w.scheduleRecompute(ctx, log, current, recomputeRequest{signals: true, allMonths: true})
}

// outOfScope reports whether key, the current project of the work item with id, is outside the
// configured projects. A work item that the event shows moving to such a project is deleted
// from every group of issue mappings, since it left the projects the items are kept for; no
// recompute is asked for the project it moved to. Any other event of such a project is ignored.
func (w *webhookStream) outOfScope(ctx context.Context, log logger.Logger, payload webhookPayload, id, key string) bool {
	if _, found := slices.BinarySearch(w.source.projectKeys, key); found {
		return false
	}
	if payload.WebhookEvent != eventIssueUpdated || !payload.changesProject() {
		log.Debug("the event concerns a project outside the configured ones, it is ignored", "project", key)
		return true
	}

	log.Debug("the work item moved to a project outside the configured ones, it is deleted", "issue", id, "project", key)
	w.deleteIssue(ctx, id, nil)
	return true
}

// recomputeIssueProject asks for a recompute of the project of the work item with id, which
// the event names or, when it does not, a read of the work item tells.
func (w *webhookStream) recomputeIssueProject(ctx context.Context, log logger.Logger, id string, project *idKey) {
	if !w.recomputesAnything() {
		log.Debug("no data type depends on work items, nothing is read", "issue", id)
		return
	}
	if project == nil {
		ref, err := w.source.client.issueProject(ctx, id)
		if err != nil {
			w.fail(ctx, log, "the project of the work item cannot be read, the event is ignored", "", issueType, nil, err, "issue", id)
			return
		}
		if !w.inScope(log, ref.Key) {
			return
		}
		project = &ref
	}
	w.scheduleRecompute(ctx, log, jiraProject{ID: project.ID, Key: project.Key}, recomputeRequest{signals: true, allMonths: true})
}

// emitIssue emits record, a work item of project, to the mappings of group when the query of
// the group selects it, and a delete to them otherwise.
func (w *webhookStream) emitIssue(ctx context.Context, log logger.Logger, project jiraProject, record issueRecord, group issueGroup) {
	id := string(record.Issue.ID)
	values, err := w.source.issueValuesOf(project, record.restrictedTo(group.query.selection))
	if err != nil {
		w.fail(ctx, log, "the work item cannot be emitted", project.Key, issueType, group.mappings, err, "issue", id)
		return
	}
	if !isNumericID(project.ID) {
		w.fail(ctx, log, "the work item cannot be emitted", project.Key, issueType, group.mappings, errInvalidProjectID, "issue", id)
		return
	}

	total, err := w.source.client.countIssues(ctx, "id = "+id+" AND "+projectQuery(string(project.ID), group.query.jql))
	if err != nil {
		w.fail(ctx, log, "the work item cannot be matched against the query of its mappings, it is not emitted", project.Key, issueType, group.mappings, err, "issue", id)
		return
	}

	operation := source.DataOperationUpsert
	if total == 0 {
		operation = source.DataOperationDelete
	}
	w.emit(ctx, issueType, operation, values, group.targets)
}

// issueDeleted handles a jira:issue_deleted event: it emits a delete of the work item to every
// group of issue mappings, then asks for a recompute of the signals and hours of the project.
func (w *webhookStream) issueDeleted(ctx context.Context, payload webhookPayload) {
	log := eventLog(ctx, payload.WebhookEvent)
	id, ref, ok := w.issueOf(log, payload)
	if !ok {
		return
	}
	if ref == nil || ref.Key == "" {
		log.Warn("the event names no project for the work item, it is ignored", "issue", id)
		return
	}
	project := jiraProject{ID: ref.ID, Key: ref.Key}
	if !w.inScope(log, project.Key) {
		return
	}

	w.deleteIssue(ctx, id, ref)
	w.scheduleRecompute(ctx, log, project, recomputeRequest{signals: true, allMonths: true})
}

// deleteIssue emits a delete of the work item with id to every group of issue mappings. The
// delete carries the project reference when ref, the project the event names, is known.
func (w *webhookStream) deleteIssue(ctx context.Context, id string, ref *idKey) {
	for _, group := range w.reads.issues {
		values := map[string]any{issueType: map[string]any{keyID: id}}
		if ref != nil {
			values[projectValuesKey] = map[string]any{keyID: string(ref.ID), keyKey: ref.Key}
		}
		w.emit(ctx, issueType, source.DataOperationDelete, values, group.targets)
	}
}

// issueOf returns the id of the work item of a work item event and the project the event
// names, nil when it names none. It reports false, after logging why, when the event names no
// usable work item id.
func (w *webhookStream) issueOf(log logger.Logger, payload webhookPayload) (string, *idKey, bool) {
	if payload.Issue == nil || !isNumericID(payload.Issue.ID) {
		log.Warn("the event names no valid work item id, it is ignored")
		return "", nil, false
	}
	project := payload.Issue.Fields.Project
	if project != nil && project.Key == "" {
		project = nil
	}
	return string(payload.Issue.ID), project, true
}

// worklogChanged handles a worklog event: it asks for a recompute of the hours of the month the
// worklog started in, every open month when the event does not tell. A worklog of a frozen
// month changes nothing.
func (w *webhookStream) worklogChanged(ctx context.Context, payload webhookPayload) {
	log := eventLog(ctx, payload.WebhookEvent)
	if len(w.reads.hours) == 0 {
		log.Debug("hours are not computed, the event is ignored")
		return
	}
	if payload.Worklog == nil || !isNumericID(payload.Worklog.IssueID) {
		log.Warn("the event names no valid work item id, it is ignored")
		return
	}
	issueID := string(payload.Worklog.IssueID)

	request := recomputeRequest{allMonths: true}
	if started := payload.Worklog.Started; started != nil {
		window, err := w.source.hoursWindowAt(timeSource())
		if err != nil {
			w.fail(ctx, log, "the open months are unknown, the event is ignored", "", worklogTotalType, nil, err, "issue", issueID)
			return
		}
		month, open := window.monthOf(started.Time)
		if !open {
			log.Debug("the worklog is in a frozen month, nothing is recomputed", "issue", issueID)
			return
		}
		request = recomputeRequest{months: map[string]bool{month.label(): true}}
	}

	ref, err := w.source.client.issueProject(ctx, issueID)
	if err != nil {
		w.fail(ctx, log, "the project of the work item cannot be read, the event is ignored", "", worklogTotalType, nil, err, "issue", issueID)
		return
	}
	project := jiraProject{ID: ref.ID, Key: ref.Key}
	if !w.inScope(log, project.Key) {
		return
	}
	w.scheduleRecompute(ctx, log, project, request)
}

// scheduleRecompute asks for a recompute of project covering what request asks for among the
// data types the webhook recomputes.
func (w *webhookStream) scheduleRecompute(ctx context.Context, log logger.Logger, project jiraProject, request recomputeRequest) {
	if ctx.Err() != nil {
		return
	}
	request.signals = request.signals && len(w.reads.signals) > 0
	if len(w.reads.hours) == 0 {
		request.allMonths = false
		request.months = nil
	}
	if !request.signals && !request.asksHours() {
		return
	}

	if w.recomputes.schedule(project, request) {
		log.Trace("the change joins the pending recompute of the project", "project", project.Key)
		return
	}
	log.Debug("a recompute of the project is scheduled", "project", project.Key, "delay", w.source.webhook.recomputeDelay.String())
}

// recompute computes and emits the signals and hours items of project that request asks for,
// with the functions the sync uses. Only the months still open now are recomputed. A withheld
// item is logged and keeps its previous value in the Catalog.
func (w *webhookStream) recompute(ctx context.Context, project jiraProject, request recomputeRequest) {
	log := logger.FromContext(ctx).WithName(loggerName)
	log.Debug("recomputing the project", "project", project.Key)

	if request.signals {
		w.source.projectSignals(ctx, project, w.reads.signals, func(outcome signalsOutcome) {
			group := outcome.group
			if outcome.err != nil {
				w.withholdSignals(ctx, log, project.Key, outcome)
				return
			}
			w.emitAt(ctx, group.dataType, source.DataOperationUpsert, outcome.values, group.targets, outcome.computedAt)
		})
	}

	if !request.asksHours() || ctx.Err() != nil {
		return
	}
	window, err := w.source.hoursWindowAt(timeSource())
	if err != nil {
		w.fail(ctx, log, "the open months are unknown, the hours are not recomputed", project.Key, worklogTotalType, nil, err)
		return
	}
	months := slices.DeleteFunc(slices.Clone(window.months), func(month hoursMonth) bool {
		return !request.allMonths && !request.months[month.label()]
	})
	if len(months) == 0 {
		log.Debug("the months of the changes are frozen, no hours are recomputed", "project", project.Key)
		return
	}
	w.source.projectHours(ctx, project, months, w.reads.hours, func(outcome hoursOutcome) {
		if outcome.err != nil {
			month := outcome.month.label()
			w.fail(ctx, log, "an hours item cannot be computed, it is withheld", project.Key, worklogTotalType, outcome.group.mappings,
				fmt.Errorf("month %s: %w", month, outcome.err), "month", month)
			return
		}
		w.emitAt(ctx, worklogTotalType, source.DataOperationUpsert, outcome.values, outcome.group.targets, outcome.computedAt)
	})
}

// withholdSignals logs a signals item that is not emitted because a read failed.
func (w *webhookStream) withholdSignals(ctx context.Context, log logger.Logger, key string, outcome signalsOutcome) {
	err := outcome.err
	var fields []any
	if outcome.metric != "" {
		err = fmt.Errorf("metric %s: %w", outcome.metric, err)
		fields = append(fields, "metric", outcome.metric)
	}
	if outcome.component != nil {
		err = fmt.Errorf("component %s: %w", outcome.component.ID, err)
		fields = append(fields, "component", string(outcome.component.ID))
	}
	w.fail(ctx, log, "a signals item cannot be computed, it is withheld", key, outcome.group.dataType, outcome.group.mappings, err, fields...)
}

// emit sends data of dataType with operation, carrying values and the site reference, targeted
// at targets, at the current time.
func (w *webhookStream) emit(ctx context.Context, dataType string, operation source.DataOperation, values map[string]any, targets []string) {
	w.emitAt(ctx, dataType, operation, values, targets, timeSource())
}

// emitAt sends data as emit does, at the time at. A send that ends because the source stops is
// not reported.
func (w *webhookStream) emitAt(ctx context.Context, dataType string, operation source.DataOperation, values map[string]any, targets []string, at time.Time) {
	values[siteValuesKey] = w.source.site.values()
	_ = send(ctx, w.results, source.Data{
		Type:      dataType,
		Operation: operation,
		Values:    values,
		Time:      at,
		Mappings:  targets,
	})
}

// fail logs the failure of the handling of an event or of a recompute, unless it ended because
// the source stops. key is the project, empty when unknown; mappings, when set, are the
// mappings concerned.
func (w *webhookStream) fail(ctx context.Context, log logger.Logger, message, key, dataType string, mappings []string, err error, extra ...any) {
	if ctx.Err() != nil {
		return
	}
	fields := []any{"type", dataType, "error", err.Error()}
	if key != "" {
		fields = append(fields, "project", key)
	}
	if len(mappings) > 0 && mappings[0] != "" {
		fields = append(fields, "mapping", strings.Join(mappings, ", "))
	}
	log.Error(message, append(fields, extra...)...)
}

// projectKey returns the key of ref, empty when ref is nil.
func projectKey(ref *idKey) string {
	if ref == nil {
		return ""
	}
	return ref.Key
}

// readIssue reads the work item with id with the allowed fields and those of selection, and
// decodes it.
func (w *webhookStream) readIssue(ctx context.Context, id string, selection fieldSelection) (issueRecord, error) {
	catalogue := w.source.fields
	raw, err := w.source.client.getIssue(ctx, id, catalogue.requestFields(selection))
	if err != nil {
		return issueRecord{}, err
	}
	return catalogue.decodeIssue(ctx, raw, selection)
}

// getIssue reads the work item with id, asking for fields only.
func (c *client) getIssue(ctx context.Context, id string, fields []string) (json.RawMessage, error) {
	query := url.Values{}
	query.Set(queryFields, strings.Join(fields, ","))

	var raw json.RawMessage
	if err := c.getJSON(ctx, issuePath+url.PathEscape(id), query, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// issueProject returns the project of the work item with id.
func (c *client) issueProject(ctx context.Context, id string) (idKey, error) {
	raw, err := c.getIssue(ctx, id, []string{fieldProject})
	if err != nil {
		return idKey{}, err
	}

	var issue struct {
		Fields struct {
			Project *idKey `json:"project"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(raw, &issue); err != nil {
		return idKey{}, errors.New("failed to decode the project of a work item")
	}
	if issue.Fields.Project == nil || issue.Fields.Project.Key == "" {
		return idKey{}, errNoProject
	}
	return *issue.Fields.Project, nil
}

// unionSelection returns the fields selected by any of groups, sorted by id.
func unionSelection(groups []issueGroup) fieldSelection {
	byID := make(map[string]selectedField)
	for _, group := range groups {
		for _, field := range group.query.selection.fields {
			byID[field.id] = field
		}
	}

	union := fieldSelection{fields: make([]selectedField, 0, len(byID))}
	for _, field := range byID {
		union.fields = append(union.fields, field)
	}
	slices.SortFunc(union.fields, func(a, b selectedField) int { return strings.Compare(a.id, b.id) })
	return union
}

// restrictedTo returns r with only the fields of selection, so that a mapping receives the
// fields it asked for and no other.
func (r issueRecord) restrictedTo(selection fieldSelection) issueRecord {
	out := issueRecord{
		Issue:        r.Issue,
		Project:      r.Project,
		Fields:       make(map[string]any, len(selection.fields)),
		FieldsByName: make(map[string]any, len(selection.fields)),
	}
	for _, field := range selection.fields {
		out.Fields[field.id] = r.Fields[field.id]
		if field.name != "" {
			out.FieldsByName[field.name] = r.FieldsByName[field.name]
		}
	}
	return out
}
