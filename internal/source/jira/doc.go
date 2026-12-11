// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package jira implements a Mia-Platform IBDM source for Jira Data Center 11.0 or later.
// It reads the Jira REST API version 2 under {base-url}/rest/api/2, authenticating with a
// personal access token sent as a bearer token.
//
// The client keeps the load on the site bounded: at most a configured number of requests are in
// flight at once, and the requests the site refuses because of rate limiting (429, or 503 with a
// Retry-After header) are retried with an exponential backoff that honours Retry-After. A
// Retry-After longer than the configured maximum wait stops the work with ErrRateLimited.
//
// Before reading anything, the connection check reads the server information, refusing Jira
// Cloud and Data Center versions older than 11.0, and then performs an authenticated read of
// the field list, so that a refused token stops the start at once.
//
// A sync reads the configured projects and emits these data types, each carrying the site
// reference (site.key and site.url):
//
//   - project: the project, with its category and its status, live or archived. An archived
//     project is emitted and nothing else is read for it.
//   - component: a component of a project, with the project reference.
//   - issue: a work item of a project selected by a JQL query, with its allowed fields and the
//     project reference. A mapping may set its own query (extra key jql) and the fields it reads
//     besides the fixed ones (extra key fields); every key it does not set takes the value of
//     the configuration.
//   - qualitySignals, securitySignals and issueAggregate: metrics computed on the work items of a
//     project, with the project reference, the computation time (computedAt) and the metrics by
//     name. The three types behave alike. A mapping lists its metrics (extra key metrics) and
//     may compute them per component instead of per project (extra key scope, which adds the
//     component reference) and bound the groups of a grouped metric (extra key maxGroups, 100
//     by default).
//   - worklogTotal: the time logged on the work items of a project in one month, read only when
//     hours are enabled in the configuration; otherwise it is never read, even when a mapping
//     selects it. It carries the project reference, the month (YYYY-MM), the time zone the
//     month is cut in, the freeze date (YYYY-MM-DD), the computation time (computedAt), the
//     total in seconds (totalSeconds) and in hours rounded to two decimals (totalHours), and
//     the same two totals for every category by name (categories). A category is named like a
//     metric and selects work items with a JQL query; a mapping may set its own categories (extra key categories),
//     otherwise those of the configuration apply. Categories may overlap: a work item counts in
//     every category that selects it.
//
// The hours are computed for the open months only: the current month in the hours time zone,
// and the previous month up to the close day of the configuration, which is also the day of
// the next month given as freeze date. Older months are frozen and never read again. The time
// zone is the configured one or, by default, the time zone the server reports; when neither is
// known, a sync reading hours stops before reading anything. The work items of a month are
// those with a worklog dated in the month, a day wider on both sides, together with those
// whose time spent was updated since the month started, which catches the work items whose
// worklog history is longer than what the search looks at. The worklogs of every such work
// item are read whole, once per project, and only those started within the month, cut exactly
// in the hours time zone, are summed. An hours item is emitted only when every read it needs
// succeeded.
//
// A metric selects work items with a JQL query and aggregates them: count (the number of work
// items, read without listing them), oldest (the key, creation time and age in days of the work
// item created first), countOlderThan (the number of work items older than a number of days, or,
// grouped by priority, than the service level of each priority in the configuration),
// countInWindow (the number of work items created or resolved in the last days),
// averageResolutionDays (the average time to resolution, in days, of the work items resolved in
// the last days) and lastUpdated (the time of the last update). A count may be grouped by
// priority, status, status category, issue type, component, label, parent or epic: every
// configured priority is reported, zero included, the work items without a value are counted
// under (none), and the groups beyond the bound are counted together under (other). A metric
// that cannot be computed for want of a configured threshold is null, and so is one about a work
// item when none matches. The metrics of an item sharing a query share its reads.
//
// A query may refer to the named fragments of the configuration with ${name} placeholders, and
// must not hold an ORDER BY clause: the work items of a project are listed in id order, which
// lets a listing cross the result window of the site. Every distinct query is validated by Jira
// before the projects are read. Mappings asking for the same read share it, and each item read
// or computed is emitted once to all of them.
//
// A sync never stops at the first failure: an invalid mapping is skipped, and a failing read
// skips only what depends on it. An item of metrics or hours is emitted whole or not at all:
// when a read fails, that item is withheld and keeps its previous value, and the other items are
// emitted.
// The failures are logged and returned together at the end. A Retry-After longer than the
// maximum wait stops the sync at once.
//
// Every item is identified within its site by the site key: the configured base URL without
// scheme, default port and trailing slash, with a lowercase host. Jira ids are unique only within
// one site, so the mappings combine them with the site key.
//
// The source passes on no personal data. Projects, components, worklogs and webhook payloads are
// decoded into structs that hold only the allowed fields, so people, descriptions and comments
// are dropped while decoding: a worklog keeps only its start time and its duration. Work items
// keep a fixed list of system fields; a mapping may ask for more fields by id or by name, and a
// custom field is read only when its type in the field list of the site is on a fixed allow
// table. User and group pickers, free text, Jira Service Management fields and every unknown
// field are refused.
//
// Errors and log lines never carry the token, request headers, URL queries, JQL or response
// bodies: an error response contributes at most Jira's own error messages, bounded in size, and
// only their number for a 400, whose messages echo the query.
package jira
