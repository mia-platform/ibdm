// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

const (
	authMethodEnvName = "JIRA_AUTH_METHOD"
	cloudIDEnvName    = "JIRA_CLOUD_ID"

	// siteURLScheme is the only scheme a Jira Cloud site is served with.
	siteURLScheme = "https"
	// loopbackScheme is the scheme also accepted for a site on a loopback address, such as a
	// local test server: requests to it never leave the machine.
	loopbackScheme = "http"
)

// authMethod returns the authentication method JIRA_AUTH_METHOD chooses. The error never quotes
// the value.
func (c config) authMethod() (authMethod, error) {
	switch method := authMethod(strings.TrimSpace(c.AuthMethod)); method {
	case authMethodAPIToken, authMethodScopedToken:
		return method, nil
	default:
		return "", fmt.Errorf("%w: %s must be %s or %s", ErrInvalidEnvVariable, authMethodEnvName, authMethodAPIToken, authMethodScopedToken)
	}
}

// missingAuth returns the variables method requires besides the token that are not set.
func (c config) missingAuth(method authMethod) []string {
	switch {
	case method == authMethodAPIToken && c.Email.isEmpty():
		return []string{emailEnvName}
	case method == authMethodScopedToken && strings.TrimSpace(c.CloudID) == "":
		return []string{cloudIDEnvName}
	}
	return nil
}

// auth checks the variables of method, whose required ones are set, and returns the
// authentication they describe. A variable of the other method is refused rather than ignored, so
// that a configuration mixing the two does not run with a method the operator did not mean. The
// errors name the variable, never its value.
func (c config) auth(method authMethod) (authSettings, error) {
	cloudID := strings.TrimSpace(c.CloudID)

	if method == authMethodScopedToken {
		switch {
		case !c.Email.isEmpty():
			return authSettings{}, fmt.Errorf("%w: %s must not be set when %s is %s", ErrInvalidEnvVariable, emailEnvName, authMethodEnvName, authMethodScopedToken)
		case !cloudIDPattern.MatchString(cloudID):
			return authSettings{}, fmt.Errorf("%w: %s must be a UUID", ErrInvalidEnvVariable, cloudIDEnvName)
		}
		return newScopedTokenAuth(cloudID, c.Token), nil
	}

	switch {
	case cloudID != "":
		return authSettings{}, fmt.Errorf("%w: %s must not be set when %s is %s", ErrInvalidEnvVariable, cloudIDEnvName, authMethodEnvName, authMethodAPIToken)
	case strings.Contains(c.Email.reveal(), emailSeparator):
		return authSettings{}, fmt.Errorf("%w: %s must not contain a colon", ErrInvalidEnvVariable, emailEnvName)
	}
	return newAPITokenAuth(c.Email, c.Token), nil
}

// siteURLProblem describes what keeps rawURL from being the URL of a Jira Cloud site, or returns
// an empty string when it can be one. The site must be served over HTTPS; plain HTTP is accepted
// for a loopback address only. The description never contains the URL: it could carry
// credentials.
func siteURLProblem(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return urlProblem(rawURL)
	}
	if !strings.EqualFold(parsed.Scheme, siteURLScheme) && !isLoopbackHTTP(parsed) {
		return "must use https"
	}
	return urlProblem(rawURL)
}

// isLoopbackHTTP reports whether u is a plain HTTP URL whose host is a loopback IP address.
func isLoopbackHTTP(u *url.URL) bool {
	if !strings.EqualFold(u.Scheme, loopbackScheme) {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}
