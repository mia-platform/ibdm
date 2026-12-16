// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

// The months of the hours are cut in an IANA time zone, the configured one or the one the site
// reports, loaded with time.LoadLocation. Minimal container images ship no time zone database,
// so the database is embedded in the binary: time.LoadLocation uses it when the machine has
// none, and the machine's own database otherwise.
import _ "time/tzdata"
