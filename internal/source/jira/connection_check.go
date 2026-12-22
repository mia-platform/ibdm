// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/mia-platform/ibdm/internal/logger"
)

const (
	serverInfoPath = "/serverInfo"
	fieldPath      = "/field"

	// cloudDeploymentType is the deployment type Jira Cloud reports.
	cloudDeploymentType = "Cloud"
)

// serverInfo is the part of the server information the connection check reads.
type serverInfo struct {
	DeploymentType string          `json:"deploymentType"`
	ServerTimeZone json.RawMessage `json:"serverTimeZone"`
}

// serverDetails is what the connection check learnt about the site.
type serverDetails struct {
	// timeZone is the time zone of the server, empty when unknown.
	timeZone string
}

// checkConnection reads the server information, when the site lets the credentials read it, and
// refuses a site that is not Jira Cloud. It then reads the field list, the first read that needs
// valid credentials: refused credentials fail the check at once. The field list is returned as
// the catalogue that decides which fields the source reads.
func (c *client) checkConnection(ctx context.Context) (serverDetails, *fieldCatalogue, error) {
	log := logger.FromContext(ctx).WithName(loggerName)

	details, err := c.readServerInfo(ctx)
	if err != nil {
		code, ok := statusCode(err)
		if !ok || (code != http.StatusUnauthorized && code != http.StatusForbidden && code != http.StatusNotFound) {
			return serverDetails{}, nil, fmt.Errorf("connection check: %w", err)
		}
		log.Warn("the server information cannot be read, the deployment type is not checked and the server time zone is unknown", "path", serverInfoPath, "status", code)
	}

	var fields []fieldDefinition
	if err := c.getJSON(ctx, fieldPath, nil, &fields); err != nil {
		if code, ok := statusCode(err); ok && (code == http.StatusUnauthorized || code == http.StatusForbidden) {
			return serverDetails{}, nil, fmt.Errorf("connection check: %s cannot read jira: %w", c.credentialsDescription(), err)
		}
		return serverDetails{}, nil, fmt.Errorf("connection check: %w", err)
	}

	log.Debug("connection to jira checked", "fields", len(fields))
	return details, newFieldCatalogue(fields), nil
}

// credentialsDescription names the fields of the configuration document holding the
// credentials, never their values.
func (c *client) credentialsDescription() string {
	if c.authMethod == authMethodScopedToken {
		return "the scoped API token in " + tokenPath
	}
	return "the API token in " + tokenPath + " with the email in " + emailPath
}

// readServerInfo reads the server information and checks that the site is Jira Cloud. The
// deployment type is never echoed in the error.
func (c *client) readServerInfo(ctx context.Context) (serverDetails, error) {
	var info serverInfo
	if err := c.getJSON(ctx, serverInfoPath, nil, &info); err != nil {
		return serverDetails{}, err
	}

	if !strings.EqualFold(info.DeploymentType, cloudDeploymentType) {
		return serverDetails{}, fmt.Errorf("%w: the site is not jira cloud", ErrUnsupportedServer)
	}

	var details serverDetails
	var timeZone string
	if len(info.ServerTimeZone) > 0 && json.Unmarshal(info.ServerTimeZone, &timeZone) == nil {
		details.timeZone = timeZone
	}

	return details, nil
}
