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
//
// A query may refer to the named fragments of the configuration with ${name} placeholders, and
// must not hold an ORDER BY clause: the work items of a project are listed in id order, which
// lets a listing cross the result window of the site. Every distinct query is validated by Jira
// before the projects are read. Mappings asking for the same read share it, and each work item
// read is emitted once to all of them.
//
// A sync never stops at the first failure: an invalid mapping is skipped, and a failing read
// skips only what depends on it. The failures are logged and returned together at the end. A
// Retry-After longer than the maximum wait stops the sync at once.
//
// Every item is identified within its site by the site key: the configured base URL without
// scheme, default port and trailing slash, with a lowercase host. Jira ids are unique only within
// one site, so the mappings combine them with the site key.
//
// The source passes on no personal data. Projects, components, worklogs and webhook payloads are
// decoded into structs that hold only the allowed fields, so people, descriptions and comments
// are dropped while decoding. Work items keep a fixed list of system fields; a mapping may ask
// for more fields by id or by name, and a custom field is read only when its type in the field
// list of the site is on a fixed allow table. User and group pickers, free text, Jira Service
// Management fields and every unknown field are refused.
//
// Errors and log lines never carry the token, request headers, URL queries, JQL or response
// bodies: an error response contributes at most Jira's own error messages, bounded in size, and
// only their number for a 400, whose messages echo the query.
package jira
