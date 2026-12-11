// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/mia-platform/ibdm/internal/logger"
)

const (
	serverInfoPath = "/serverInfo"
	fieldPath      = "/field"

	// cloudDeploymentType is the deployment type Jira Cloud reports. Data Center reports Server.
	cloudDeploymentType = "Cloud"
)

// minimumVersion is the oldest Data Center version the source supports, as major and minor.
var minimumVersion = []int{11, 0}

// serverInfo is the part of the server information the connection check reads.
type serverInfo struct {
	DeploymentType string          `json:"deploymentType"`
	Version        string          `json:"version"`
	VersionNumbers []int           `json:"versionNumbers"`
	ServerTimeZone json.RawMessage `json:"serverTimeZone"`
}

// serverDetails is what the connection check learnt about the site.
type serverDetails struct {
	// version is the version the site reports, empty when the server information could not be
	// read.
	version string
	// timeZone is the time zone of the server, empty when unknown.
	timeZone string
}

// checkConnection reads the server information, when the site lets the token read it, and
// refuses Jira Cloud and versions older than minimumVersion. It then reads the field list, the
// first read that needs a valid token: a refused token fails the check at once. The field list
// is returned as the catalogue that decides which fields the source reads.
func (c *client) checkConnection(ctx context.Context) (serverDetails, *fieldCatalogue, error) {
	log := logger.FromContext(ctx).WithName(loggerName)

	details, err := c.readServerInfo(ctx)
	if err != nil {
		code, ok := statusCode(err)
		if !ok || (code != http.StatusUnauthorized && code != http.StatusForbidden && code != http.StatusNotFound) {
			return serverDetails{}, nil, fmt.Errorf("connection check: %w", err)
		}
		log.Warn("the server information cannot be read, the jira version is not checked", "path", serverInfoPath, "status", code)
	}

	var fields []fieldDefinition
	if err := c.getJSON(ctx, fieldPath, nil, &fields); err != nil {
		if code, ok := statusCode(err); ok && (code == http.StatusUnauthorized || code == http.StatusForbidden) {
			return serverDetails{}, nil, fmt.Errorf("connection check: the personal access token in %s cannot read jira: %w", tokenEnvName, err)
		}
		return serverDetails{}, nil, fmt.Errorf("connection check: %w", err)
	}

	log.Debug("connection to jira checked", "version", details.version, "fields", len(fields))
	return details, newFieldCatalogue(ctx, fields), nil
}

// readServerInfo reads the server information and checks that the site is a supported Data
// Center.
func (c *client) readServerInfo(ctx context.Context) (serverDetails, error) {
	log := logger.FromContext(ctx).WithName(loggerName)

	var info serverInfo
	if err := c.getJSON(ctx, serverInfoPath, nil, &info); err != nil {
		return serverDetails{}, err
	}

	if strings.EqualFold(info.DeploymentType, cloudDeploymentType) {
		return serverDetails{}, fmt.Errorf("%w: jira cloud is not supported, only jira data center", ErrUnsupportedServer)
	}

	version := info.VersionNumbers
	if len(version) == 0 {
		version = parseVersion(info.Version)
	}
	switch {
	case len(version) == 0:
		log.Warn("the server information has no version, the jira version is not checked")
	case compareVersions(version, minimumVersion) < 0:
		return serverDetails{}, fmt.Errorf("%w: jira version %s is older than the minimum supported version %s",
			ErrUnsupportedServer, formatVersion(version), formatVersion(minimumVersion))
	}

	details := serverDetails{version: formatVersion(version)}
	var timeZone string
	if len(info.ServerTimeZone) > 0 && json.Unmarshal(info.ServerTimeZone, &timeZone) == nil {
		details.timeZone = timeZone
	}

	return details, nil
}

// parseVersion reads a dotted version like 11.0.1 into its numbers. It returns nil when the text
// does not start with a number.
func parseVersion(text string) []int {
	var numbers []int
	for part := range strings.SplitSeq(text, ".") {
		number, err := strconv.Atoi(part)
		if err != nil {
			break
		}
		numbers = append(numbers, number)
	}
	return numbers
}

// compareVersions compares two versions number by number, a missing number counting as zero.
func compareVersions(a, b []int) int {
	for i := range max(len(a), len(b)) {
		if diff := versionNumber(a, i) - versionNumber(b, i); diff != 0 {
			return diff
		}
	}
	return 0
}

// versionNumber returns the number at index i of version, zero when it is missing.
func versionNumber(version []int, i int) int {
	if i < len(version) {
		return version[i]
	}
	return 0
}

// formatVersion prints a version in dotted form.
func formatVersion(version []int) string {
	parts := make([]string, 0, len(version))
	for _, number := range version {
		parts = append(parts, strconv.Itoa(number))
	}
	return strings.Join(parts, ".")
}
