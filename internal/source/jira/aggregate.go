// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
)

// The aggregations a metric applies to the work items its query selects.
const (
	aggregationCount                 = "count"
	aggregationOldest                = "oldest"
	aggregationCountOlderThan        = "countOlderThan"
	aggregationCountInWindow         = "countInWindow"
	aggregationAverageResolutionDays = "averageResolutionDays"
	aggregationLastUpdated           = "lastUpdated"
)

// The work item fields a metric groups by.
const (
	groupByPriority       = "priority"
	groupByStatus         = "status"
	groupByStatusCategory = "statusCategory"
	groupByIssueType      = "issuetype"
	groupByComponent      = "component"
	groupByLabel          = "label"
	groupByParent         = "parent"
	groupByEpic           = "epic"
)

const (
	// groupNone collects the work items with no value for the field a metric groups by.
	groupNone = "(none)"
	// groupOther collects the groups beyond the bound of a grouped metric.
	groupOther = "(other)"

	groupedTotalKey  = "total"
	groupedGroupsKey = "groups"

	windowFieldCreated  = "created"
	windowFieldResolved = "resolved"

	orderByCreated = "ORDER BY created ASC"
	orderByUpdated = "ORDER BY updated DESC"

	hoursPerDay = 24
	// decimalsFactor rounds an average to one decimal.
	decimalsFactor = 10
)

// aggregationRule tells which parameters an aggregation takes.
type aggregationRule struct {
	groupBy      bool
	days         bool
	daysRequired bool
	field        bool
}

// aggregationRules lists the aggregations and the parameters each takes.
var aggregationRules = map[string]aggregationRule{
	aggregationCount:                 {groupBy: true},
	aggregationOldest:                {},
	aggregationCountOlderThan:        {groupBy: true, days: true},
	aggregationCountInWindow:         {groupBy: true, days: true, daysRequired: true, field: true},
	aggregationAverageResolutionDays: {days: true, daysRequired: true},
	aggregationLastUpdated:           {},
}

// aggregationNames lists the aggregations, sorted, for the errors.
var aggregationNames = slices.Sorted(maps.Keys(aggregationRules))

// groupFields maps every grouping to the work item field it reads. The epic is read from the
// Epic Link field of the site, whose id the field catalogue knows.
var groupFields = map[string]string{
	groupByPriority:       fieldPriority,
	groupByStatus:         fieldStatus,
	groupByStatusCategory: fieldStatus,
	groupByIssueType:      fieldIssueType,
	groupByComponent:      fieldComponents,
	groupByLabel:          fieldLabels,
	groupByParent:         fieldParent,
	groupByEpic:           "",
}

// groupByNames lists the groupings, sorted, for the errors.
var groupByNames = slices.Sorted(maps.Keys(groupFields))

// readKind tells how a metric reads its work items.
type readKind int

const (
	// readTotal reads only the number of matching work items.
	readTotal readKind = iota
	// readListing lists every matching work item with the fields the metric needs.
	readListing
	// readOldest reads the matching work item created first.
	readOldest
	// readLatest reads the matching work item updated last.
	readLatest
)

// kind returns how m reads its work items.
func (m metricSpec) kind() readKind {
	switch m.Aggregation {
	case aggregationOldest:
		return readOldest
	case aggregationLastUpdated:
		return readLatest
	case aggregationCount, aggregationCountInWindow:
		if m.GroupBy == "" {
			return readTotal
		}
	}
	return readListing
}

// query returns the query m runs for the project with projectID, restricted to the component
// with componentID when it is set, and to the window of m when it has one.
func (m metricSpec) query(projectID, componentID string) string {
	query := projectQuery(projectID, m.JQL)
	if componentID != "" {
		query += " AND component = " + componentID
	}

	switch m.Aggregation {
	case aggregationCountInWindow:
		query += " AND " + m.Field + " >= -" + strconv.Itoa(m.Days) + "d"
	case aggregationAverageResolutionDays:
		query += " AND " + windowFieldResolved + " >= -" + strconv.Itoa(m.Days) + "d"
	}
	return query
}

// listingFields returns the fields a listing reads for m, given the id of the Epic Link field.
func (m metricSpec) listingFields(epicLinkID string) []string {
	var fields []string
	if m.GroupBy != "" {
		field := groupFields[m.GroupBy]
		if m.GroupBy == groupByEpic {
			field = epicLinkID
		}
		fields = append(fields, field)
	}

	switch m.Aggregation {
	case aggregationCountOlderThan:
		fields = append(fields, fieldCreated)
	case aggregationAverageResolutionDays:
		fields = append(fields, fieldCreated, fieldResolved)
	}
	return fields
}

// metricRead is one read of work items shared by the metrics of an item whose queries are the
// same. A listing serves every metric of the read; without one, each kind of read the metrics
// need is made once.
type metricRead struct {
	query   string
	listing bool
	total   bool
	oldest  bool
	latest  bool
	fields  map[string]bool
	metrics []int
}

// metricsComputation computes the metrics of one signals item.
type metricsComputation struct {
	source      *Source
	spec        signalsSpec
	projectID   string
	componentID string
	// now is the time the item is computed at: ages are measured from it.
	now time.Time
	log logger.Logger
}

// run computes every metric of the item. On a failing read it returns the names of the metrics
// of that read and the error, and computes nothing more: the item is withheld whole.
func (c *metricsComputation) run(ctx context.Context) (map[string]any, string, error) {
	states := make([]*metricState, len(c.spec.Metrics))
	for i := range c.spec.Metrics {
		states[i] = newMetricState(&c.spec.Metrics[i], c.now)
	}

	for _, read := range c.reads() {
		if err := c.execute(ctx, read, states); err != nil {
			names := make([]string, 0, len(read.metrics))
			for _, i := range read.metrics {
				names = append(names, c.spec.Metrics[i].Name)
			}
			return nil, strings.Join(names, ", "), err
		}
	}

	metrics := make(map[string]any, len(states))
	for _, state := range states {
		value, groups := state.value(c.source.priorities, c.spec.MaxGroups)
		if groups > 0 {
			c.log.Warn("a metric has more groups than its bound, the rest are counted together",
				"metric", state.spec.Name, "groups", groups, "maxGroups", c.spec.MaxGroups, "group", groupOther)
		}
		metrics[state.spec.Name] = value
	}
	return metrics, "", nil
}

// reads returns the reads of the item, in the order of the first metric needing each. A metric
// that is not configured reads nothing.
func (c *metricsComputation) reads() []*metricRead {
	var reads []*metricRead
	byQuery := make(map[string]*metricRead)
	for i, metric := range c.spec.Metrics {
		if metric.NotConfigured {
			continue
		}

		query := metric.query(c.projectID, c.componentID)
		read, found := byQuery[query]
		if !found {
			read = &metricRead{query: query, fields: make(map[string]bool)}
			byQuery[query] = read
			reads = append(reads, read)
		}
		read.metrics = append(read.metrics, i)

		switch metric.kind() {
		case readTotal:
			read.total = true
		case readOldest:
			read.oldest = true
		case readLatest:
			read.latest = true
		case readListing:
			read.listing = true
			for _, field := range metric.listingFields(c.source.fields.epicLinkID) {
				read.fields[field] = true
			}
		}
	}

	for _, read := range reads {
		if read.listing && read.oldest {
			read.fields[fieldCreated] = true
		}
		if read.listing && read.latest {
			read.fields[fieldUpdated] = true
		}
	}
	return reads
}

// execute makes read and feeds its work items to the states of its metrics.
func (c *metricsComputation) execute(ctx context.Context, read *metricRead, states []*metricState) error {
	client := c.source.client
	if read.listing {
		fields := slices.Sorted(maps.Keys(read.fields))
		return client.searchIssues(ctx, read.query, fields, func(page []json.RawMessage) error {
			for _, raw := range page {
				item, err := c.decode(ctx, raw)
				if err != nil {
					return err
				}
				for _, i := range read.metrics {
					states[i].add(item)
				}
			}
			return nil
		})
	}

	if read.total {
		total, err := client.countIssues(ctx, read.query)
		if err != nil {
			return err
		}
		c.feed(read, states, readTotal, func(state *metricState) { state.total = total })
	}
	if read.oldest {
		if err := c.executeFirst(ctx, read, states, readOldest, orderByCreated, fieldCreated); err != nil {
			return err
		}
	}
	if read.latest {
		return c.executeFirst(ctx, read, states, readLatest, orderByUpdated, fieldUpdated)
	}
	return nil
}

// executeFirst reads the first work item of read in order, with field, and gives it to the
// metrics of read of kind.
func (c *metricsComputation) executeFirst(ctx context.Context, read *metricRead, states []*metricState, kind readKind, order, field string) error {
	raw, err := c.source.client.firstIssue(ctx, read.query+" "+order, field)
	if err != nil {
		return err
	}

	var item *issueValues
	if raw != nil {
		decoded, err := c.decode(ctx, raw)
		if err != nil {
			return err
		}
		if (kind == readOldest && decoded.Created == nil) || (kind == readLatest && decoded.Updated == nil) {
			return fmt.Errorf("work item %s has no %s date", decoded.ID, field)
		}
		item = &decoded
	}
	c.feed(read, states, kind, func(state *metricState) { state.first = item })
	return nil
}

// feed applies set to the states of the metrics of read that read with kind.
func (c *metricsComputation) feed(read *metricRead, states []*metricState, kind readKind, set func(*metricState)) {
	for _, i := range read.metrics {
		if c.spec.Metrics[i].kind() == kind {
			set(states[i])
		}
	}
}

// decode decodes a work item of a read. A work item that cannot be decoded fails the read: a
// metric is never computed on part of its work items.
func (c *metricsComputation) decode(ctx context.Context, raw json.RawMessage) (issueValues, error) {
	record, err := c.source.fields.decodeIssue(ctx, raw, fieldSelection{})
	if err != nil {
		return issueValues{}, err
	}
	return record.Issue, nil
}

// metricState accumulates the work items of one metric.
type metricState struct {
	spec *metricSpec
	now  time.Time

	// total is the number of matching work items, counted once each.
	total int
	// counts holds the count of every group.
	counts map[string]int
	// resolutionDays sums the resolution times, in days, of the resolutions work items read.
	resolutionDays float64
	resolutions    int
	// first is the work item an oldest or lastUpdated metric reports, nil when none matches.
	first *issueValues
}

func newMetricState(spec *metricSpec, now time.Time) *metricState {
	return &metricState{spec: spec, now: now, counts: make(map[string]int)}
}

// add accounts for item, a work item of a listing.
func (m *metricState) add(item issueValues) {
	switch m.spec.Aggregation {
	case aggregationCount, aggregationCountInWindow:
		m.total++
		m.countGroups(item)
	case aggregationCountOlderThan:
		m.addOlder(item)
	case aggregationAverageResolutionDays:
		if item.Created != nil && item.Resolved != nil {
			m.resolutionDays += item.Resolved.Sub(item.Created.Time).Hours() / hoursPerDay
			m.resolutions++
		}
	case aggregationOldest:
		if item.Created != nil && (m.first == nil || item.Created.Before(m.first.Created.Time)) {
			m.first = &item
		}
	case aggregationLastUpdated:
		if item.Updated != nil && (m.first == nil || item.Updated.After(m.first.Updated.Time)) {
			m.first = &item
		}
	}
}

// countGroups counts item once in each of its groups.
func (m *metricState) countGroups(item issueValues) {
	if m.spec.GroupBy == "" {
		return
	}
	for _, group := range groupsOf(m.spec.GroupBy, item) {
		m.counts[group]++
	}
}

// addOlder accounts for item in a countOlderThan: every group it belongs to is reported, and
// it is counted when it is older than the threshold of its priority, or than days.
func (m *metricState) addOlder(item issueValues) {
	var groups []string
	if m.spec.GroupBy != "" {
		groups = groupsOf(m.spec.GroupBy, item)
		for _, group := range groups {
			if _, seen := m.counts[group]; !seen {
				m.counts[group] = 0
			}
		}
	}

	days := m.spec.Days
	if days == 0 {
		days = m.spec.SLADays[groups[0]]
	}
	if days == 0 || item.Created == nil || m.now.Sub(item.Created.Time) <= time.Duration(days)*hoursPerDay*time.Hour {
		return
	}

	m.total++
	for _, group := range groups {
		m.counts[group]++
	}
}

// value returns the value of the metric, and the number of its groups before the bound
// applied when some were counted together, zero otherwise.
func (m *metricState) value(priorities []string, maxGroups int) (any, int) {
	switch m.spec.Aggregation {
	case aggregationOldest:
		return m.oldestValue(), 0
	case aggregationLastUpdated:
		if m.first == nil {
			return nil, 0
		}
		return m.first.Updated.UTC().Format(time.RFC3339), 0
	case aggregationAverageResolutionDays:
		if m.resolutions == 0 {
			return nil, 0
		}
		return math.Round(m.resolutionDays/float64(m.resolutions)*decimalsFactor) / decimalsFactor, 0
	}

	if m.spec.NotConfigured {
		return nil, 0
	}
	if m.spec.GroupBy == "" {
		return m.total, 0
	}

	var fixed []string
	if m.spec.GroupBy == groupByPriority {
		fixed = priorities
	}
	groups, count := boundGroups(m.groupValues(fixed), fixed, maxGroups)
	return map[string]any{groupedTotalKey: m.total, groupedGroupsKey: groups}, count
}

// oldestValue returns the value of an oldest metric: the key, the creation time and the age in
// whole days of the work item, or nil when none matches.
func (m *metricState) oldestValue() any {
	if m.first == nil {
		return nil
	}
	created := m.first.Created.Time
	return map[string]any{
		keyKey:    m.first.Key,
		"created": created.UTC().Format(time.RFC3339),
		"ageDays": max(int(m.now.Sub(created).Hours()/hoursPerDay), 0),
	}
}

// groupValues returns the value of every group, the fixed ones included: a count, or nil for a
// priority without a service level threshold.
func (m *metricState) groupValues(fixed []string) map[string]*int {
	values := make(map[string]*int, len(m.counts)+len(fixed))
	for _, group := range fixed {
		values[group] = new(0)
	}
	for group, count := range m.counts {
		values[group] = new(count)
	}
	if m.spec.SLADays != nil {
		for group := range values {
			if _, ok := m.spec.SLADays[group]; !ok {
				values[group] = nil
			}
		}
	}
	return values
}

// boundGroups keeps at most maxGroups groups of values: the fixed ones always, then the largest
// ones, ties broken by name. The others are summed under groupOther, which is nil when none of
// them has a value. It returns the groups and, when some were summed, their number before the
// bound applied, zero otherwise.
func boundGroups(values map[string]*int, fixed []string, maxGroups int) (map[string]any, int) {
	out := make(map[string]any, min(len(values), maxGroups+1))
	others := make([]string, 0, len(values))
	for group, value := range values {
		if slices.Contains(fixed, group) {
			out[group] = intOrNil(value)
			continue
		}
		others = append(others, group)
	}
	slices.SortFunc(others, func(a, b string) int {
		return cmp.Or(cmp.Compare(valueOrMinus(values[b]), valueOrMinus(values[a])), strings.Compare(a, b))
	})

	keep := max(maxGroups-len(out), 0)
	if len(others) <= keep {
		for _, group := range others {
			out[group] = intOrNil(values[group])
		}
		return out, 0
	}

	var other *int
	for i, group := range others {
		switch {
		case i < keep:
			out[group] = intOrNil(values[group])
		case values[group] == nil:
		case other == nil:
			other = new(*values[group])
		default:
			*other += *values[group]
		}
	}
	out[groupOther] = intOrNil(other)
	return out, len(values)
}

// intOrNil returns the int value points to, or nil.
func intOrNil(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

// valueOrMinus returns the int value points to, or -1, so that a group without a value sorts
// after every group with one.
func valueOrMinus(value *int) int {
	if value == nil {
		return -1
	}
	return *value
}

// groupExtractors returns the values of a work item for every grouping, none when its field is
// empty.
var groupExtractors = map[string]func(issueValues) []string{
	groupByPriority: func(item issueValues) []string {
		if item.Priority == nil {
			return nil
		}
		return []string{item.Priority.Name}
	},
	groupByStatus: func(item issueValues) []string {
		if item.Status == nil {
			return nil
		}
		return []string{item.Status.Name}
	},
	groupByStatusCategory: func(item issueValues) []string {
		if item.Status == nil {
			return nil
		}
		return []string{item.Status.Category}
	},
	groupByIssueType: func(item issueValues) []string {
		if item.IssueType == nil {
			return nil
		}
		return []string{item.IssueType.Name}
	},
	groupByComponent: func(item issueValues) []string {
		names := make([]string, 0, len(item.Components))
		for _, component := range item.Components {
			names = append(names, component.Name)
		}
		return names
	},
	groupByLabel: func(item issueValues) []string {
		return slices.Clone(item.Labels)
	},
	groupByParent: func(item issueValues) []string {
		if item.Parent == nil {
			return nil
		}
		return []string{item.Parent.Key}
	},
	groupByEpic: func(item issueValues) []string {
		if item.Epic == nil {
			return nil
		}
		return []string{item.Epic.Key}
	},
}

// groupsOf returns the distinct groups of item for groupBy: one for a single-valued field, one
// per value for components and labels, groupNone when the field has no value.
func groupsOf(groupBy string, item issueValues) []string {
	groups := slices.DeleteFunc(groupExtractors[groupBy](item), func(group string) bool { return group == "" })
	if len(groups) == 0 {
		return []string{groupNone}
	}
	slices.Sort(groups)
	return slices.Compact(groups)
}

// countIssues returns the number of work items matching jql without reading any of them. A
// response with warnings is an error: the count would be wrong. Errors never contain the query.
func (c *client) countIssues(ctx context.Context, jql string) (int, error) {
	query := url.Values{}
	query.Set(queryJQL, jql)
	query.Set(queryMaxResults, "0")

	var page searchResponse
	if err := c.getJSON(ctx, searchPath, query, &page); err != nil {
		return 0, err
	}
	if len(page.WarningMessages) > 0 {
		return 0, fmt.Errorf("%w (%d warnings)", errSearchWarnings, len(page.WarningMessages))
	}
	return page.Total, nil
}

// firstIssue returns the first work item matching jql, which holds its order, with field, or
// nil when none matches. Errors never contain the query.
func (c *client) firstIssue(ctx context.Context, jql, field string) (json.RawMessage, error) {
	query := url.Values{}
	query.Set(queryJQL, jql)
	query.Set(queryMaxResults, "1")
	query.Set(queryFields, field)

	var page searchResponse
	if err := c.getJSON(ctx, searchPath, query, &page); err != nil {
		return nil, err
	}
	if len(page.WarningMessages) > 0 {
		return nil, fmt.Errorf("%w (%d warnings)", errSearchWarnings, len(page.WarningMessages))
	}
	if len(page.Issues) == 0 {
		return nil, nil
	}
	return page.Issues[0], nil
}

// isNumericID reports whether id is a number, as it must be to be written into a query.
func isNumericID(id flexibleID) bool {
	_, err := strconv.ParseUint(string(id), 10, 64)
	return err == nil
}
