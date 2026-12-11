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
