// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package jira implements a Mia-Platform IBDM source for Jira Cloud. It reads the Jira REST API
// version 2 with one of two authentication methods:
//
//   - api-token: the email of an account and its API token, sent with HTTP basic authentication
//     to the site URL, under {site-url}/rest/api/2.
//   - scoped-token: a scoped API token, typically of a service account, sent as a bearer token to
//     the Atlassian API gateway, under https://api.atlassian.com/ex/jira/{cloud-id}/rest/api/2.
//
// With both methods the site URL, https://{site}.atlassian.net, identifies the site and builds
// the links shown to people.
//
// The client keeps the load on the site bounded: at most a configured number of requests are in
// flight at once, and the requests the site refuses because of rate limiting (429, or 503 with a
// Retry-After header) are retried with an exponential backoff that honours Retry-After. A 429
// whose RateLimit-Reason header names an exhausted quota (jira-quota-global-based or
// jira-quota-tenant-based) stops the work at once with ErrRateLimited, since a quota resets only
// at the end of its window; every other reason, unknown ones included, is retried as a burst
// limit. A Retry-After longer than the configured maximum wait stops the work with
// ErrRateLimited too.
//
// Before reading anything, the connection check reads the server information, refusing a site
// that is not Jira Cloud. The gateway may refuse the server information: the check then goes on
// without it, and the server time zone is unknown. The check then performs an authenticated read
// of the field list, so that refused credentials stop the start at once.
//
// NewSource reads the configuration from the JIRA_* environment variables. JIRA_URL, the site
// URL, JIRA_TOKEN, the API token, and JIRA_PROJECT_KEYS are always required. JIRA_PROJECT_KEYS
// lists the keys of the projects to read, or is * alone to read every project the account may
// browse: the scope is then whatever the permissions of the account let it see. JIRA_URL must use
// https; plain http is accepted only for a loopback address, such as a local test server.
// JIRA_AUTH_METHOD chooses the authentication method, api-token by default or scoped-token: with
// api-token, JIRA_EMAIL, the email of the account, is required and JIRA_CLOUD_ID must not be set;
// with scoped-token, JIRA_CLOUD_ID, the cloud id of the site as a UUID, is required and
// JIRA_EMAIL must not be set. The other variables have defaults and bounds; JIRA_PAGE_SIZE, the
// page size of the reads with fields, is 100 by default, from 1 to 5000. Lists are comma
// separated; JIRA_DEFINITIONS, JIRA_SLA_DAYS and JIRA_HOURS_CATEGORIES hold JSON objects, because
// their JQL values contain commas, colons and quotes. JIRA_WEBHOOK_SECRET is required by the
// webhook only, so a sync runs without it. A configuration error names the variable, never its
// value.
//
// A sync reads the configured projects with the project search, 50 keys per call, asking for
// every status. With JIRA_PROJECT_KEYS=*, it runs the project search without keys, asking for
// every status, 50 projects per page, following startAt until Jira reports the last page or
// serves an empty one; a project listed twice is read once. It emits these data types, each
// carrying the site reference (site.key and site.url):
//
//   - project: the project, with its category and its status: live, archived, or deleted when it
//     is in the recycle bin. A project that is not live is emitted and nothing else is read for
//     it. A configured key the search does not return is not found or not visible to the
//     account, a failure of the sync. When Jira refuses the status filter of the search, which it
//     documents as experimental, the configured projects are read one by one instead; with
//     JIRA_PROJECT_KEYS=*, the search runs again without the filter, which returns the live
//     projects only, and a warning says that archived projects and those in the recycle bin are
//     not seen in that run. A page of the search that cannot be read is a failure of the sync,
//     and the projects of the earlier pages are read.
//   - component: a Jira component of a project, not a Compass one, with the project reference.
//   - issue: a work item of a project selected by a JQL query, with its allowed fields, its
//     parent, its epic and the project reference. The parent is the work item Jira gives as
//     parent, an epic or the parent of a sub-task; the epic is the parent when the parent is an
//     epic, and null otherwise, sub-tasks included. A mapping may set its own query (extra key jql) and the fields it reads
//     besides the fixed ones (extra key fields); every key it does not set takes the value of
//     the configuration. The summary is read only for the mappings that list it among their
//     fields, and is the summary key of the work item: null for every other mapping, even one
//     sharing the read, and null when it is blank.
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
// those with a worklog dated in the month, together with those whose time spent was updated
// since the month started, which catches the work items whose worklog history is longer than
// what the search looks at (the latest 1,000 worklogs of a work item on Jira Cloud). JQL
// evaluates dates in the time zone of the account the source reads with, which may differ from
// the hours time zone, so both searches start a day before the month and the first one ends a
// day after it. The worklogs of every such work item are read once per project, filtered by
// Jira to those started within the same wider days of every month computed, and only those
// started within the month, cut exactly in the hours time zone, are summed. Jira returns only
// the worklogs the account may see: a worklog restricted to a group or a role the account is
// not in is left out of the totals without any error. An hours item is emitted only when every
// read it needs succeeded.
//
// A metric selects work items with a JQL query and aggregates them: count (the number of work
// items, counted from their ids alone), oldest (the key, creation time and age in days of the work
// item created first, the lowest id among those created at the same time), countOlderThan (the number of work items older than a number of days, or,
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
// must not hold an ORDER BY clause: the source orders the reads that need an order itself. Every
// query is restricted to one project by its id. The work items are searched with the enhanced
// search (search/jql), which reports no total and has no result window: a read follows the next
// page token until the last page. A read with fields asks for the configured page size and takes
// the pages Jira serves, which may be smaller; a read of ids alone, as for a count, asks for 5000
// per page, the most Jira serves. A response with warnings fails the read, since its results may
// be truncated.
//
// Every distinct query of the mappings, as resolved before the project restriction, is
// validated by Jira before the projects are read, with as few calls to the JQL parser as
// possible (50 queries per call, in strict mode). A query Jira reports errors or warnings for
// makes the mappings using it invalid; so does a call Jira refuses, for every query it held, and
// a call that fails leaves its queries unchecked, which also skips their mappings. Mappings
// asking for the same read share it, and each item read or computed is emitted once to all of
// them.
//
// A sync never stops at the first failure: an invalid mapping is skipped, and a failing read
// skips only what depends on it. An item of metrics or hours is emitted whole or not at all:
// when a read fails, that item is withheld and keeps its previous value, and the other items are
// emitted.
// The failures are logged and returned together at the end. A Retry-After longer than the
// maximum wait stops the sync at once.
//
// The webhook keeps the items current between syncs. Jira Cloud signs every delivery of a
// webhook registered with a secret: the X-Hub-Signature header carries sha256= and the hex
// HMAC-SHA256 of the raw body, and a delivery without a valid signature is refused. The secret is
// required to set up the webhook, which first checks the connection and validates the mappings
// as a sync does, once for its whole life. A query Jira reports errors or warnings for, or a call
// Jira refuses, skips the mappings of its queries as in a sync; but a validation call that fails
// without Jira judging its queries (no answer in time, a server error, an answer that cannot be
// decoded or that misses a query) keeps the webhook from starting, with an error naming the cause
// and never a query, so that it is not served without those mappings. A valid delivery is answered at once with success and handled in the
// background, and so is an event the source does not act on, which is ignored. Jira counts only
// a 200 answer as a success and retries a failed delivery a few times, minutes apart, when the
// answer is 408, 409, 425, 429 or a server error, or when no answer comes; a refused delivery is
// answered with a server error, so Jira retries it too. Jira may also send a delivery twice. A
// retried or repeated delivery is handled as the first one: every event reads the current state
// again. A change whose deliveries all fail, for instance while the webhook is down for longer
// than the retries last, waits for the next sync. Only the events of the configured projects, or of
// every project with JIRA_PROJECT_KEYS=*, are handled, whatever the scope of the webhook
// registered in Jira:
//
//   - project_created, project_updated, project_archived, project_restored_archived,
//     project_soft_deleted (moved to the recycle bin) and project_restored_deleted: the project
//     is read again with the project search, asking for every status, and emitted with its
//     status. Nothing else is emitted or deleted: as in a sync, the other items of a project that
//     is not live keep their last values, and its pending recompute is dropped, found by its key
//     when the event carries no project id.
//   - project_deleted, sent when a project is deleted for good: deletes are emitted for the
//     project, for its qualitySignals, securitySignals and issueAggregate items of project scope
//     and for its hours items of the open months; its components, work items, items of component
//     scope and hours of frozen months stay.
//   - jira:issue_created and jira:issue_updated: the work item is read again with the allowed
//     fields and, when its project is live, for every group of mappings sharing a query, emitted
//     when the query still selects it and deleted otherwise. The match is asked of Jira's search right after the
//     event, naming the work item for reconciliation (reconcileIssues), so the search sees the
//     work item as it is now even before its index catches up. A work item Jira no longer finds,
//     deleted or no longer visible to the account, is deleted from every group whatever the
//     status of its project, and so is a work item whose change log shows it moved to a project
//     outside the configured ones; nothing is recomputed for that project.
//   - jira:issue_deleted: a delete of the work item is emitted for every group of mappings,
//     whatever the status of the project: Jira tells it is gone.
//   - worklog_created, worklog_updated and worklog_deleted: they change only the hours of the
//     month the worklog started in, nothing when that month is frozen.
//
// Every work item and worklog event also asks for a recompute of the signals and hours of its
// project. The recomputes are gathered per project: the first change starts the recompute
// delay, the changes that arrive before it ends join it, and the recompute then runs once, with
// the same computation as a sync, which also gives the search index of the site time to catch
// up.
//
// The handling of a delivery and a recompute whose delay has ended run on the context of the
// webhook handler, are tracked by the server and are not cancelled when ibdm starts stopping:
// the server waits for them, within the grace period, so a delivery already received, or
// received before the server stops listening, and a recompute already running reach the
// destination. The recomputes still waiting for their delay when ibdm starts stopping are
// dropped, and so is a recompute asked for after that; their number is logged at Warn level.
// A recompute whose delay ends after the server has stopped, and a delivery arriving then, are
// not started, so nothing is emitted once the server has stopped.
//
// The signals and hours of a project that is not live, archived or in the recycle bin, are not
// recomputed, and its work items are not matched: Jira's searches skip the work items of such a
// project, so a recompute would write zeros and a match would delete the work item. The status
// is read with the same project search as the project events, when a recompute starts and
// before a work item is matched, so a repeated or late delivery, or a webhook started after the
// project left, changes nothing; a project Jira does not return counts as not live, and when the
// read fails nothing is written and the failure is logged. A project event handled while a
// recompute or a match of the project is in progress, and showing the project leaving, voids it:
// what it computed is not emitted. The status is read once, before the searches: a project that
// leaves while they run, and whose event arrives only after the results are emitted, keeps what
// they wrote until it is live again and recomputed.
// Jira sends no component events, and some metrics change with the passing of time alone: at
// start, the webhook logs the selected mappings it does not keep current, which need a sync.
//
// Every item is identified within its site by the site key: the configured site URL without
// scheme, default port and trailing slash, with a lowercase host, whatever the authentication
// method. Jira ids are unique only within
// one site, so the mappings combine them with the site key.
//
// The source passes on no personal data but the summary of a work item, which is free text
// written by people and is read only for the mappings that ask for it. Projects, components,
// worklogs and webhook payloads are
// decoded into structs that hold only the allowed fields, so people, descriptions and comments are
// dropped while decoding: a worklog keeps only its start time and its duration, and a webhook
// payload only the event name, the ids of what changed, the start time of a worklog and the names
// of the fields in a change log, never their values. Work items
// keep a fixed list of system fields; their parent keeps only its id, its key and, to tell an
// epic, the hierarchy level of its issue type, which is not passed on. A mapping may ask for
// more fields by id or by name, and a
// custom field is read only when its type in the field list of the site is on a fixed allow table.
// User and group pickers, every free text but the summary (descriptions, environments, comments,
// text custom fields), Jira Service Management fields and every unknown field are refused. No
// value read, the summary included, reaches a log line or an error.
//
// Errors and log lines never carry the token, the email, the webhook secret, request headers, URL
// queries, JQL, webhook bodies or response bodies: an error response contributes at most Jira's
// own error messages, bounded in size, and only their number for a 400, whose messages echo the
// query. The same holds for the errors and warnings of the JQL parser and of a search: only
// their number is kept.
package jira
