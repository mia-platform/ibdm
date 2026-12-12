// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"maps"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

// worklogQuery returns the query of the page at startAt of a worklog read covering months.
func worklogQuery(startAt int, months ...hoursMonth) url.Values {
	after, before := worklogRangeOf(months)
	return url.Values{
		queryStartAt:       {strconv.Itoa(startAt)},
		queryStartedAfter:  {strconv.FormatInt(after.UnixMilli(), 10)},
		queryStartedBefore: {strconv.FormatInt(before.UnixMilli(), 10)},
	}
}

// worklogQueries returns the queries of the worklog reads among the recorded requests, in order.
func worklogQueries(fake *fakeJira) []url.Values {
	var queries []url.Values
	for _, request := range fake.recorded() {
		if strings.HasSuffix(request.path, worklogPath) {
			queries = append(queries, request.query)
		}
	}
	return queries
}

// millis returns instant in Unix milliseconds, as a query value.
func millis(instant time.Time) string {
	return strconv.FormatInt(instant.UnixMilli(), 10)
}

func TestWorklogRangeWidensTheMonthByADay(t *testing.T) {
	t.Parallel()

	rome := testLocation(t, testTimeZone)
	march := newHoursMonth(2026, time.March, rome)
	after, before := march.worklogRange()
	assert.Equal(t, time.Date(2026, time.February, 28, 0, 0, 0, 0, rome), after)
	assert.Equal(t, time.Date(2026, time.April, 2, 0, 0, 0, 0, rome), before, "the day after the last day of the month is included")
	assert.Equal(t, time.Date(2026, time.April, 1, 22, 0, 0, 0, time.UTC), before.UTC(), "the bounds follow daylight saving time")

	december := newHoursMonth(2025, time.December, rome)
	january := newHoursMonth(2026, time.January, rome)
	for _, months := range [][]hoursMonth{{december, january}, {january, december}} {
		after, before = worklogRangeOf(months)
		assert.Equal(t, time.Date(2025, time.November, 30, 0, 0, 0, 0, rome), after)
		assert.Equal(t, time.Date(2026, time.February, 2, 0, 0, 0, 0, rome), before)
	}
}

func TestProjectHoursWithoutMonthsReadsNothing(t *testing.T) {
	t.Parallel()

	fake := newFakeJira(nil)
	src, _ := newTestSource(t, fake, withHours(defaultHoursCloseDay, nil))
	groups := []hoursGroup{{mappings: []string{"worklogtotals"}}}

	for _, project := range []jiraProject{{ID: testProjectID, Key: testProjectKey}, {ID: "x10000", Key: testProjectKey}} {
		src.projectHours(t.Context(), project, nil, groups, func(hoursOutcome) {
			assert.Fail(t, "no item is computed without a month")
		})
	}
	assert.Empty(t, fake.recorded())
}

func TestHoursWorklogRequestsCarryTheWidenedMonths(t *testing.T) {
	t.Parallel()

	rome := testLocation(t, testTimeZone)
	testCases := map[string]struct {
		closeDay       int
		expectedAfter  time.Time
		expectedBefore time.Time
		expectedItems  int
	}{
		"one open month": {
			closeDay:       defaultHoursCloseDay,
			expectedAfter:  time.Date(2025, time.December, 31, 0, 0, 0, 0, rome),
			expectedBefore: time.Date(2026, time.February, 2, 0, 0, 0, 0, rome),
			expectedItems:  1,
		},
		"two open months read in one range": {
			closeDay:       testWideCloseDay,
			expectedAfter:  time.Date(2025, time.November, 30, 0, 0, 0, 0, rome),
			expectedBefore: time.Date(2026, time.February, 2, 0, 0, 0, 0, rome),
			expectedItems:  2,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := runSync(t, testHoursRoutes(t), hoursMapping(source.MappingExtras{"worklogtotals": {}}),
				withProjects(testProjectKey), withHours(tc.closeDay, nil))
			require.NoError(t, result.err)
			assert.Len(t, byType(result.data, worklogTotalType), tc.expectedItems)

			queries := worklogQueries(result.fake)
			require.NotEmpty(t, queries)
			for _, query := range queries {
				assert.Equal(t, url.Values{
					queryStartAt:       {"0"},
					queryStartedAfter:  {millis(tc.expectedAfter)},
					queryStartedBefore: {millis(tc.expectedBefore)},
				}, query, "every work item is read once, over the widened months, from the first page")
			}
			assert.Len(t, queries, len(worklogRequests(result.fake)))
		})
	}
}

func TestHoursSumWorklogsOverPages(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	path := issuePath + "10001" + worklogPath
	routes := hoursRoutes(
		monthSelections(testProjectID, january, "", []int{10001}, nil),
		map[string][]fakeResponse{
			getRoute(path, worklogQuery(0, january)): {{body: `{"startAt":0,"maxResults":2,"total":2,"worklogs":[
				{"started":"2026-01-02T09:00:00.000+0100","timeSpentSeconds":60},
				{"started":"2026-01-03T09:00:00.000+0100","timeSpentSeconds":120}]}`}},
			getRoute(path, worklogQuery(2, january)): {{body: `{"startAt":2,"maxResults":2,"total":1,"worklogs":[
				{"started":"2026-01-04T09:00:00.000+0100","timeSpentSeconds":240}]}`}},
		},
	)
	result := runSync(t, routes, hoursMapping(source.MappingExtras{"worklogtotals": {}}), withProjects(testProjectKey),
		withHours(defaultHoursCloseDay, nil))
	require.NoError(t, result.err)

	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 1)
	assert.Equal(t, int64(420), valueAt(t, items[0], "totalSeconds"), "the worklogs of both pages count")
	assert.Equal(t, []url.Values{worklogQuery(0, january), worklogQuery(2, january)}, worklogQueries(result.fake))
}

func TestHoursCutWorklogsAtTheMonthEdges(t *testing.T) {
	t.Parallel()

	january := testMonth(t, 2026, time.January)
	routes := hoursRoutes(
		monthSelections(testProjectID, january, "", []int{10001}, nil),
		worklogRoute(10001,
			testWorklog{started: "2025-12-31T00:00:00.000+0100", seconds: 1},
			testWorklog{started: "2025-12-31T23:59:59.999+0100", seconds: 2},
			testWorklog{started: "2026-01-01T00:00:00.000+0100", seconds: 40},
			testWorklog{started: "2025-12-31T23:30:00.000+0000", seconds: 300},
			testWorklog{started: "2026-01-31T23:59:59.999+0100", seconds: 5000},
			testWorklog{started: "2026-02-01T00:00:00.000+0100", seconds: 60000},
			testWorklog{started: "2026-02-01T23:59:59.999+0100", seconds: 700000},
		),
	)
	result := runSync(t, routes, hoursMapping(source.MappingExtras{"worklogtotals": {}}), withProjects(testProjectKey),
		withHours(defaultHoursCloseDay, nil))
	require.NoError(t, result.err)

	items := byType(result.data, worklogTotalType)
	require.Len(t, items, 1)
	assert.Equal(t, int64(5340), valueAt(t, items[0], "totalSeconds"),
		"the worklogs Jira returns in the days around the month count only when they start within it, in the hours time zone")
}

func TestListWorklogsFollowsThePages(t *testing.T) {
	t.Parallel()

	const (
		first  = `{"started":"2026-01-02T09:00:00.000+0100","timeSpentSeconds":60}`
		second = `{"started":"2026-01-03T09:00:00.000+0100","timeSpentSeconds":120}`
		third  = `{"started":"2026-01-04T09:00:00.000+0100","timeSpentSeconds":240}`
	)

	testCases := map[string]struct {
		pages         []string
		expected      []int64
		expectedCalls int
		expectedError error
		expectedText  string
	}{
		"a page that is not full ends the listing": {
			pages:         []string{`{"startAt":0,"maxResults":5000,"total":2,"worklogs":[` + first + `,` + second + `]}`},
			expected:      []int64{60, 120},
			expectedCalls: 1,
		},
		"a full page is followed by the next one": {
			pages: []string{
				`{"startAt":0,"maxResults":2,"total":2,"worklogs":[` + first + `,` + second + `]}`,
				`{"startAt":2,"maxResults":2,"total":1,"worklogs":[` + third + `]}`,
			},
			expected:      []int64{60, 120, 240},
			expectedCalls: 2,
		},
		"a short page followed by the worklogs its total reports": {
			pages: []string{
				`{"startAt":0,"maxResults":5000,"total":3,"worklogs":[` + first + `,` + second + `]}`,
				`{"startAt":2,"maxResults":5000,"total":3,"worklogs":[` + third + `]}`,
			},
			expected:      []int64{60, 120, 240},
			expectedCalls: 2,
		},
		"a full page followed by an empty one": {
			pages: []string{
				`{"startAt":0,"maxResults":2,"total":2,"worklogs":[` + first + `,` + second + `]}`,
				`{"startAt":2,"maxResults":2,"total":0,"worklogs":[]}`,
			},
			expected:      []int64{60, 120},
			expectedCalls: 2,
		},
		"isLast ends the listing": {
			pages:         []string{`{"startAt":0,"maxResults":2,"total":2,"isLast":true,"worklogs":[` + first + `,` + second + `]}`},
			expected:      []int64{60, 120},
			expectedCalls: 1,
		},
		"no worklog": {
			pages:         []string{`{"startAt":0,"maxResults":5000,"total":0,"worklogs":[]}`},
			expectedCalls: 1,
		},
		"an empty page while worklogs are reported from it": {
			pages: []string{
				`{"startAt":0,"maxResults":2,"total":2,"worklogs":[` + first + `,` + second + `]}`,
				`{"startAt":2,"maxResults":2,"total":5,"worklogs":[]}`,
			},
			expectedCalls: 2,
			expectedError: errIncompleteWorklogs,
			expectedText:  "the worklog list is incomplete (an empty page at 2 of 5)",
		},
		"a page that does not advance": {
			pages: []string{
				`{"startAt":0,"maxResults":2,"total":2,"worklogs":[` + first + `,` + second + `]}`,
				`{"startAt":0,"maxResults":2,"total":2,"worklogs":[` + first + `,` + second + `]}`,
			},
			expectedCalls: 2,
			expectedError: errStalledListing,
			expectedText:  "/issue/10001/worklog",
		},
		"a worklog without a start time on the second page": {
			pages: []string{
				`{"startAt":0,"maxResults":2,"total":2,"worklogs":[` + first + `,` + second + `]}`,
				`{"startAt":2,"maxResults":2,"total":1,"worklogs":[{"timeSpentSeconds":240}]}`,
			},
			expectedCalls: 2,
			expectedError: errWorklogWithoutStart,
		},
	}

	january := testMonth(t, 2026, time.January)
	after, before := january.worklogRange()
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			responses := make([]fakeResponse, 0, len(tc.pages))
			for _, body := range tc.pages {
				responses = append(responses, fakeResponse{body: body})
			}
			fake := newFakeJira(map[string][]fakeResponse{worklogRouteKey(10001): responses})
			src, _ := newTestSource(t, fake)

			worklogs, err := src.client.listWorklogs(t.Context(), "10001", after, before)

			queries := worklogQueries(fake)
			require.Len(t, queries, tc.expectedCalls)
			for i, query := range queries {
				expected := maps.Clone(worklogQuery(0, january))
				expected.Set(queryStartAt, strconv.Itoa(2*i))
				assert.Equal(t, expected, query, "every page carries the same range")
			}

			if tc.expectedError != nil {
				require.ErrorIs(t, err, tc.expectedError)
				assert.ErrorContains(t, err, tc.expectedText)
				assert.Nil(t, worklogs)
				return
			}
			require.NoError(t, err)
			seconds := make([]int64, 0, len(worklogs))
			for _, worklog := range worklogs {
				seconds = append(seconds, worklog.TimeSpentSeconds)
			}
			if tc.expected == nil {
				assert.Empty(t, seconds)
				return
			}
			assert.Equal(t, tc.expected, seconds)
		})
	}
}
