// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestGroupsOf(t *testing.T) {
	t.Parallel()

	full := issueValues{
		Priority:   &nameRef{Name: "High"},
		Status:     &issueStatus{Name: "In Progress", Category: "indeterminate"},
		IssueType:  &idName{ID: "10002", Name: "Bug"},
		Components: []idName{{ID: "10101", Name: "web"}, {ID: "10100", Name: "api"}, {ID: "10102", Name: "api"}},
		Labels:     []string{"backend", "", "api"},
		Parent:     &idKey{ID: "10000", Key: "PROJ-1"},
		Epic:       &keyRef{Key: "PROJ-7"},
	}

	testCases := map[string]struct {
		full  []string
		empty []string
	}{
		groupByPriority:       {full: []string{"High"}},
		groupByStatus:         {full: []string{"In Progress"}},
		groupByStatusCategory: {full: []string{"indeterminate"}},
		groupByIssueType:      {full: []string{"Bug"}},
		groupByComponent:      {full: []string{"api", "web"}},
		groupByLabel:          {full: []string{"api", "backend"}},
		groupByParent:         {full: []string{"PROJ-1"}},
		groupByEpic:           {full: []string{"PROJ-7"}},
	}

	for groupBy, tc := range testCases {
		t.Run(groupBy, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.full, groupsOf(groupBy, full))
			assert.Equal(t, []string{groupNone}, groupsOf(groupBy, issueValues{}))
		})
	}
}

func TestBoundGroups(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		values        map[string]*int
		fixed         []string
		maxGroups     int
		expected      map[string]any
		expectedCount int
	}{
		"within the bound": {
			values:    map[string]*int{"a": new(1), "b": nil},
			maxGroups: 2,
			expected:  map[string]any{"a": 1, "b": nil},
		},
		"only fixed groups beyond the bound": {
			values:    map[string]*int{"High": new(1), "Low": new(2)},
			fixed:     []string{"High", "Low"},
			maxGroups: 1,
			expected:  map[string]any{"High": 1, "Low": 2},
		},
		"the largest groups are kept, ties by name": {
			values:        map[string]*int{"d": new(1), "c": new(1), "b": new(5), "a": new(1)},
			maxGroups:     2,
			expected:      map[string]any{"b": 5, "a": 1, "(other)": 2},
			expectedCount: 4,
		},
		"the fixed groups are always kept": {
			values:        map[string]*int{"High": new(0), "Low": new(0), "Critical": new(4), "Blocker": new(9)},
			fixed:         []string{"High", "Low"},
			maxGroups:     3,
			expected:      map[string]any{"High": 0, "Low": 0, "Blocker": 9, "(other)": 4},
			expectedCount: 4,
		},
		"more fixed groups than the bound": {
			values:        map[string]*int{"High": new(1), "Low": new(2), "Critical": new(4)},
			fixed:         []string{"High", "Low"},
			maxGroups:     1,
			expected:      map[string]any{"High": 1, "Low": 2, "(other)": 4},
			expectedCount: 3,
		},
		"groups without a value sort last and do not add up": {
			values:        map[string]*int{"a": nil, "b": new(0), "c": nil, "d": new(3)},
			maxGroups:     2,
			expected:      map[string]any{"d": 3, "b": 0, "(other)": nil},
			expectedCount: 4,
		},
		"a group without a value among counted ones": {
			values:        map[string]*int{"a": new(9), "b": nil, "c": new(1), "d": new(2)},
			maxGroups:     1,
			expected:      map[string]any{"a": 9, "(other)": 3},
			expectedCount: 4,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			groups, count := boundGroups(tc.values, tc.fixed, tc.maxGroups)
			assert.Equal(t, tc.expected, groups)
			assert.Equal(t, tc.expectedCount, count)
		})
	}
}

func TestIntValue(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		value    any
		expected int
		ok       bool
	}{
		"int":                {value: 3, expected: 3, ok: true},
		"int64":              {value: int64(4), expected: 4, ok: true},
		"uint64":             {value: uint64(5), expected: 5, ok: true},
		"uint64 too large":   {value: uint64(math.MaxUint64), ok: false},
		"integral float":     {value: 6.0, expected: 6, ok: true},
		"fractional float":   {value: 6.5, ok: false},
		"float out of range": {value: math.Inf(1), ok: false},
		"string":             {value: "7", ok: false},
		"nil":                {value: nil, ok: false},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			value, ok := intValue(tc.value)
			assert.Equal(t, tc.ok, ok)
			if tc.ok {
				assert.Equal(t, tc.expected, value)
			}
		})
	}
}

func TestMetricStateSkipsWorkItemsWithoutTheDates(t *testing.T) {
	t.Parallel()

	created := &jiraTime{Time: testFixedTime.Add(-48 * time.Hour)}
	resolved := &jiraTime{Time: testFixedTime}

	average := newMetricState(&metricSpec{Aggregation: aggregationAverageResolutionDays, Days: 30}, testFixedTime)
	average.add(issueValues{Created: created})
	average.add(issueValues{Created: created, Resolved: resolved})
	value, _ := average.value(nil, defaultMaxGroups)
	assert.InDelta(t, 2.0, value, 0)

	older := newMetricState(&metricSpec{Aggregation: aggregationCountOlderThan, Days: 1}, testFixedTime)
	older.add(issueValues{})
	older.add(issueValues{Created: created})
	value, _ = older.value(nil, defaultMaxGroups)
	assert.Equal(t, 1, value)

	oldest := newMetricState(&metricSpec{Aggregation: aggregationOldest}, testFixedTime)
	oldest.add(issueValues{Key: "PROJ-1"})
	value, _ = oldest.value(nil, defaultMaxGroups)
	assert.Nil(t, value)

	latest := newMetricState(&metricSpec{Aggregation: aggregationLastUpdated}, testFixedTime)
	latest.add(issueValues{Key: "PROJ-1"})
	latest.add(issueValues{Key: "PROJ-2", Updated: created})
	latest.add(issueValues{Key: "PROJ-3", Updated: resolved})
	latest.add(issueValues{Key: "PROJ-4", Updated: created})
	value, _ = latest.value(nil, defaultMaxGroups)
	assert.Equal(t, testFixedTime.Format(time.RFC3339), value)
}

func TestOldestAgeIsNeverNegative(t *testing.T) {
	t.Parallel()

	oldest := newMetricState(&metricSpec{Aggregation: aggregationOldest}, testFixedTime)
	oldest.add(issueValues{Key: "PROJ-1", Created: &jiraTime{Time: testFixedTime.Add(time.Hour)}})
	value, _ := oldest.value(nil, defaultMaxGroups)
	assert.Equal(t, map[string]any{"key": "PROJ-1", "created": "2026-01-15T11:00:00Z", "ageDays": 0}, value)
}

func TestMetricStateBreaksTiesByID(t *testing.T) {
	t.Parallel()

	// A search returns its work items in no defined order: among work items with the same date,
	// the one with the lowest id is reported, whatever the order they arrive in.
	same := &jiraTime{Time: testFixedTime.Add(-24 * time.Hour)}
	later := &jiraTime{Time: testFixedTime}
	items := []issueValues{
		{ID: "10020", Key: "PROJ-20", Created: same, Updated: same},
		{ID: "9999", Key: "PROJ-9", Created: later, Updated: later},
		{ID: "10003", Key: "PROJ-3", Created: same, Updated: later},
		{ID: "10100", Key: "PROJ-100", Created: same, Updated: later},
	}

	for _, order := range [][]int{{0, 1, 2, 3}, {3, 2, 1, 0}, {1, 3, 0, 2}} {
		oldest := newMetricState(&metricSpec{Aggregation: aggregationOldest}, testFixedTime)
		latest := newMetricState(&metricSpec{Aggregation: aggregationLastUpdated}, testFixedTime)
		for _, i := range order {
			oldest.add(items[i])
			latest.add(items[i])
		}
		assert.Equal(t, "PROJ-3", oldest.first.Key, "oldest, order %v", order)
		assert.Equal(t, "PROJ-9", latest.first.Key, "latest, order %v", order)
	}
}

func TestComesFirst(t *testing.T) {
	t.Parallel()

	assert.True(t, comesFirst(-1, "10002", "10001"), "an earlier date wins over the id")
	assert.False(t, comesFirst(1, "10001", "10002"), "a later date loses over the id")
	assert.True(t, comesFirst(0, "9999", "10001"), "ids compare as numbers")
	assert.False(t, comesFirst(0, "10001", "10001"))
}
