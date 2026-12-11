// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package urlpath appends path segments to a base URL so that no segment can change the path
// outside its own position: every segment is escaped as a single path segment, and the dot
// segments that path joining would resolve are rejected.
package urlpath
