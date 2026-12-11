// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

const (
	// testTimeZone is the time zone the fixture server reports.
	testTimeZone = "Europe/Rome"
	// testWideCloseDay keeps December 2025 open on testFixedTime, the 15th of January 2026.
	testWideCloseDay = 20
)

// testLocation returns the location of name, failing the test when it is unknown.
func testLocation(t *testing.T, name string) *time.Location {
	t.Helper()

	location, err := time.LoadLocation(name)
	require.NoError(t, err)
	return location
}

// testMonth returns the month of year in the fixture time zone.
func testMonth(t *testing.T, year int, month time.Month) hoursMonth {
	t.Helper()

	return newHoursMonth(year, month, testLocation(t, testTimeZone))
}

// withHours enables hours with closeDay and categories.
func withHours(closeDay int, categories map[string]string) func(*settings) {
	return func(s *settings) {
		s.hours.enabled = true
		s.hours.closeDay = closeDay
		if categories != nil {
			s.hours.categories = categories
		}
	}
}

// testWorklog is a worklog of a fixture: when it started and how long it lasted.
type testWorklog struct {
	started string
	seconds int
}

// worklogsBody returns the worklogs of a work item as Jira returns them, with an author, a
// comment and an id, which the source drops.
func worklogsBody(worklogs ...testWorklog) string {
	entries := make([]string, 0, len(worklogs))
	for i, worklog := range worklogs {
		entries = append(entries, fmt.Sprintf(`{"author":{"name":"my-user","displayName":"My User"},"comment":"my comment",
			"started":%q,"timeSpent":"1h","timeSpentSeconds":%d,"id":"%d","issueId":"10001"}`, worklog.started, worklog.seconds, 10600+i))
	}
	return fmt.Sprintf(`{"startAt":0,"maxResults":%d,"total":%d,"worklogs":[%s]}`, len(worklogs), len(worklogs), strings.Join(entries, ","))
}

// worklogRoute returns the route of the worklogs of the work item with id.
func worklogRoute(id int, worklogs ...testWorklog) map[string][]fakeResponse {
	return map[string][]fakeResponse{worklogRouteKey(id): {{body: worklogsBody(worklogs...)}}}
}

// worklogRouteKey returns the key of the route of the worklogs of the work item with id.
func worklogRouteKey(id int) string {
	return getRoute(fmt.Sprintf("/issue/%d/worklog", id), nil)
}

// hoursQuery returns the selection of the work items of the project with projectID by
// fragment, restricted to category when it is set.
func hoursQuery(projectID, fragment, category string) string {
	query := projectQuery(projectID, fragment)
	if category != "" {
		query += " AND (" + category + ")"
	}
	return query
}

// idListing returns the routes of the listing of query, asking for ids only, holding ids over
// pages of testPageSize.
func idListing(query string, ids ...int) map[string][]fakeResponse {
	routes := make(map[string][]fakeResponse)
	jql := listingJQL(query, "")
	for startAt := 0; startAt < len(ids) || startAt == 0; startAt += testPageSize {
		page := ids[startAt:min(startAt+testPageSize, len(ids))]
		routes[getRoute(searchPath, searchQuery(jql, startAt, idField))] = []fakeResponse{{body: searchBody(startAt, len(ids), 0, page...)}}
	}
	return routes
}

// monthSelections returns the routes of the two selections of the work items of month in the
// project with projectID, restricted to category: byDate holds the ids found by worklog date,
// byUpdate those found by update.
func monthSelections(projectID string, month hoursMonth, category string, byDate, byUpdate []int) map[string][]fakeResponse {
	routes := idListing(hoursQuery(projectID, month.worklogDateFragment(), category), byDate...)
	maps.Copy(routes, idListing(hoursQuery(projectID, month.updatedFragment(), category), byUpdate...))
	return routes
}

// hoursRoutes returns syncRoutes with every route of overrides added.
func hoursRoutes(overrides ...map[string][]fakeResponse) map[string][]fakeResponse {
	return signalsRoutes(overrides...)
}

// worklogRequests counts the worklog reads among the recorded requests, by path.
func worklogRequests(fake *fakeJira) map[string]int {
	counts := make(map[string]int)
	for _, path := range fake.paths() {
		if strings.HasSuffix(path, worklogPath) {
			counts[path]++
		}
	}
	return counts
}

// hoursMapping requests the worklogTotal data type for the mappings of extras.
func hoursMapping(extras source.MappingExtras) map[string]source.MappingExtras {
	return map[string]source.MappingExtras{worklogTotalType: extras}
}

func TestHoursDisabledReadNoWorklog(t *testing.T) {
	t.Parallel()

	t.Run("alone", func(t *testing.T) {
		t.Parallel()

		result := runSync(t, hoursRoutes(), hoursMapping(source.MappingExtras{"worklogtotals": {}}))

		require.NoError(t, result.err)
		assert.Empty(t, result.data)
		assert.Empty(t, result.fake.recorded(), "nothing is requested, not even the connection check")
		disabled := entriesWithMessage(t, result.logs, "hours are disabled, the worklogTotal data type is not read")
		require.Len(t, disabled, 1)
		assert.Equal(t, "info", disabled[0]["@level"])
	})

	t.Run("with other data types", func(t *testing.T) {
		t.Parallel()

		typesToSync := hoursMapping(source.MappingExtras{"worklogtotals": {"categories": map[string]any{"training": "labels = training"}}})
		typesToSync[projectType] = source.MappingExtras{}
		result := runSync(t, hoursRoutes(), typesToSync, withHours(defaultHoursCloseDay, nil), func(s *settings) { s.hours.enabled = false })

		require.NoError(t, result.err)
		assert.Equal(t, map[string]int{projectType: 2}, countByType(result.data))
		assert.Equal(t, []string{fieldRequest, otherProjectRequest, projectRequest, serverInfoRequest}, sortedPaths(result.fake), "neither a search nor a worklog is read")
		summary := entriesWithMessage(t, result.logs, "sync completed")
		require.Len(t, summary, 1)
		assert.InDelta(t, 0, summary[0]["worklogTotals"], 0)
		assert.InDelta(t, 0, summary[0]["invalidMappings"], 0)
	})
}

// sortedPaths returns the paths of the recorded requests, sorted.
func sortedPaths(fake *fakeJira) []string {
	paths := fake.paths()
	slices.Sort(paths)
	return paths
}

func TestHoursWindow(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		now      time.Time
		zone     string
		closeDay int
		months   []string
		freezes  []string
	}{
		"before the close day": {
			now: time.Date(2026, time.March, 4, 12, 0, 0, 0, time.UTC), zone: "UTC", closeDay: 5,
			months: []string{"2026-02", "2026-03"}, freezes: []string{"2026-03-05", "2026-04-05"},
		},
		"last instant of the close day": {
			now: time.Date(2026, time.March, 5, 23, 59, 59, 0, time.UTC), zone: "UTC", closeDay: 5,
			months: []string{"2026-02", "2026-03"}, freezes: []string{"2026-03-05", "2026-04-05"},
		},
		"first instant after the close day": {
			now: time.Date(2026, time.March, 6, 0, 0, 0, 0, time.UTC), zone: "UTC", closeDay: 5,
			months: []string{"2026-03"}, freezes: []string{"2026-04-05"},
		},
		"close day 1 on the first": {
			now: time.Date(2026, time.March, 1, 8, 0, 0, 0, time.UTC), zone: "UTC", closeDay: 1,
			months: []string{"2026-02", "2026-03"}, freezes: []string{"2026-03-01", "2026-04-01"},
		},
		"close day 1 on the second": {
			now: time.Date(2026, time.March, 2, 8, 0, 0, 0, time.UTC), zone: "UTC", closeDay: 1,
			months: []string{"2026-03"}, freezes: []string{"2026-04-01"},
		},
		"close day 28 at the end of february": {
			now: time.Date(2026, time.February, 28, 8, 0, 0, 0, time.UTC), zone: "UTC", closeDay: 28,
			months: []string{"2026-01", "2026-02"}, freezes: []string{"2026-02-28", "2026-03-28"},
		},
		"first day of the year": {
			now: time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), zone: "UTC", closeDay: 5,
			months: []string{"2025-12", "2026-01"}, freezes: []string{"2026-01-05", "2026-02-05"},
		},
		"zone ahead of UTC already in the next month": {
			now: time.Date(2026, time.February, 28, 20, 0, 0, 0, time.UTC), zone: "Asia/Tokyo", closeDay: 5,
			months: []string{"2026-02", "2026-03"}, freezes: []string{"2026-03-05", "2026-04-05"},
		},
		"zone behind UTC still on the close day": {
			now: time.Date(2026, time.March, 6, 3, 0, 0, 0, time.UTC), zone: "America/New_York", closeDay: 5,
			months: []string{"2026-02", "2026-03"}, freezes: []string{"2026-03-05", "2026-04-05"},
		},
		"zone behind UTC still in the previous year": {
			now: time.Date(2026, time.January, 1, 3, 0, 0, 0, time.UTC), zone: "America/New_York", closeDay: 5,
			months: []string{"2025-12"}, freezes: []string{"2026-01-05"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			window := newHoursWindow(tc.now, testLocation(t, tc.zone), tc.closeDay)
			months := make([]string, 0, len(window.months))
			freezes := make([]string, 0, len(window.months))
			for _, month := range window.months {
				months = append(months, month.label())
				freezes = append(freezes, month.freezeDate(tc.closeDay))
				assert.Equal(t, tc.zone, month.start.Location().String())
			}
			assert.Equal(t, tc.months, months)
			assert.Equal(t, tc.freezes, freezes)
		})
	}
}

func TestHoursMonthBoundsFollowTheTimeZone(t *testing.T) {
	t.Parallel()

	rome := testLocation(t, testTimeZone)

	march := newHoursMonth(2026, time.March, rome)
	assert.Equal(t, time.Date(2026, time.February, 28, 23, 0, 0, 0, time.UTC), march.start.UTC(), "march starts in standard time")
	assert.Equal(t, time.Date(2026, time.March, 31, 22, 0, 0, 0, time.UTC), march.end.UTC(), "april starts in daylight saving time")
	assert.True(t, march.contains(time.Date(2026, time.March, 31, 21, 59, 59, 0, time.UTC)))
	assert.False(t, march.contains(time.Date(2026, time.March, 31, 22, 0, 0, 0, time.UTC)))
	assert.True(t, march.contains(march.start))
	assert.False(t, march.contains(march.start.Add(-time.Nanosecond)))

	october := newHoursMonth(2026, time.October, rome)
	assert.Equal(t, time.Date(2026, time.September, 30, 22, 0, 0, 0, time.UTC), october.start.UTC())
	assert.Equal(t, time.Date(2026, time.October, 31, 23, 0, 0, 0, time.UTC), october.end.UTC(), "november starts in standard time")

	assert.Equal(t, `worklogDate >= "2026-02-28" AND worklogDate <= "2026-04-01"`, march.worklogDateFragment())
	assert.Equal(t, `timespent > 0 AND updated >= "2026-02-28"`, march.updatedFragment())

	window := newHoursWindow(time.Date(2026, time.April, 3, 12, 0, 0, 0, time.UTC), rome, 5)
	month, open := window.monthOf(time.Date(2026, time.March, 31, 23, 30, 0, 0, rome))
	require.True(t, open)
	assert.Equal(t, "2026-03", month.label())
	_, open = window.monthOf(time.Date(2026, time.February, 28, 23, 59, 0, 0, rome))
	assert.False(t, open, "a frozen month is not open")
	_, open = window.monthOf(time.Date(2026, time.May, 1, 0, 0, 0, 0, rome))
	assert.False(t, open, "a future month is not open")
}

// testHoursRoutes returns the routes of a sync of the hours of PROJ in December 2025 and
// January 2026: work item 10001 is found by worklog date in both months, 10002 only by update,
// 10003 only in December.
func testHoursRoutes(t *testing.T) map[string][]fakeResponse {
	t.Helper()

	december := testMonth(t, 2025, time.December)
	january := testMonth(t, 2026, time.January)
	return hoursRoutes(
		monthSelections(testProjectID, december, "", []int{10001, 10003}, []int{10001, 10002}),
		monthSelections(testProjectID, january, "", []int{10001}, []int{10002}),
		worklogRoute(10001,
			testWorklog{started: "2025-10-10T10:00:00.000+0200", seconds: 7200},
			testWorklog{started: "2025-12-31T23:59:59.000+0100", seconds: 600},
			testWorklog{started: "2026-01-01T00:00:00.000+0100", seconds: 3600},
			testWorklog{started: "2025-12-31T23:30:00.000+0000", seconds: 1800},
			testWorklog{started: "2026-02-01T00:00:00.000+0100", seconds: 4000},
		),
		worklogRoute(10002,
			testWorklog{started: "2026-01-20T09:00:00.000+0100", seconds: 5400},
			testWorklog{started: "2026-01-21T09:00:00.000+0100", seconds: 100},
		),
		worklogRoute(10003, testWorklog{started: "2025-12-15T09:00:00.000+0100", seconds: 900}),
	)
}

func TestHoursSyncTotalsTheOpenMonths(t *testing.T) {
	t.Parallel()

	result := runSync(t, testHoursRoutes(t), hoursMapping(source.MappingExtras{"worklogtotals": {}}),
		withProjects(testProjectKey), withHours(testWideCloseDay, nil))
	require.NoError(t, result.err)

	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 2)
	site := result.src.site.values()
	project := map[string]any{"id": testProjectID, "key": testProjectKey}

	december := items[0]
	assert.Equal(t, map[string]any{
		"site":         site,
		"project":      project,
		"month":        "2025-12",
		"timeZone":     testTimeZone,
		"freezeDate":   "2026-01-20",
		"computedAt":   testFixedTime.Format(time.RFC3339),
		"totalSeconds": int64(1500),
		"totalHours":   0.42,
		"categories":   map[string]any{},
	}, december.Values, "worklogs of other months are left out")
	assert.Equal(t, testFixedTime, december.Time)
	assert.Equal(t, source.DataOperationUpsert, december.Operation)
	assert.Nil(t, december.Mappings)

	january := items[1]
	assert.Equal(t, "2026-01", valueAt(t, january, "month"))
	assert.Equal(t, "2026-02-20", valueAt(t, january, "freezeDate"))
	assert.Equal(t, int64(10900), valueAt(t, january, "totalSeconds"),
		"a worklog at midnight of the first day is counted, one at midnight of the next month is not, and a work item found only by update is counted")
	assert.InDelta(t, 3.03, valueAt(t, january, "totalHours"), 0)

	assert.Equal(t, map[string]int{
		testAPIRoot + "/issue/10001/worklog": 1,
		testAPIRoot + "/issue/10002/worklog": 1,
		testAPIRoot + "/issue/10003/worklog": 1,
	}, worklogRequests(result.fake), "every work item is read once for every month")

	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 2, summary[0]["worklogTotals"], 0)
	assert.InDelta(t, 0, summary[0]["withheld"], 0)
}

func TestHoursCategories(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	const training = "labels = training"
	const billable = "labels = billable"
	routes := hoursRoutes(
		validationRoutes(training, billable, "(issuetype = Bug)"),
		monthSelections(testProjectID, january, "", []int{10001, 10002}, []int{10003}),
		monthSelections(testProjectID, january, training, []int{10001}, []int{10002}),
		monthSelections(testProjectID, january, billable, []int{10002}, []int{10003}),
		monthSelections(testProjectID, january, "(issuetype = Bug)", nil, nil),
		worklogRoute(10001, testWorklog{started: "2026-01-10T09:00:00.000+0100", seconds: 3600}),
		worklogRoute(10002, testWorklog{started: "2026-01-11T09:00:00.000+0100", seconds: 1800}),
		worklogRoute(10003, testWorklog{started: "2026-01-12T09:00:00.000+0100", seconds: 900}),
	)

	typesToSync := hoursMapping(source.MappingExtras{
		"configured": {},
		"bugs":       {"categories": map[string]any{"bugs": "${bug}"}},
	})
	result := runSync(t, routes, typesToSync, withProjects(testProjectKey),
		withHours(defaultHoursCloseDay, map[string]string{"training": training, "billable": billable}))
	require.NoError(t, result.err)

	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 2)

	bugs := items[0]
	assert.Equal(t, []string{"bugs"}, bugs.Mappings)
	assert.Equal(t, int64(6300), valueAt(t, bugs, "totalSeconds"))
	assert.Equal(t, map[string]any{"bugs": map[string]any{"seconds": int64(0), "hours": 0.0}}, valueAt(t, bugs, "categories"),
		"placeholders are resolved in the category queries")

	configured := items[1]
	assert.Equal(t, []string{"configured"}, configured.Mappings)
	assert.Equal(t, int64(6300), valueAt(t, configured, "totalSeconds"))
	assert.Equal(t, map[string]any{
		"billable": map[string]any{"seconds": int64(2700), "hours": 0.75},
		"training": map[string]any{"seconds": int64(5400), "hours": 1.5},
	}, valueAt(t, configured, "categories"), "overlapping categories both count the work item they share")

	assert.Equal(t, map[string]int{
		testAPIRoot + "/issue/10001/worklog": 1,
		testAPIRoot + "/issue/10002/worklog": 1,
		testAPIRoot + "/issue/10003/worklog": 1,
	}, worklogRequests(result.fake), "the items share the worklog reads")
}

func TestHoursFailingWorklogWithholdsOnlyItsItem(t *testing.T) {
	t.Parallel()

	december := testMonth(t, 2025, time.December)
	january := testMonth(t, 2026, time.January)
	routes := withRoutes(testHoursRoutes(t), map[string][]fakeResponse{worklogRouteKey(10003): {failingResponse}})
	maps.Copy(routes, monthSelections(testOtherProjectID, december, "", []int{10010}, nil))
	maps.Copy(routes, monthSelections(testOtherProjectID, january, "", []int{10010}, nil))
	maps.Copy(routes, worklogRoute(10010, testWorklog{started: "2026-01-02T09:00:00.000+0100", seconds: 60}))

	result := runSync(t, routes, hoursMapping(source.MappingExtras{"worklogtotals": {}}), withHours(testWideCloseDay, nil))

	require.ErrorIs(t, result.err, ErrJiraSource)
	assert.EqualError(t, result.err,
		"jira source: project PROJ: worklogTotal: month 2025-12: work item 10003: jira API returned status 500 for /issue/10003/worklog: Internal server error")

	items := byType(result.data, worklogTotalType)
	emitted := make([]string, 0, len(items))
	for _, item := range items {
		emitted = append(emitted, valueAt(t, item, "project.key").(string)+" "+valueAt(t, item, "month").(string))
	}
	slices.Sort(emitted)
	assert.Equal(t, []string{"OPS 2025-12", "OPS 2026-01", "PROJ 2026-01"}, emitted)

	withheld := entriesWithMessage(t, result.logs, "an hours item cannot be computed, it is withheld")
	require.Len(t, withheld, 1)
	assert.Equal(t, "error", withheld[0]["@level"])
	assert.Equal(t, testProjectKey, withheld[0]["project"])
	assert.Equal(t, worklogTotalType, withheld[0]["type"])
	assert.Equal(t, "worklogtotals", withheld[0]["mapping"])
	assert.Equal(t, "2025-12", withheld[0]["month"])

	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 3, summary[0]["worklogTotals"], 0)
	assert.InDelta(t, 1, summary[0]["withheld"], 0)
	assert.InDelta(t, 1, summary[0]["failedParts"], 0)
}

func TestHoursWithholdOnFailures(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	byDate := hoursQuery(testProjectID, january.worklogDateFragment(), "")
	byUpdate := hoursQuery(testProjectID, january.updatedFragment(), "")
	byDateRoute := getRoute(searchPath, searchQuery(listingJQL(byDate, ""), 0, idField))
	byUpdateRoute := getRoute(searchPath, searchQuery(listingJQL(byUpdate, ""), 0, idField))

	testCases := map[string]struct {
		routes        map[string][]fakeResponse
		expectedError string
	}{
		"a selection by date failing": {
			routes:        map[string][]fakeResponse{byDateRoute: {failingResponse}},
			expectedError: "jira API returned status 500 for /search",
		},
		"a selection by update with warnings": {
			routes:        map[string][]fakeResponse{byUpdateRoute: {{body: `{"total":1,"issues":[],"warningMessages":["The value 'x' does not exist."]}`}}},
			expectedError: "jira search returned warnings (1 warnings)",
		},
		"a selection holding a non-numeric id": {
			routes:        map[string][]fakeResponse{byUpdateRoute: {{body: `{"startAt":0,"maxResults":2,"total":2,"issues":[{"id":"x1"},{"id":"10002"}]}`}}},
			expectedError: "the id of a work item is not a number",
		},
		"a selection holding an id that cannot be decoded": {
			routes:        map[string][]fakeResponse{byUpdateRoute: {{body: `{"startAt":0,"maxResults":2,"total":2,"issues":[{"id":10003},{"id":"10002"}]}`}}},
			expectedError: "failed to decode the id of a work item",
		},
		"an incomplete worklog list": {
			routes:        map[string][]fakeResponse{worklogRouteKey(10001): {{body: `{"startAt":0,"maxResults":1,"total":2,"worklogs":[{"started":"2026-01-02T09:00:00.000+0100","timeSpentSeconds":60}]}`}}},
			expectedError: "work item 10001: the worklog list is incomplete (1 of 2)",
		},
		"a worklog without a start time": {
			routes:        map[string][]fakeResponse{worklogRouteKey(10001): {{body: `{"startAt":0,"maxResults":1,"total":1,"worklogs":[{"timeSpentSeconds":60}]}`}}},
			expectedError: "work item 10001: a worklog has no start time",
		},
		"a worklog with a malformed start time": {
			routes:        map[string][]fakeResponse{worklogRouteKey(10001): {{body: `{"startAt":0,"maxResults":1,"total":1,"worklogs":[{"started":"not a date","timeSpentSeconds":60}]}`}}},
			expectedError: "work item 10001: failed to decode the response of /issue/10001/worklog",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			routes := hoursRoutes(
				monthSelections(testProjectID, january, "", []int{10001}, []int{10002}),
				worklogRoute(10001, testWorklog{started: "2026-01-02T09:00:00.000+0100", seconds: 60}),
				worklogRoute(10002),
				tc.routes,
			)
			result := runSync(t, routes, hoursMapping(source.MappingExtras{"worklogtotals": {}}), withProjects(testProjectKey), withHours(defaultHoursCloseDay, nil))

			require.ErrorIs(t, result.err, ErrJiraSource)
			assert.ErrorContains(t, result.err, "project PROJ: worklogTotal: month 2026-01: "+tc.expectedError)
			assert.Empty(t, byType(result.data, worklogTotalType))
			assert.NotContains(t, result.logs, "not a date")

			summary := entriesWithMessage(t, result.logs, "sync completed")
			require.Len(t, summary, 1)
			assert.InDelta(t, 1, summary[0]["withheld"], 0)
		})
	}
}

func TestDecodedWorklogsHoldOnlyTheirStartAndDuration(t *testing.T) {
	t.Parallel()

	worklogType := reflect.TypeFor[jiraWorklog]()
	fields := make([]string, 0, worklogType.NumField())
	for field := range worklogType.Fields() {
		fields = append(fields, field.Name)
	}
	assert.Equal(t, []string{"Started", "TimeSpentSeconds"}, fields)

	fake := newFakeJira(worklogRoute(10001, testWorklog{started: "2026-01-02T09:00:00.000+0100", seconds: 60}))
	src, _ := newTestSource(t, fake)
	worklogs, err := src.client.listWorklogs(t.Context(), "10001")
	require.NoError(t, err)

	encoded, err := json.Marshal(worklogs)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"started":"2026-01-02T08:00:00Z","timeSpentSeconds":60}]`, string(encoded))
	assert.NotContains(t, string(encoded), "my-user")
	assert.NotContains(t, string(encoded), "my comment")
	assert.NotContains(t, string(encoded), "10600")
}

func TestHoursNeedATimeZone(t *testing.T) {
	t.Parallel()

	blocked := fakeResponse{status: http.StatusForbidden}
	january := testMonth(t, 2026, time.January)
	utcJanuary := newHoursMonth(2026, time.January, time.UTC)

	testCases := map[string]struct {
		serverInfo    fakeResponse
		timeZone      string
		expectedError error
		expectedZone  string
		month         hoursMonth
	}{
		"server information not reachable and no time zone configured": {
			serverInfo:    blocked,
			expectedError: errNoHoursTimeZone,
		},
		"server time zone unknown and no time zone configured": {
			serverInfo:    fakeResponse{body: strings.Replace(dataCenterServerInfo, testTimeZone, "Mars/Olympus", 1)},
			expectedError: errUnknownServerTimeZone,
		},
		"server information not reachable and a time zone configured": {
			serverInfo:   blocked,
			timeZone:     "UTC",
			expectedZone: "UTC",
			month:        utcJanuary,
		},
		"the configured time zone wins over the server time zone": {
			serverInfo:   fakeResponse{body: dataCenterServerInfo},
			timeZone:     "UTC",
			expectedZone: "UTC",
			month:        utcJanuary,
		},
		"the server time zone by default": {
			serverInfo:   fakeResponse{body: dataCenterServerInfo},
			expectedZone: testTimeZone,
			month:        january,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			routes := hoursRoutes(map[string][]fakeResponse{getRoute(serverInfoPath, nil): {tc.serverInfo}})
			if tc.expectedError == nil {
				maps.Copy(routes, monthSelections(testProjectID, tc.month, "", nil, nil))
			}
			result := runSync(t, routes, hoursMapping(source.MappingExtras{"worklogtotals": {}}), withProjects(testProjectKey),
				withHours(defaultHoursCloseDay, nil), func(s *settings) { s.hours.timeZone = tc.timeZone })

			if tc.expectedError != nil {
				require.ErrorIs(t, result.err, ErrJiraSource)
				require.ErrorIs(t, result.err, ErrInvalidSettings)
				require.ErrorIs(t, result.err, tc.expectedError)
				assert.NotContains(t, result.err.Error(), "Mars")
				assert.Equal(t, []string{serverInfoRequest, fieldRequest}, result.fake.paths(), "nothing is read without a time zone")
				return
			}

			require.NoError(t, result.err)
			items := byType(result.data, worklogTotalType)
			require.Len(t, items, 1)
			assert.Equal(t, tc.expectedZone, valueAt(t, items[0], "timeZone"))
			assert.Equal(t, int64(0), valueAt(t, items[0], "totalSeconds"))
		})
	}
}

func TestHoursSettings(t *testing.T) {
	t.Parallel()

	s := newSettings("https://jira.example.com", newCredential(testToken), testProjectKey)
	assert.Equal(t, hoursSettings{closeDay: defaultHoursCloseDay, categories: map[string]string{}}, s.hours)

	s.hours.closeDay = 0
	s.hours.timeZone = "my-zone"
	require.NoError(t, s.validate(), "the hours settings are not checked while hours are disabled")

	invalid := map[string]func(*hoursSettings){
		"close day 0":                 func(h *hoursSettings) { h.closeDay = 0 },
		"close day 29":                func(h *hoursSettings) { h.closeDay = 29 },
		"unknown time zone":           func(h *hoursSettings) { h.timeZone = "my-zone" },
		"category with an empty name": func(h *hoursSettings) { h.categories = map[string]string{"": "labels = x"} },
		"category name with a dash":   func(h *hoursSettings) { h.categories = map[string]string{"on-call": "labels = x"} },
		"category name capitalised":   func(h *hoursSettings) { h.categories = map[string]string{"Training": "labels = x"} },
		"category with an empty jql":  func(h *hoursSettings) { h.categories = map[string]string{"training": " "} },
	}
	for name, change := range invalid {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newSettings("https://jira.example.com", newCredential(testToken), testProjectKey)
			s.hours.enabled = true
			change(&s.hours)
			src, err := newSource(s)
			require.ErrorIs(t, err, ErrInvalidSettings)
			assert.Nil(t, src)
			assert.NotContains(t, err.Error(), "my-zone")
			assert.NotContains(t, err.Error(), "labels")
		})
	}

	for _, name := range []string{"on-call", "Training"} {
		s := newSettings("https://jira.example.com", newCredential(testToken), testProjectKey)
		s.hours = hoursSettings{enabled: true, closeDay: defaultHoursCloseDay, categories: map[string]string{name: "labels = x"}}
		assert.ErrorContains(t, s.validate(), "the name of hours category "+name+" must start with a lowercase letter", "the error names the category")
	}

	s = newSettings("https://jira.example.com", newCredential(testToken), testProjectKey)
	s.hours = hoursSettings{enabled: true, timeZone: "UTC", closeDay: 28, categories: map[string]string{"training": "labels = training"}}
	src, err := newSource(s)
	require.NoError(t, err)
	assert.Equal(t, s.hours, src.hours)
	s.hours.categories["training"] = "labels = other"
	assert.Equal(t, "labels = training", src.hours.categories["training"], "the categories are copied, never shared")
}

func TestHoursSkipInvalidMappings(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	const invalidJQL = "labels = my-invalid"
	routes := hoursRoutes(
		validationRoutes("labels = training"),
		map[string][]fakeResponse{getRoute(searchPath, validationQuery(invalidJQL)): {{status: http.StatusBadRequest, body: testInvalidQueryBody}}},
		monthSelections(testProjectID, january, "", nil, nil),
		monthSelections(testProjectID, january, "labels = training", nil, nil),
	)

	typesToSync := hoursMapping(source.MappingExtras{
		"valid":               {"categories": map[string]any{"training": "labels = training"}},
		"unknown-key":         {"metrics": []any{}},
		"not-an-object":       {"categories": "labels = training"},
		"empty-query":         {"categories": map[string]any{"training": " "}},
		"not-a-string":        {"categories": map[string]any{"training": 3}},
		"empty-name":          {"categories": map[string]any{"": "labels = training"}},
		"name-with-dash":      {"categories": map[string]any{"on-call": "labels = training"}},
		"name-capitalised":    {"categories": map[string]any{"Training": "labels = training"}},
		"undefined":           {"categories": map[string]any{"training": "${missing}"}},
		"order-by":            {"categories": map[string]any{"training": "labels = training ORDER BY key"}},
		"invalid-by-jira":     {"categories": map[string]any{"invalid": invalidJQL}},
		"invalid-by-jira-too": {"categories": map[string]any{"invalid": invalidJQL}},
	})
	result := runSync(t, routes, typesToSync, withProjects(testProjectKey), withHours(defaultHoursCloseDay, nil))

	require.ErrorIs(t, result.err, ErrJiraSource)
	for _, expected := range []string{
		"mapping unknown-key: unknown extra key: metrics",
		"mapping not-an-object: invalid extra value: categories must be an object",
		"mapping empty-query: invalid extra value: category training must have a non-empty query",
		"mapping not-a-string: invalid extra value: category training must have a non-empty query",
		"mapping empty-name: invalid extra value: a category has an empty name",
		"mapping name-with-dash: invalid extra value: the name of category on-call must start with a lowercase letter",
		"mapping name-capitalised: invalid extra value: the name of category Training must start with a lowercase letter",
		"mapping undefined: category training: undefined placeholder: missing",
		"mapping order-by: category training: the query must not hold an ORDER BY clause",
		"mapping invalid-by-jira: category invalid: the query is invalid",
		"mapping invalid-by-jira-too: category invalid: the query is invalid",
	} {
		assert.ErrorContains(t, result.err, expected)
	}
	assert.NotContains(t, result.err.Error(), "my-invalid")
	assert.NotContains(t, result.logs, "my-invalid")

	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 1)
	assert.Equal(t, []string{"valid"}, items[0].Mappings)

	validations := 0
	for _, request := range result.fake.recorded() {
		if request.query.Get("jql") == invalidJQL {
			validations++
		}
	}
	assert.Equal(t, 1, validations, "a query is validated once")

	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 11, summary[0]["invalidMappings"], 0)
}

func TestHoursShareTheComputationOfIdenticalExtras(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	const training = "labels = training"
	routes := hoursRoutes(
		validationRoutes(training),
		monthSelections(testProjectID, january, "", []int{10001}, nil),
		monthSelections(testProjectID, january, training, []int{10001}, nil),
		worklogRoute(10001, testWorklog{started: "2026-01-02T09:00:00.000+0100", seconds: 60}),
	)

	typesToSync := hoursMapping(source.MappingExtras{
		"configured": {},
		"restated":   {"categories": map[string]any{"training": training}},
		"other":      {"categories": map[string]any{}},
	})
	result := runSync(t, routes, typesToSync, withProjects(testProjectKey), withHours(defaultHoursCloseDay, map[string]string{"training": training}))
	require.NoError(t, result.err)

	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 2)
	assert.Equal(t, []string{"configured", "restated"}, items[0].Mappings)
	assert.Equal(t, []string{"other"}, items[1].Mappings)
	assert.Equal(t, map[string]any{}, valueAt(t, items[1], "categories"))

	searches := issueSearches(result.fake)
	assert.Len(t, searches, 4, "every selection runs once")
	assert.Equal(t, map[string]int{testAPIRoot + "/issue/10001/worklog": 1}, worklogRequests(result.fake))
}

func TestHoursStopWhenRateLimited(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	routes := hoursRoutes(
		monthSelections(testProjectID, january, "", []int{10001}, nil),
		map[string][]fakeResponse{worklogRouteKey(10001): {rateLimitedResponse}},
	)
	result := runSync(t, routes, hoursMapping(source.MappingExtras{"worklogtotals": {}}), withProjects(testProjectKey), withHours(defaultHoursCloseDay, nil))

	require.ErrorIs(t, result.err, ErrRateLimited)
	assert.ErrorContains(t, result.err, "project PROJ: worklogTotal: month 2026-01: work item 10001: rate limited by jira")
	assert.Empty(t, entriesWithMessage(t, result.logs, "an hours item cannot be computed, it is withheld"))
	summary := entriesWithMessage(t, result.logs, "sync completed")
	require.Len(t, summary, 1)
	assert.InDelta(t, 0, summary[0]["withheld"], 0)
	assert.Equal(t, true, summary[0]["stopped"])
}

func TestHoursSkipArchivedProjects(t *testing.T) {
	t.Parallel()

	archived := strings.Replace(testProjectBody, `"archived":false`, `"archived":true`, 1)
	routes := hoursRoutes(map[string][]fakeResponse{getRoute("/project/PROJ", nil): {{body: archived}}})
	result := runSync(t, routes, hoursMapping(source.MappingExtras{"worklogtotals": {}}), withProjects(testProjectKey), withHours(defaultHoursCloseDay, nil))

	require.NoError(t, result.err)
	assert.Empty(t, result.data)
	assert.Equal(t, []string{serverInfoRequest, fieldRequest, projectRequest}, result.fake.paths())
}

func TestProjectHoursIsTheRecomputeOfAProjectMonth(t *testing.T) {
	t.Parallel()

	src, _ := newTestSource(t, newFakeJira(testHoursRoutes(t)), withHours(testWideCloseDay, nil))
	ctx, _ := contextWithLogger(t)
	require.NoError(t, src.CheckConnection(ctx))

	window, err := src.hoursWindowAt(testFixedTime)
	require.NoError(t, err)
	require.Len(t, window.months, 2)
	month, open := window.monthOf(time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC))
	require.True(t, open)

	spec, err := src.resolveHoursSpec(source.Extra{})
	require.NoError(t, err)
	groups := []hoursGroup{{spec: spec, mappings: []string{"worklogtotals"}}}
	project := jiraProject{ID: testProjectID, Key: testProjectKey}

	var outcomes []hoursOutcome
	src.projectHours(ctx, project, []hoursMonth{month}, groups, func(outcome hoursOutcome) {
		outcomes = append(outcomes, outcome)
	})
	require.Len(t, outcomes, 1)
	require.NoError(t, outcomes[0].err)
	assert.Equal(t, "2026-01", outcomes[0].month.label())
	assert.Equal(t, testFixedTime, outcomes[0].computedAt)
	assert.Equal(t, int64(10900), outcomes[0].values["totalSeconds"])
	assert.NotContains(t, outcomes[0].values, siteValuesKey, "the site is added on emission")

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	outcomes = nil
	src.projectHours(canceled, project, window.months, groups, func(outcome hoursOutcome) {
		outcomes = append(outcomes, outcome)
	})
	assert.Empty(t, outcomes, "nothing is computed once the context is done")

	outcomes = nil
	src.projectHours(ctx, jiraProject{ID: "x10000", Key: testProjectKey}, window.months, groups, func(outcome hoursOutcome) {
		outcomes = append(outcomes, outcome)
	})
	require.Len(t, outcomes, 2)
	for _, outcome := range outcomes {
		require.ErrorIs(t, outcome.err, errInvalidProjectID)
	}
}

func TestHoursStopWhenResultsAreNotConsumed(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	fake := newFakeJira(hoursRoutes(monthSelections(testProjectID, january, "", nil, nil)))
	src, _ := newTestSource(t, fake, withHours(defaultHoursCloseDay, nil))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error)
	go func() {
		done <- src.StartSyncProcess(ctx, hoursMapping(source.MappingExtras{"worklogtotals": {}}), make(chan source.Data))
	}()

	assert.Eventually(t, func() bool { return len(issueSearches(fake)) == 2 }, promptly, time.Millisecond)
	cancel()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(promptly):
		require.FailNow(t, "the sync did not return after the cancellation")
	}
	assertNoRequestInFlight(t, fake)
}

func TestHoursFailingCategoryWithholdsItsItem(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	const training = "labels = training"
	routes := hoursRoutes(
		validationRoutes(training),
		monthSelections(testProjectID, january, "", nil, nil),
		map[string][]fakeResponse{
			getRoute(searchPath, searchQuery(listingJQL(hoursQuery(testProjectID, january.worklogDateFragment(), training), ""), 0, idField)): {failingResponse},
		},
	)
	typesToSync := hoursMapping(source.MappingExtras{"training": {"categories": map[string]any{"training": training}}, "plain": {"categories": map[string]any{}}})
	result := runSync(t, routes, typesToSync, withProjects(testProjectKey), withHours(defaultHoursCloseDay, nil))

	require.ErrorIs(t, result.err, ErrJiraSource)
	assert.ErrorContains(t, result.err, "project PROJ: worklogTotal: month 2026-01: category training: jira API returned status 500 for /search")
	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 1, "the item without the category is emitted")
	assert.Equal(t, []string{"plain"}, items[0].Mappings)
}

func TestHoursStopWhenRateLimitedWhileValidating(t *testing.T) {
	t.Parallel()

	const training = "labels = training"
	result := runSync(t,
		hoursRoutes(map[string][]fakeResponse{getRoute(searchPath, validationQuery(training)): {rateLimitedResponse}}),
		hoursMapping(source.MappingExtras{"worklogtotals": {}}),
		withHours(defaultHoursCloseDay, map[string]string{"training": training}),
	)

	require.ErrorIs(t, result.err, ErrRateLimited)
	assert.ErrorContains(t, result.err, "validating the queries")
	assert.Empty(t, result.data)
	assert.Equal(t, []string{serverInfoRequest, fieldRequest, searchRequest}, result.fake.paths())
}

func TestHoursLocationOfAnUnknownConfiguredZone(t *testing.T) {
	t.Parallel()

	src, _ := newTestSource(t, newFakeJira(nil), withHours(defaultHoursCloseDay, nil))
	src.hours.timeZone = "my-zone"
	_, err := src.hoursWindowAt(testFixedTime)
	require.ErrorIs(t, err, ErrInvalidSettings)
	assert.NotContains(t, err.Error(), "my-zone")
}

func TestCompareIDsOrdersByValue(t *testing.T) {
	t.Parallel()

	ids := []string{"10010", "9999", "100000", "10002"}
	slices.SortFunc(ids, compareIDs)
	assert.Equal(t, []string{"9999", "10002", "10010", "100000"}, ids)
}

func TestHoursWithoutMappingsUseTheConfiguration(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	const training = "labels = training"
	routes := hoursRoutes(
		validationRoutes(training),
		monthSelections(testProjectID, january, "", []int{10001}, nil),
		monthSelections(testProjectID, january, training, []int{10001}, nil),
		worklogRoute(10001, testWorklog{started: "2026-01-02T09:00:00.000+0100", seconds: 90}),
	)
	result := runSync(t, routes, typesOf(worklogTotalType), withProjects(testProjectKey),
		withHours(defaultHoursCloseDay, map[string]string{"training": training}))
	require.NoError(t, result.err)

	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 1)
	assert.Nil(t, items[0].Mappings)
	assert.Equal(t, map[string]any{"training": map[string]any{"seconds": int64(90), "hours": 0.03}}, valueAt(t, items[0], "categories"))
}
