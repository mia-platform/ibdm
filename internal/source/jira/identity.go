// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// siteRef identifies the Jira site the source reads from. Jira ids are unique only within one
// site, so the mappings combine them with key to tell the items of different sites apart.
type siteRef struct {
	// key is the configured site URL without scheme, default port and trailing slash, with a
	// lowercase host.
	key string
	// url is the configured site URL without trailing slash, used for the links shown to people.
	url string
}

// newSiteRef returns the reference of the site at rawURL, the validated site URL. The reference
// is derived from the configured URL only, whatever the API root the requests go to: the base URL
// setting of the site, found in its responses, can differ.
func newSiteRef(rawURL string) (siteRef, error) {
	key, err := siteKey(rawURL)
	if err != nil {
		return siteRef{}, err
	}

	return siteRef{key: key, url: strings.TrimRight(rawURL, "/")}, nil
}

// siteKey normalises rawURL into the key of the site: the scheme is dropped, so that moving from
// http to https keeps the identity, the host is lowercased, the default port of the scheme is
// dropped, any other port is kept, and the path is kept as is without trailing slash.
func siteKey(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("%w: the site URL is not a valid URL", ErrInvalidSettings)
	}

	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}

	switch {
	case port != "":
		host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		// An IPv6 address keeps its brackets, so that it cannot be read as a host and a port.
		host = "[" + host + "]"
	}

	return strings.TrimRight(host+parsed.EscapedPath(), "/"), nil
}
