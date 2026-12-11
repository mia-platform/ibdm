// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	qualitySignalsType  = "qualitySignals"
	securitySignalsType = "securitySignals"
	issueAggregateType  = "issueAggregate"

	// extraScope is the extra key of a signals mapping that tells whether its metrics are
	// computed per project or per component.
	extraScope = "scope"
	// extraMetrics is the extra key of a signals mapping that lists its metrics.
	extraMetrics = "metrics"
	// extraMaxGroups is the extra key of a signals mapping that bounds the groups of a grouped
	// metric.
	extraMaxGroups = "maxGroups"

	scopeProject   = "project"
	scopeComponent = "component"

	// defaultMaxGroups is the number of groups a grouped metric reports at most when its
	// mapping does not choose it.
	defaultMaxGroups = 100

	computedAtValuesKey = "computedAt"
	metricsValuesKey    = "metrics"
)

// signalsTypes lists the data types holding metrics, in the order a sync computes them. They
// share one implementation: each exists so that a built-in mapping can target it alone.
var signalsTypes = []string{qualitySignalsType, securitySignalsType, issueAggregateType}

// The keys of a metric definition.
const (
	metricName        = "name"
	metricJQL         = "jql"
	metricAggregation = "aggregation"
	metricGroupBy     = "groupBy"
	metricDays        = "days"
	metricField       = "field"
)

// metricKeys lists the keys a metric definition may declare.
var metricKeys = []string{metricName, metricJQL, metricAggregation, metricGroupBy, metricDays, metricField}

// metricNamePattern is the form of the name of a metric, which is a key of the metrics value.
var metricNamePattern = regexp.MustCompile(`^[a-z][A-Za-z0-9]*$`)

var (
	// errNoMetrics is wrapped in the error of a signals mapping that declares no metric.
	errNoMetrics = errors.New("metrics is required")
	// errInvalidComponentID is returned for a component whose id is not a number: the id is
	// written into the queries of the component.
	errInvalidComponentID = errors.New("the id of the component is not a number")
	// errComponentsUnreadable is wrapped in the error of the signals items of component scope of
	// a project whose components cannot be listed.
	errComponentsUnreadable = errors.New("the components cannot be listed")
)

// signalsSpec is the resolved extra of a signals mapping. Mappings whose specs encode to the
// same JSON share one computation and one emission.
type signalsSpec struct {
	Scope     string `json:"scope"`
	MaxGroups int    `json:"maxGroups"`
	// Metrics are sorted by name.
	Metrics []metricSpec `json:"metrics"`
}

// metricSpec is a resolved metric definition.
type metricSpec struct {
	Name string `json:"name"`
	// JQL is the query of the metric with its placeholders resolved, not restricted to a
	// project yet.
	JQL         string `json:"jql"`
	Aggregation string `json:"aggregation"`
	GroupBy     string `json:"groupBy,omitempty"`
	// Field is the date field of the window of countInWindow.
	Field string `json:"field,omitempty"`
	// Days is the window of countInWindow and averageResolutionDays, or the age threshold of
	// countOlderThan. Zero when the metric has none.
	Days int `json:"days,omitempty"`
	// SLADays holds the age threshold of every priority, for countOlderThan grouped by priority
	// without days. A priority without an entry has no threshold.
	SLADays map[string]int `json:"slaDays,omitempty"`
	// NotConfigured marks a countOlderThan without any threshold: its value is null and
	// nothing is read for it.
	NotConfigured bool `json:"notConfigured,omitempty"`
}

// signalsGroup is one signals item computed for every project, shared by the mappings of a
// data type whose specs are the same.
type signalsGroup struct {
	dataType string
	spec     signalsSpec
	// mappings lists the names of the mappings of the group, sorted.
	mappings []string
	// targets is the Data.Mappings value of the items the group emits.
	targets []string
}

// key returns the canonical form of spec.
func (s signalsSpec) key() string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

// resolveSignalsSpec resolves the extra of a mapping of a signals data type: the scope (project
// by default), the bound of the groups (defaultMaxGroups by default) and the metrics, which are
// required. The errors name metrics, never their queries.
func (s *Source) resolveSignalsSpec(dataType string, extra source.Extra) (signalsSpec, error) {
	if err := checkExtraKeys(dataType, extra); err != nil {
		return signalsSpec{}, err
	}

	spec := signalsSpec{Scope: scopeProject, MaxGroups: defaultMaxGroups}
	if value, declared := extra[extraScope]; declared {
		text, _ := value.(string)
		if text != scopeProject && text != scopeComponent {
			return signalsSpec{}, fmt.Errorf("%w: %s must be %s or %s", errInvalidExtraValue, extraScope, scopeProject, scopeComponent)
		}
		spec.Scope = text
	}
	if value, declared := extra[extraMaxGroups]; declared {
		maxGroups, ok := intValue(value)
		if !ok || maxGroups < 1 {
			return signalsSpec{}, fmt.Errorf("%w: %s must be a positive integer", errInvalidExtraValue, extraMaxGroups)
		}
		spec.MaxGroups = maxGroups
	}

	value, declared := extra[extraMetrics]
	if !declared {
		return signalsSpec{}, errNoMetrics
	}
	definitions, ok := value.([]any)
	if !ok || len(definitions) == 0 {
		return signalsSpec{}, fmt.Errorf("%w: %s must be a non-empty list of metric definitions", errInvalidExtraValue, extraMetrics)
	}

	for i, item := range definitions {
		definition, ok := item.(map[string]any)
		if !ok {
			return signalsSpec{}, fmt.Errorf("%w: metric %d is not an object", errInvalidExtraValue, i+1)
		}
		metric, err := s.resolveMetric(definition)
		if err != nil {
			return signalsSpec{}, metricError(i, definition, err)
		}
		if slices.ContainsFunc(spec.Metrics, func(other metricSpec) bool { return other.Name == metric.Name }) {
			return signalsSpec{}, fmt.Errorf("%w: metric %s is declared more than once", errInvalidExtraValue, metric.Name)
		}
		spec.Metrics = append(spec.Metrics, metric)
	}
	slices.SortFunc(spec.Metrics, func(a, b metricSpec) int { return strings.Compare(a.Name, b.Name) })

	return spec, nil
}

// metricError names the metric at index i in err: by its name when it is valid, by its
// position otherwise, so that a malformed name is never echoed.
func metricError(i int, definition map[string]any, err error) error {
	if name, ok := definition[metricName].(string); ok && metricNamePattern.MatchString(name) {
		return fmt.Errorf("metric %s: %w", name, err)
	}
	return fmt.Errorf("metric %d: %w", i+1, err)
}

// resolveMetric resolves one metric definition.
func (s *Source) resolveMetric(definition map[string]any) (metricSpec, error) {
	var unknown []string
	for key := range definition {
		if !slices.Contains(metricKeys, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return metricSpec{}, fmt.Errorf("%w: %s", errUnknownExtraKey, strings.Join(unknown, ", "))
	}

	name, _ := definition[metricName].(string)
	if !metricNamePattern.MatchString(name) {
		return metricSpec{}, fmt.Errorf("%w: the name must start with a lowercase letter and hold only letters and digits", errInvalidExtraValue)
	}

	jql, _ := definition[metricJQL].(string)
	if strings.TrimSpace(jql) == "" {
		return metricSpec{}, fmt.Errorf("%w: %s must be a non-empty string", errInvalidExtraValue, metricJQL)
	}
	resolved, err := resolveQuery(jql, s.definitions)
	if err != nil {
		return metricSpec{}, err
	}

	metric := metricSpec{Name: name, JQL: resolved}
	if err := s.resolveMetricParameters(definition, &metric); err != nil {
		return metricSpec{}, err
	}
	return metric, nil
}

// resolveMetricParameters reads the aggregation of a metric definition and the parameters it
// takes into metric.
func (s *Source) resolveMetricParameters(definition map[string]any, metric *metricSpec) error {
	aggregation, _ := definition[metricAggregation].(string)
	rule, known := aggregationRules[aggregation]
	if !known {
		return fmt.Errorf("%w: %s must be one of %s", errInvalidExtraValue, metricAggregation, strings.Join(aggregationNames, ", "))
	}
	metric.Aggregation = aggregation

	if err := s.resolveGroupBy(definition, rule, metric); err != nil {
		return err
	}

	if value, declared := definition[metricDays]; declared {
		days, ok := intValue(value)
		switch {
		case !rule.days:
			return fmt.Errorf("%w: %s takes no %s", errInvalidExtraValue, aggregation, metricDays)
		case !ok || days < 1:
			return fmt.Errorf("%w: %s must be a positive integer", errInvalidExtraValue, metricDays)
		}
		metric.Days = days
	} else if rule.daysRequired {
		return fmt.Errorf("%w: %s needs %s", errInvalidExtraValue, aggregation, metricDays)
	}

	if value, declared := definition[metricField]; declared {
		field, _ := value.(string)
		switch {
		case !rule.field:
			return fmt.Errorf("%w: %s takes no %s", errInvalidExtraValue, aggregation, metricField)
		case field != windowFieldCreated && field != windowFieldResolved:
			return fmt.Errorf("%w: %s must be %s or %s", errInvalidExtraValue, metricField, windowFieldCreated, windowFieldResolved)
		}
		metric.Field = field
	} else if rule.field {
		return fmt.Errorf("%w: %s needs %s", errInvalidExtraValue, aggregation, metricField)
	}

	if metric.Aggregation == aggregationCountOlderThan && metric.Days == 0 {
		return s.resolveSLADays(metric)
	}
	return nil
}

// resolveGroupBy reads the grouping of a metric definition into metric.
func (s *Source) resolveGroupBy(definition map[string]any, rule aggregationRule, metric *metricSpec) error {
	value, declared := definition[metricGroupBy]
	if !declared {
		return nil
	}

	groupBy, _ := value.(string)
	_, known := groupFields[groupBy]
	switch {
	case !rule.groupBy:
		return fmt.Errorf("%w: %s takes no %s", errInvalidExtraValue, metric.Aggregation, metricGroupBy)
	case !known:
		return fmt.Errorf("%w: %s must be one of %s", errInvalidExtraValue, metricGroupBy, strings.Join(groupByNames, ", "))
	case groupBy == groupByEpic && s.fields.epicLinkID == "":
		return fmt.Errorf("%w: %s %s needs exactly one epic link field on the site", errInvalidExtraValue, metricGroupBy, groupByEpic)
	}
	metric.GroupBy = groupBy
	return nil
}

// resolveSLADays gives a countOlderThan without days the service level thresholds of the
// configuration, which apply only to a metric grouped by priority. Without any threshold the
// metric is not configured and its value is null.
func (s *Source) resolveSLADays(metric *metricSpec) error {
	if metric.GroupBy != groupByPriority {
		return fmt.Errorf("%w: %s needs %s unless it is grouped by %s", errInvalidExtraValue, metric.Aggregation, metricDays, groupByPriority)
	}
	if len(s.slaDays) == 0 {
		metric.NotConfigured = true
		return nil
	}
	metric.SLADays = s.slaDays
	return nil
}

// intValue returns value as an int when it is an integer, as YAML and JSON decode it.
func intValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), typed >= math.MinInt && typed <= math.MaxInt
	case uint64:
		return int(typed), typed <= math.MaxInt //nolint:gosec // checked against MaxInt
	case float64:
		return int(typed), typed == math.Trunc(typed) && typed >= math.MinInt && typed <= math.MaxInt
	default:
		return 0, false
	}
}

// prepareSignals validates the mappings of a signals data type and groups those whose specs
// are the same. Every distinct query is validated by Jira once per sync.
func (r *syncRun) prepareSignals(ctx context.Context, dataType string, extras source.MappingExtras) []signalsGroup {
	names := extras.Names()
	if len(names) == 0 {
		r.invalidMapping(dataType, "", errNoMetrics)
		return nil
	}

	var keys []string
	pending := make(map[string]*signalsGroup)
	for _, name := range names {
		spec, err := r.source.resolveSignalsSpec(dataType, extras[name])
		if err != nil {
			r.invalidMapping(dataType, name, err)
			continue
		}
		group, found := pending[spec.key()]
		if !found {
			group = &signalsGroup{dataType: dataType, spec: spec}
			pending[spec.key()] = group
			keys = append(keys, spec.key())
		}
		group.mappings = append(group.mappings, name)
	}

	groups := make([]signalsGroup, 0, len(keys))
	for _, key := range keys {
		group := pending[key]
		metric, stopped, err := r.validateMetrics(ctx, dataType, group.spec)
		if stopped {
			return nil
		}
		if err == nil {
			group.targets = extras.Target(group.mappings)
			groups = append(groups, *group)
			continue
		}
		for _, name := range group.mappings {
			r.invalidMapping(dataType, name, fmt.Errorf("metric %s: %w", metric, queryValidationError(err)))
		}
	}
	return groups
}

// validateMetrics validates the query of every metric of spec. It returns the name of the
// first metric whose query fails with its error, or true when the sync must stop.
func (r *syncRun) validateMetrics(ctx context.Context, dataType string, spec signalsSpec) (string, bool, error) {
	for _, metric := range spec.Metrics {
		stopped, err := r.validateQuery(ctx, dataType, metric.JQL)
		if stopped {
			return "", true, nil
		}
		if err != nil {
			return metric.Name, false, err
		}
	}
	return "", false, nil
}

// signalsOutcome is the result of one signals item: its values when every metric succeeded,
// the error that withholds it otherwise.
type signalsOutcome struct {
	group *signalsGroup
	// component is the component of an item of component scope, nil for project scope.
	component *jiraComponent
	values    map[string]any
	// computedAt is the time the item was computed at, which is also the time of its emission.
	computedAt time.Time
	// metric names the metrics of the failing read, empty when the item did not fail on one.
	metric string
	err    error
}

// projectSignals computes the signals items of project for every group, in order, and hands
// each outcome to handle. It is the one recompute of the signals of a project: the sync calls
// it for every live project, and so does a recompute triggered by a change in the project. An
// item is computed whole or withheld: a failing read hands its error to handle and leaves the
// other items untouched. It returns early when ctx is done.
func (s *Source) projectSignals(ctx context.Context, project jiraProject, groups []signalsGroup, handle func(signalsOutcome)) {
	if !isNumericID(project.ID) {
		for i := range groups {
			handle(signalsOutcome{group: &groups[i], err: errInvalidProjectID})
		}
		return
	}

	var components []jiraComponent
	var componentsErr error
	componentsRead := false
	for i := range groups {
		if ctx.Err() != nil {
			return
		}
		group := &groups[i]
		if group.spec.Scope == scopeProject {
			handle(s.signalsItem(ctx, project, group, nil))
			continue
		}

		if !componentsRead {
			components, componentsErr = s.client.listComponents(ctx, project.Key)
			componentsRead = true
		}
		if componentsErr != nil {
			handle(signalsOutcome{group: group, err: fmt.Errorf("%w: %w", errComponentsUnreadable, componentsErr)})
			continue
		}
		for j := range components {
			if ctx.Err() != nil {
				return
			}
			handle(s.signalsItem(ctx, project, group, &components[j]))
		}
	}
}

// signalsItem computes the signals item of group for project, or for one of its components.
func (s *Source) signalsItem(ctx context.Context, project jiraProject, group *signalsGroup, component *jiraComponent) signalsOutcome {
	now := timeSource()
	outcome := signalsOutcome{group: group, component: component, computedAt: now}

	componentID := ""
	if component != nil {
		componentID = string(component.ID)
		if !isNumericID(component.ID) {
			outcome.err = errInvalidComponentID
			return outcome
		}
	}

	fields := []any{"project", project.Key, "type", group.dataType, "mapping", strings.Join(group.mappings, ", ")}
	if component != nil {
		fields = append(fields, "component", componentID)
	}
	log := logger.FromContext(ctx).WithName(loggerName).With(fields...)

	calc := &metricsComputation{
		source:      s,
		spec:        group.spec,
		projectID:   string(project.ID),
		componentID: componentID,
		now:         now,
		log:         log,
	}
	metrics, failed, err := calc.run(ctx)
	if err != nil {
		outcome.metric = failed
		outcome.err = err
		return outcome
	}

	outcome.values = map[string]any{
		projectValuesKey:    projectRef(project),
		computedAtValuesKey: now.UTC().Format(time.RFC3339),
		metricsValuesKey:    metrics,
	}
	if component != nil {
		outcome.values[componentType] = map[string]any{keyID: componentID, keyName: component.Name}
	}
	return outcome
}

// syncSignals computes and emits the signals items of project for the groups of reads. A
// withheld item is logged and collected, and the next item is computed.
func (r *syncRun) syncSignals(ctx context.Context, project jiraProject, groups []signalsGroup) {
	r.source.projectSignals(ctx, project, groups, func(outcome signalsOutcome) {
		group := outcome.group
		if outcome.err != nil {
			r.withhold(ctx, project.Key, outcome)
			return
		}
		if err := r.emitAt(ctx, group.dataType, outcome.values, group.targets, outcome.computedAt); err != nil {
			r.fail(ctx, project.Key, group.dataType, group.mappings, err)
		}
	})
}

// withhold logs and collects a signals item that is not emitted because a read failed: the item
// keeps its previous value in the Catalog.
func (r *syncRun) withhold(ctx context.Context, key string, outcome signalsOutcome) {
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

	group := outcome.group
	if !r.failWith(ctx, "a signals item cannot be computed, it is withheld", key, group.dataType, group.mappings, err, fields...) {
		return
	}
	// Without the components the number of withheld items is unknown: the failure counts as a
	// failed part only.
	if !errors.Is(outcome.err, errComponentsUnreadable) {
		r.mu.Lock()
		r.withheld++
		r.mu.Unlock()
	}
}
