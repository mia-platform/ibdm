// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	worklogTotalType = "worklogTotal"

	// extraCategories is the extra key of a worklogTotal mapping that maps the name of a
	// category to the JQL selecting its work items.
	extraCategories = "categories"

	issuePath   = "/issue/"
	worklogPath = "/worklog"

	monthValuesKey        = "month"
	timeZoneValuesKey     = "timeZone"
	freezeDateValuesKey   = "freezeDate"
	totalSecondsValuesKey = "totalSeconds"
	totalHoursValuesKey   = "totalHours"
	categoriesValuesKey   = "categories"
	secondsKey            = "seconds"
	hoursKey              = "hours"

	// monthLayout writes a month as YYYY-MM.
	monthLayout = "2006-01"
	// dateLayout writes a day as YYYY-MM-DD, the form JQL dates and the freeze date take.
	dateLayout = "2006-01-02"

	secondsPerHour = 3600
	// hoursDecimalsFactor rounds a number of hours to two decimals.
	hoursDecimalsFactor = 100
)

var (
	// errNoHoursTimeZone is wrapped in the error of a sync reading hours with no time zone to
	// cut the months in: none is configured and the server did not report its own.
	errNoHoursTimeZone = errors.New("the hours time zone is not configured and the server time zone is unknown")
	// errUnknownServerTimeZone is wrapped in the error of a sync reading hours when the time
	// zone the server reports is not a known IANA time zone and none is configured.
	errUnknownServerTimeZone = errors.New("the server time zone is not a known IANA time zone, the hours time zone must be configured")
	// errIncompleteWorklogs is returned when Jira reports more worklogs of a work item than it
	// returned: a total computed on part of them would be too low.
	errIncompleteWorklogs = errors.New("the worklog list is incomplete")
	// errWorklogWithoutStart is returned for a worklog without a start time, which cannot be
	// placed in a month.
	errWorklogWithoutStart = errors.New("a worklog has no start time")
	// errInvalidIssueID is returned for a work item whose id is not a number: the id is written
	// into a request path.
	errInvalidIssueID = errors.New("the id of a work item is not a number")
)

// hoursMonth is a calendar month in the hours time zone.
type hoursMonth struct {
	// start is the first instant of the month.
	start time.Time
	// end is the first instant of the next month.
	end time.Time
}

// newHoursMonth returns the month of year in location. A month out of range is normalised, so
// month 0 is December of the previous year.
func newHoursMonth(year int, month time.Month, location *time.Location) hoursMonth {
	return hoursMonth{
		start: time.Date(year, month, 1, 0, 0, 0, 0, location),
		end:   time.Date(year, month+1, 1, 0, 0, 0, 0, location),
	}
}

// label returns the month as YYYY-MM.
func (m hoursMonth) label() string {
	return m.start.Format(monthLayout)
}

// contains reports whether instant falls in the month, its first instant included and the
// first instant of the next month excluded.
func (m hoursMonth) contains(instant time.Time) bool {
	return !instant.Before(m.start) && instant.Before(m.end)
}

// freezeDate returns the day after which the month is no longer recomputed: day closeDay of
// the next month.
func (m hoursMonth) freezeDate(closeDay int) string {
	return time.Date(m.end.Year(), m.end.Month(), closeDay, 0, 0, 0, 0, m.end.Location()).Format(dateLayout)
}

// worklogDateFragment selects the work items with a worklog in the month. JQL compares dates in
// the time zone of the account, which may differ from the hours time zone, so the range is one
// day wider on both sides: the exact cut is made on the start time of every worklog.
func (m hoursMonth) worklogDateFragment() string {
	return `worklogDate >= "` + m.start.AddDate(0, 0, -1).Format(dateLayout) + `" AND worklogDate <= "` + m.end.Format(dateLayout) + `"`
}

// updatedFragment selects the work items with time spent updated since the start of the month.
// Jira's search finds only the most recent worklogs of a work item by worklogDate, so this
// selection catches the work items with a long worklog history, as any worklog added or
// changed updates its work item.
func (m hoursMonth) updatedFragment() string {
	return `timespent > 0 AND updated >= "` + m.start.AddDate(0, 0, -1).Format(dateLayout) + `"`
}

// hoursWindow is the set of months whose hours are still recomputed: the current month in the
// hours time zone, and the previous month up to its close day. The older months are frozen.
type hoursWindow struct {
	// months lists the open months, oldest first.
	months []hoursMonth
}

// newHoursWindow returns the window at now, with the months cut in location and the previous
// month open while the day of the month is at most closeDay.
func newHoursWindow(now time.Time, location *time.Location, closeDay int) hoursWindow {
	local := now.In(location)
	current := newHoursMonth(local.Year(), local.Month(), location)
	if local.Day() > closeDay {
		return hoursWindow{months: []hoursMonth{current}}
	}
	return hoursWindow{months: []hoursMonth{newHoursMonth(local.Year(), local.Month()-1, location), current}}
}

// monthOf returns the open month instant falls in, and false when it falls in none: a change
// to a frozen month, or to a future one, changes no emitted item.
func (w hoursWindow) monthOf(instant time.Time) (hoursMonth, bool) {
	for _, month := range w.months {
		if month.contains(instant) {
			return month, true
		}
	}
	return hoursMonth{}, false
}

// hoursLocation returns the time zone the months are cut in: the configured one, or else the
// one the server reported to the connection check.
func (s *Source) hoursLocation() (*time.Location, error) {
	name := s.hours.timeZone
	if name == "" {
		name = s.server.timeZone
	}
	if name == "" {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSettings, errNoHoursTimeZone)
	}

	location, err := time.LoadLocation(name)
	if err != nil {
		if s.hours.timeZone != "" {
			return nil, fmt.Errorf("%w: the hours time zone is not a known IANA time zone", ErrInvalidSettings)
		}
		return nil, fmt.Errorf("%w: %w", ErrInvalidSettings, errUnknownServerTimeZone)
	}
	return location, nil
}

// hoursWindowAt returns the window of the open months at now. It needs the time zone of the
// server when none is configured, so it runs after the connection check.
func (s *Source) hoursWindowAt(now time.Time) (hoursWindow, error) {
	location, err := s.hoursLocation()
	if err != nil {
		return hoursWindow{}, err
	}
	return newHoursWindow(now, location, s.hours.closeDay), nil
}

// hoursSpec is the resolved extra of a worklogTotal mapping. Mappings whose specs encode to the
// same JSON share one computation and one emission.
type hoursSpec struct {
	// Categories maps the name of a category to its query, with its placeholders resolved and
	// not restricted to a project yet.
	Categories map[string]string `json:"categories"`
}

// key returns the canonical form of spec: JSON writes the keys of a map sorted.
func (s hoursSpec) key() string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

// hoursGroup is one hours item computed for every project and open month, shared by the
// mappings whose specs are the same.
type hoursGroup struct {
	spec hoursSpec
	// mappings lists the names of the mappings of the group, sorted.
	mappings []string
	// targets is the Data.Mappings value of the items the group emits.
	targets []string
}

// resolveHoursSpec resolves the extra of a mapping of the worklogTotal data type, taking the
// categories of the configuration when it declares none. A category name has the form of a
// metric name, so that it is a plain key of the categories value. The errors name categories,
// never their queries.
func (s *Source) resolveHoursSpec(extra source.Extra) (hoursSpec, error) {
	if err := checkExtraKeys(worklogTotalType, extra); err != nil {
		return hoursSpec{}, err
	}

	categories := s.hours.categories
	if value, declared := extra[extraCategories]; declared {
		object, ok := value.(map[string]any)
		if !ok {
			return hoursSpec{}, fmt.Errorf("%w: %s must be an object mapping category names to queries", errInvalidExtraValue, extraCategories)
		}
		categories = make(map[string]string, len(object))
		for _, name := range slices.Sorted(maps.Keys(object)) {
			text, ok := object[name].(string)
			switch {
			case name == "":
				return hoursSpec{}, fmt.Errorf("%w: a category has an empty name", errInvalidExtraValue)
			case !metricNamePattern.MatchString(name):
				return hoursSpec{}, fmt.Errorf("%w: the name of category %s must start with a lowercase letter and hold only letters and digits", errInvalidExtraValue, name)
			case !ok || strings.TrimSpace(text) == "":
				return hoursSpec{}, fmt.Errorf("%w: category %s must have a non-empty query", errInvalidExtraValue, name)
			}
			categories[name] = text
		}
	}

	spec := hoursSpec{Categories: make(map[string]string, len(categories))}
	for _, name := range slices.Sorted(maps.Keys(categories)) {
		resolved, err := resolveQuery(categories[name], s.definitions)
		if err != nil {
			return hoursSpec{}, fmt.Errorf("category %s: %w", name, err)
		}
		spec.Categories[name] = resolved
	}
	return spec, nil
}

// prepareHours validates the mappings of the worklogTotal data type and groups those whose
// specs are the same. The query of every category is validated by Jira once per sync.
func (r *syncRun) prepareHours(ctx context.Context, extras source.MappingExtras) []hoursGroup {
	names := extras.Names()
	if len(names) == 0 {
		// A data type requested without mappings reads with the configuration alone.
		names = []string{""}
	}

	var keys []string
	pending := make(map[string]*hoursGroup)
	for _, name := range names {
		spec, err := r.source.resolveHoursSpec(extras[name])
		if err != nil {
			r.invalidMapping(worklogTotalType, name, err)
			continue
		}
		group, found := pending[spec.key()]
		if !found {
			group = &hoursGroup{spec: spec}
			pending[spec.key()] = group
			keys = append(keys, spec.key())
		}
		group.mappings = append(group.mappings, name)
	}

	groups := make([]hoursGroup, 0, len(keys))
	for _, key := range keys {
		group := pending[key]
		category, stopped, err := r.validateCategories(ctx, group.spec)
		if stopped {
			return nil
		}
		if err == nil {
			group.targets = extras.Target(group.mappings)
			groups = append(groups, *group)
			continue
		}
		for _, name := range group.mappings {
			r.invalidMapping(worklogTotalType, name, fmt.Errorf("category %s: %w", category, queryValidationError(err)))
		}
	}
	return groups
}

// validateCategories validates the query of every category of spec. It returns the name of the
// first category whose query fails with its error, or true when the sync must stop.
func (r *syncRun) validateCategories(ctx context.Context, spec hoursSpec) (string, bool, error) {
	for _, name := range slices.Sorted(maps.Keys(spec.Categories)) {
		stopped, err := r.validateQuery(ctx, worklogTotalType, spec.Categories[name])
		if stopped {
			return "", true, nil
		}
		if err != nil {
			return name, false, err
		}
	}
	return "", false, nil
}

// hoursOutcome is the result of one hours item: its values when every read succeeded, the error
// that withholds it otherwise.
type hoursOutcome struct {
	group *hoursGroup
	month hoursMonth
	// values holds the item when err is nil.
	values map[string]any
	// computedAt is the time the item was computed at, which is also the time of its emission.
	computedAt time.Time
	err        error
}

// projectHours computes the hours items of project for every month of months and every group,
// in order, and hands each outcome to handle. It is the one recompute of the hours of a project:
// the sync calls it with the open months for every live project, and so does a recompute
// triggered by a change in the project. An item is computed whole or withheld: a failing read
// hands its error to handle and withholds only the items that need that read. The reads are
// shared by the items of one call. It returns early when ctx is done.
func (s *Source) projectHours(ctx context.Context, project jiraProject, months []hoursMonth, groups []hoursGroup, handle func(hoursOutcome)) {
	if !isNumericID(project.ID) {
		for _, month := range months {
			for i := range groups {
				handle(hoursOutcome{group: &groups[i], month: month, err: errInvalidProjectID})
			}
		}
		return
	}

	calc := &hoursComputation{
		source:    s,
		projectID: string(project.ID),
		searches:  make(map[string]searchOutcome),
		worklogs:  make(map[string]worklogOutcome),
	}
	for _, month := range months {
		for i := range groups {
			if ctx.Err() != nil {
				return
			}
			handle(calc.item(ctx, project, month, &groups[i]))
		}
	}
}

// searchOutcome is the result of the selection of the work items of a month: their ids, sorted,
// or the error of a failing search.
type searchOutcome struct {
	ids []string
	err error
}

// worklogOutcome is the result of the read of the worklogs of a work item.
type worklogOutcome struct {
	worklogs []jiraWorklog
	err      error
}

// hoursComputation computes the hours items of one project, remembering every read so that
// the items sharing a selection or a work item read it once.
type hoursComputation struct {
	source    *Source
	projectID string
	// searches holds the outcome of every selection, by month and category query.
	searches map[string]searchOutcome
	// worklogs holds the outcome of the worklog read of every work item, by id: the read returns
	// the whole history of the work item, which serves every month.
	worklogs map[string]worklogOutcome
}

// item computes the hours item of group for project and month.
func (c *hoursComputation) item(ctx context.Context, project jiraProject, month hoursMonth, group *hoursGroup) hoursOutcome {
	now := timeSource()
	outcome := hoursOutcome{group: group, month: month, computedAt: now}

	total, err := c.total(ctx, month, "")
	if err != nil {
		outcome.err = err
		return outcome
	}

	categories := make(map[string]any, len(group.spec.Categories))
	for _, name := range slices.Sorted(maps.Keys(group.spec.Categories)) {
		seconds, err := c.total(ctx, month, group.spec.Categories[name])
		if err != nil {
			outcome.err = fmt.Errorf("category %s: %w", name, err)
			return outcome
		}
		categories[name] = map[string]any{secondsKey: seconds, hoursKey: hoursOf(seconds)}
	}

	outcome.values = map[string]any{
		projectValuesKey:      projectRef(project),
		monthValuesKey:        month.label(),
		timeZoneValuesKey:     month.start.Location().String(),
		freezeDateValuesKey:   month.freezeDate(c.source.hours.closeDay),
		computedAtValuesKey:   now.UTC().Format(time.RFC3339),
		totalSecondsValuesKey: total,
		totalHoursValuesKey:   hoursOf(total),
		categoriesValuesKey:   categories,
	}
	return outcome
}

// total returns the seconds logged in month on the work items of the project that category, a
// resolved query, selects; every work item with an empty category.
func (c *hoursComputation) total(ctx context.Context, month hoursMonth, category string) (int64, error) {
	ids, err := c.workItems(ctx, month, category)
	if err != nil {
		return 0, err
	}

	var total int64
	for _, id := range ids {
		worklogs, err := c.worklogsOf(ctx, id)
		if err != nil {
			return 0, fmt.Errorf("work item %s: %w", id, err)
		}
		for _, worklog := range worklogs {
			if month.contains(worklog.Started.Time) {
				total += worklog.TimeSpentSeconds
			}
		}
	}
	return total, nil
}

// workItems returns the ids of the work items of the project that may hold worklogs started in
// month, restricted to category when it is set: the union of the work items with a worklog in
// the month and of those whose time spent changed since the month started.
func (c *hoursComputation) workItems(ctx context.Context, month hoursMonth, category string) ([]string, error) {
	key := month.label() + "\x00" + category
	if outcome, done := c.searches[key]; done {
		return outcome.ids, outcome.err
	}

	var ids []string
	var err error
	for _, fragment := range []string{month.worklogDateFragment(), month.updatedFragment()} {
		query := projectQuery(c.projectID, fragment)
		if category != "" {
			query += " AND (" + category + ")"
		}
		if ids, err = c.collectIDs(ctx, query, ids); err != nil {
			break
		}
	}
	if err == nil {
		slices.SortFunc(ids, compareIDs)
		ids = slices.Compact(ids)
	} else {
		ids = nil
	}

	c.searches[key] = searchOutcome{ids: ids, err: err}
	return ids, err
}

// collectIDs appends to ids the ids of the work items query selects.
func (c *hoursComputation) collectIDs(ctx context.Context, query string, ids []string) ([]string, error) {
	err := c.source.client.searchIssues(ctx, query, nil, func(page []json.RawMessage) error {
		for _, raw := range page {
			var issue issueID
			if err := json.Unmarshal(raw, &issue); err != nil {
				return fmt.Errorf("failed to decode the id of a work item: %w", err)
			}
			if !isNumericID(flexibleID(issue.ID)) {
				return errInvalidIssueID
			}
			ids = append(ids, issue.ID)
		}
		return nil
	})
	return ids, err
}

// worklogsOf returns the worklogs of the work item with id, reading them once.
func (c *hoursComputation) worklogsOf(ctx context.Context, id string) ([]jiraWorklog, error) {
	if outcome, done := c.worklogs[id]; done {
		return outcome.worklogs, outcome.err
	}

	worklogs, err := c.source.client.listWorklogs(ctx, id)
	c.worklogs[id] = worklogOutcome{worklogs: worklogs, err: err}
	return worklogs, err
}

// listWorklogs reads every worklog of the work item with id. Data Center returns the whole
// history of a work item in one response; a response reporting more worklogs than it holds is
// an error rather than a total too low. Every worklog returned has a start time.
func (c *client) listWorklogs(ctx context.Context, id string) ([]jiraWorklog, error) {
	var page worklogPage
	if err := c.getJSON(ctx, issuePath+url.PathEscape(id)+worklogPath, nil, &page); err != nil {
		return nil, err
	}
	if page.Total > page.StartAt+len(page.Worklogs) || page.StartAt > 0 {
		return nil, fmt.Errorf("%w (%d of %d)", errIncompleteWorklogs, len(page.Worklogs), page.Total)
	}
	for _, worklog := range page.Worklogs {
		if worklog.Started == nil {
			return nil, errWorklogWithoutStart
		}
	}
	return page.Worklogs, nil
}

// compareIDs orders numeric ids by their value.
func compareIDs(a, b string) int {
	if diff := cmp.Compare(len(a), len(b)); diff != 0 {
		return diff
	}
	return strings.Compare(a, b)
}

// hoursOf converts seconds into hours rounded to two decimals.
func hoursOf(seconds int64) float64 {
	return math.Round(float64(seconds)/secondsPerHour*hoursDecimalsFactor) / hoursDecimalsFactor
}

// syncHours computes and emits the hours items of project for the open months of the sync and
// the groups of reads. A withheld item is logged and collected, and the next item is computed.
func (r *syncRun) syncHours(ctx context.Context, project jiraProject, groups []hoursGroup) {
	r.source.projectHours(ctx, project, r.hoursWindow.months, groups, func(outcome hoursOutcome) {
		group := outcome.group
		if outcome.err != nil {
			r.withholdHours(ctx, project.Key, outcome)
			return
		}
		if err := r.emitAt(ctx, worklogTotalType, outcome.values, group.targets, outcome.computedAt); err != nil {
			r.fail(ctx, project.Key, worklogTotalType, group.mappings, err)
		}
	})
}

// withholdHours logs and collects an hours item that is not emitted because a read failed: the
// item keeps its previous value in the Catalog.
func (r *syncRun) withholdHours(ctx context.Context, key string, outcome hoursOutcome) {
	month := outcome.month.label()
	err := fmt.Errorf("month %s: %w", month, outcome.err)
	if !r.failWith(ctx, "an hours item cannot be computed, it is withheld", key, worklogTotalType, outcome.group.mappings, err, "month", month) {
		return
	}

	r.mu.Lock()
	r.withheld++
	r.mu.Unlock()
}
