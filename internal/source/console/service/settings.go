// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package service

import "time"

// tokenPath is the path of the token endpoint of the client credentials flow, below the URL of
// the Console API.
const tokenPath = "/m2m/oauth/token" //nolint:gosec // G101: the path of an endpoint, not a credential

// Settings are the settings a ConsoleService works with.
type Settings struct {
	// Endpoint is the URL of the Console API, including its /api path and without a trailing
	// slash. Request paths, such as /backend/projects/, are appended to it.
	Endpoint string
	// AuthEndpoint is the token endpoint of the client credentials flow.
	AuthEndpoint string
	// ClientID and ClientSecret are the client credentials. When either is empty, requests are
	// sent without authentication.
	ClientID     string
	ClientSecret string
	// HTTPTimeout is the timeout of every request to the Console API and to the token endpoint;
	// zero means no timeout.
	HTTPTimeout time.Duration
}

// DefaultAuthEndpoint returns the token endpoint of the Console whose API is at endpoint, a URL
// without a trailing slash.
func DefaultAuthEndpoint(endpoint string) string {
	return endpoint + tokenPath
}
