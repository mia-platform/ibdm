// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	projectType   = "project"
	componentType = "component"
	issueType     = "issue"
)

// knownTypes lists every data type the source can emit, in the order a sync reads them for a
// project.
var knownTypes = []string{projectType, componentType, issueType, qualitySignalsType, securitySignalsType, issueAggregateType, worklogTotalType}

// summaryKeys names the count of every data type in the line that ends a sync.
var summaryKeys = map[string]string{
	projectType:         "projects",
	componentType:       "components",
	issueType:           "issues",
	qualitySignalsType:  "qualitySignals",
	securitySignalsType: "securitySignals",
	issueAggregateType:  "issueAggregates",
	worklogTotalType:    "worklogTotals",
}

// StartSyncProcess implements source.SyncableSource. It checks the connection, validates the
// extra of every mapping, then reads the configured projects, several at once, emitting the
// requested data types of each. An invalid mapping is skipped and a failing part of a project
// skips only what depends on it: the failures are returned together once every project has been
// read. A Retry-After longer than the maximum wait stops the sync at once, returning the failures
// collected so far and that one. A cancelled context stops the sync and returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	requested := false
	for dataType := range typesToSync {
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
	if !requested {
		return nil
	}

	log.Trace("starting sync")
	if err := s.CheckConnection(ctx); err != nil {
		return err
	}

	var window hoursWindow
	if _, ok := typesToSync[worklogTotalType]; ok && s.hours.enabled {
		var err error
		if window, err = s.hoursWindowAt(timeSource()); err != nil {
			return handleErr(err)
		}
	}

	workCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	run := &syncRun{
		source:      s,
		results:     results,
		log:         log,
		cancel:      cancel,
		emitted:     make(map[string]int),
		validated:   make(map[string]error),
		hoursWindow: window,
	}
	reads := run.prepare(workCtx, typesToSync)
	if reads.readsAnything() && workCtx.Err() == nil {
		run.syncProjects(workCtx, reads)
	}

	if ctx.Err() != nil {
		return nil
	}
	return run.finish()
}

// emission tells whether a data type is emitted and to which mappings.
type emission struct {
	enabled bool
	// targets is the Data.Mappings value of the emissions.
	targets []string
}

// issueGroup is one read of work items shared by the mappings whose queries are the same.
type issueGroup struct {
	query issueQuery
	// mappings lists the names of the mappings of the group, sorted.
	mappings []string
	// targets is the Data.Mappings value of the work items the group emits.
	targets []string
}

// syncReads is what a sync reads for every project, once the mappings are validated.
type syncReads struct {
	project   emission
	component emission
	issues    []issueGroup
	// signals lists the signals items of every signals data type, in the order of signalsTypes.
	signals []signalsGroup
	// hours lists the hours items, read only when hours are enabled.
	hours []hoursGroup
}

// readsAnything reports whether anything is read for the projects.
func (p syncReads) readsAnything() bool {
	return p.project.enabled || p.component.enabled || len(p.issues) > 0 || len(p.signals) > 0 || len(p.hours) > 0
}

// syncRun is the state of one sync, shared by the workers reading the projects.
type syncRun struct {
	source  *Source
	results chan<- source.Data
	log     logger.Logger
	// cancel stops the workers, with the error that made the sync stop as the cause.
	cancel context.CancelCauseFunc

	mu sync.Mutex
	// errs collects the failures, in the order they happened.
	errs []error
	// stopErr is the error that stopped the sync before every project was read.
	stopErr         error
	emitted         map[string]int
	failedParts     int
	invalidMappings int
	// withheld counts the signals and hours items not emitted because a read failed.
	withheld int
	// hoursWindow holds the months whose hours the sync computes, fixed when it starts so that
	// every project gets the same months.
	hoursWindow hoursWindow
	// validated holds the outcome of the validation of every query, so that each distinct
	// query is validated once. Only the preparation, which runs alone, reads and writes it.
	validated map[string]error
}

// prepare validates the mappings of the requested data types. An invalid mapping is logged,
// collected and left out of the reads.
func (r *syncRun) prepare(ctx context.Context, typesToSync map[string]source.MappingExtras) syncReads {
	var reads syncReads
	if extras, ok := typesToSync[projectType]; ok {
		reads.project = r.prepareEntity(projectType, extras)
	}
	if extras, ok := typesToSync[componentType]; ok {
		reads.component = r.prepareEntity(componentType, extras)
	}
	if extras, ok := typesToSync[issueType]; ok {
		reads.issues = r.prepareIssues(ctx, extras)
	}
	for _, dataType := range signalsTypes {
		extras, ok := typesToSync[dataType]
		if !ok || ctx.Err() != nil {
			continue
		}
		reads.signals = append(reads.signals, r.prepareSignals(ctx, dataType, extras)...)
	}
	if extras, ok := typesToSync[worklogTotalType]; ok && r.source.hours.enabled && ctx.Err() == nil {
		reads.hours = r.prepareHours(ctx, extras)
	}
	return reads
}

// prepareEntity validates the mappings of a data type that reads no extra key.
func (r *syncRun) prepareEntity(dataType string, extras source.MappingExtras) emission {
	if len(extras) == 0 {
		return emission{enabled: true}
	}

	var valid []string
	for _, name := range extras.Names() {
		if err := checkExtraKeys(dataType, extras[name]); err != nil {
			r.invalidMapping(dataType, name, err)
			continue
		}
		valid = append(valid, name)
	}
	if len(valid) == 0 {
		return emission{}
	}
	return emission{enabled: true, targets: extras.Target(valid)}
}

// prepareIssues validates the mappings of the issue data type and groups those asking for the same
// read. Every distinct query is validated by Jira once.
func (r *syncRun) prepareIssues(ctx context.Context, extras source.MappingExtras) []issueGroup {
	names := extras.Names()
	if len(names) == 0 {
		// A data type requested without mappings reads with the configuration alone.
		names = []string{""}
	}

	var keys []string
	pending := make(map[string]*issueGroup)
	for _, name := range names {
		query, err := r.source.resolveIssueQuery(ctx, extras[name])
		if err != nil {
			r.invalidMapping(issueType, name, err)
			continue
		}
		group, found := pending[query.key()]
		if !found {
			group = &issueGroup{query: query}
			pending[query.key()] = group
			keys = append(keys, query.key())
		}
		group.mappings = append(group.mappings, name)
	}

	groups := make([]issueGroup, 0, len(keys))
	for _, key := range keys {
		group := pending[key]
		var err error
		if group.query.jql != "" {
			var stopped bool
			if stopped, err = r.validateQuery(ctx, issueType, group.query.jql); stopped {
				return nil
			}
		}
		if err == nil {
			group.targets = extras.Target(group.mappings)
			groups = append(groups, *group)
			continue
		}
		for _, name := range group.mappings {
			r.invalidMapping(issueType, name, queryValidationError(err))
		}
	}
	return groups
}

// validateQuery asks Jira to validate jql, a resolved query of a mapping of dataType, once per
// sync, and returns the outcome. It returns true when the sync must stop instead: a Retry-After
// above the maximum wait stops it, and so does a cancellation.
func (r *syncRun) validateQuery(ctx context.Context, dataType, jql string) (bool, error) {
	if err, done := r.validated[jql]; done {
		return false, err
	}

	err := r.source.client.validateJQL(ctx, jql)
	switch {
	case errors.Is(err, ErrRateLimited):
		r.stop("", dataType, fmt.Errorf("validating the queries: %w", err))
		return true, nil
	case ctx.Err() != nil:
		return true, nil
	}
	r.validated[jql] = err
	return false, err
}

// queryValidationError describes a failed validation of a query: Jira refuses an invalid query
// with a 400, any other failure leaves the query unchecked.
func queryValidationError(err error) error {
	if code, ok := statusCode(err); ok && code == http.StatusBadRequest {
		return fmt.Errorf("the query is invalid: %w", err)
	}
	return fmt.Errorf("the query cannot be validated: %w", err)
}

// syncProjects reads the configured projects on at most maxConcurrency workers, and returns
// once every worker has ended.
func (r *syncRun) syncProjects(ctx context.Context, reads syncReads) {
	keys := r.source.projectKeys
	work := make(chan string)

	var workers sync.WaitGroup
	for range min(r.source.maxConcurrency, len(keys)) {
		workers.Go(func() {
			for key := range work {
				r.syncProject(ctx, reads, key)
			}
		})
	}

feed:
	for _, key := range keys {
		select {
		case work <- key:
		case <-ctx.Done():
			break feed
		}
	}
	close(work)
	workers.Wait()
}

// emit sends an upsert of dataType carrying values and the site reference, targeted at targets,
// at the current time.
func (r *syncRun) emit(ctx context.Context, dataType string, values map[string]any, targets []string) error {
	return r.emitAt(ctx, dataType, values, targets, timeSource())
}

// emitAt sends an upsert of dataType carrying values and the site reference, targeted at
// targets, at the time at.
func (r *syncRun) emitAt(ctx context.Context, dataType string, values map[string]any, targets []string, at time.Time) error {
	values[siteValuesKey] = r.source.site.values()
	data := source.Data{
		Type:      dataType,
		Operation: source.DataOperationUpsert,
		Values:    values,
		Time:      at,
		Mappings:  targets,
	}
	if err := send(ctx, r.results, data); err != nil {
		return err
	}

	r.mu.Lock()
	r.emitted[dataType]++
	r.mu.Unlock()
	return nil
}

// invalidMapping logs and collects a mapping that is skipped because it is invalid.
func (r *syncRun) invalidMapping(dataType, name string, err error) {
	r.log.Error("a mapping is invalid, it is skipped", "mapping", name, "type", dataType, "error", err.Error())

	r.mu.Lock()
	defer r.mu.Unlock()
	r.invalidMappings++
	r.errs = append(r.errs, fmt.Errorf("%s: %w", mappingLabel(dataType, name), err))
}

// mappingLabel names a mapping in an error. A data type requested without mappings reads with
// the configuration alone.
func mappingLabel(dataType, name string) string {
	if name == "" {
		return "the configuration of the " + dataType + " data type"
	}
	return "mapping " + name
}

// fail handles the failure of a part of a project: dataType for the project with key, read for
// mappings when the part concerns only some of them. A Retry-After above the maximum wait stops
// the sync. A part that ended because the sync is stopping is neither logged nor collected.
// Every other failure is logged and collected, and the sync goes on.
func (r *syncRun) fail(ctx context.Context, key, dataType string, mappings []string, err error) {
	r.failWith(ctx, "a part of the sync failed, it is skipped", key, dataType, mappings, err)
}

// failWith handles the failure of a part as fail does, logging message with the extra log
// fields. It reports whether the failure was logged and collected.
func (r *syncRun) failWith(ctx context.Context, message, key, dataType string, mappings []string, err error, extra ...any) bool {
	switch {
	case errors.Is(err, ErrRateLimited):
		r.stop(key, dataType, fmt.Errorf("project %s: %s: %w", key, dataType, err))
		return false
	case ctx.Err() != nil:
		return false
	}

	fields := []any{"project", key, "type", dataType, "error", err.Error()}
	if len(mappings) > 0 && mappings[0] != "" {
		fields = append(fields, "mapping", strings.Join(mappings, ", "))
	}
	r.log.Error(message, append(fields, extra...)...)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.failedParts++
	r.errs = append(r.errs, fmt.Errorf("project %s: %s: %w", key, dataType, err))
	return true
}

// failProject handles a project that cannot be read. A project Jira does not find is either
// deleted or not visible to the token.
func (r *syncRun) failProject(ctx context.Context, key string, err error) {
	if code, ok := statusCode(err); !ok || code != http.StatusNotFound {
		r.fail(ctx, key, projectType, nil, err)
		return
	}

	r.log.Error("a project is not found or not visible, it is skipped", "project", key)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.failedParts++
	r.errs = append(r.errs, fmt.Errorf("project %s: %w", key, errProjectNotVisible))
}

// stop stops the sync with err, the first time it is called: the workers end their current part
// without logging or collecting it.
func (r *syncRun) stop(key, dataType string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopErr != nil {
		return
	}

	fields := []any{"type", dataType, "error", err.Error()}
	if key != "" {
		fields = append(fields, "project", key)
	}
	r.log.Error("jira asks to wait longer than the maximum wait, the sync stops", fields...)
	r.stopErr = err
	r.cancel(err)
}

// finish logs the summary of the sync and returns its failures.
func (r *syncRun) finish() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	fields := make([]any, 0, 2*len(knownTypes)+8)
	for _, dataType := range knownTypes {
		fields = append(fields, summaryKeys[dataType], r.emitted[dataType])
	}
	fields = append(fields,
		"withheld", r.withheld,
		"invalidMappings", r.invalidMappings,
		"failedParts", r.failedParts,
		"stopped", r.stopErr != nil,
	)
	r.log.Info("sync completed", fields...)

	errs := r.errs
	if r.stopErr != nil {
		errs = append(errs, r.stopErr)
	}
	return handleErr(errors.Join(errs...))
}
