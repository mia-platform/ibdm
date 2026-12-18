// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync/atomic"

	"github.com/mia-platform/ibdm/internal/info"
)

const (
	statusCodeErrorRangeStart = 400

	// API group path prefixes for the Mia-Platform Console API.
	apiGroupBackend = "/backend"
	apiGroupUser    = "/user"
	apiGroupTenants = "/tenants"
)

// ConsoleService implements consoleServiceInterface against the Mia-Platform Console API.
type ConsoleService struct {
	settings Settings

	client atomic.Pointer[http.Client]
}

// NewConsoleService returns a ConsoleService that calls the Console API with settings.
func NewConsoleService(settings Settings) *ConsoleService {
	return &ConsoleService{settings: settings}
}

func (c *ConsoleService) GetProjects(ctx context.Context) ([]map[string]any, error) {
	requestPath := apiGroupBackend + "/projects/"
	return doRequest[[]map[string]any](ctx, c, requestPath)
}

func (c *ConsoleService) GetRevisions(ctx context.Context, projectID string) ([]map[string]any, error) {
	requestPath := apiGroupBackend + "/projects/" + url.PathEscape(projectID) + "/revisions"
	return doRequest[[]map[string]any](ctx, c, requestPath)
}

func (c *ConsoleService) GetProject(ctx context.Context, projectID string) (map[string]any, error) {
	requestPath := apiGroupBackend + "/projects/" + url.PathEscape(projectID) + "?withTenant=true"
	return doRequest[map[string]any](ctx, c, requestPath)
}

func (c *ConsoleService) GetConfiguration(ctx context.Context, projectID, revisionID string) (map[string]any, error) {
	requestPath := apiGroupBackend + "/projects/" + url.PathEscape(projectID) + "/revisions/" + url.PathEscape(revisionID) + "/configuration"
	return doRequest[map[string]any](ctx, c, requestPath)
}

func (c *ConsoleService) GetTenants(ctx context.Context) ([]map[string]any, error) {
	requestPath := apiGroupUser + "/companies"
	return doRequest[[]map[string]any](ctx, c, requestPath)
}

func (c *ConsoleService) GetClusters(ctx context.Context, tenantID string) ([]map[string]any, error) {
	requestPath := apiGroupTenants + "/" + url.PathEscape(tenantID) + "/clusters/"
	return doRequest[[]map[string]any](ctx, c, requestPath)
}

func doRequest[T []map[string]any | map[string]any](ctx context.Context, c *ConsoleService, requestPath string) (T, error) {
	var nilValue T
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.settings.Endpoint+requestPath, nil)
	if err != nil {
		return nilValue, handleError(err)
	}

	request.Header.Set("User-Agent", userAgentString())
	request.Header.Set("Accept", "application/json")

	//nolint:contextcheck // need a new context because it will be used in token requests
	resp, err := c.getClient(context.Background()).Do(request)
	if err != nil {
		return nilValue, handleError(err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusForbidden, http.StatusUnauthorized:
		return nilValue, handleError(errors.New("invalid token or insufficient permissions"))
	case http.StatusNotFound:
		return nilValue, handleError(errors.New("resource not found"))
	case http.StatusNoContent:
		return nilValue, nil
	default:
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nilValue, handleError(err)
		}

		if resp.StatusCode >= statusCodeErrorRangeStart {
			var errResp map[string]any
			if err := json.Unmarshal(body, &errResp); err == nil {
				if msg, ok := errResp["message"].(string); ok {
					return nilValue, handleError(errors.New(msg))
				}
			}
			return nilValue, handleError(errors.New("unexpected error"))
		}

		var respBody T
		if err := json.Unmarshal(body, &respBody); err != nil {
			return nilValue, handleError(err)
		}
		return respBody, nil
	}
}

// userAgentString builds the User-Agent header consumed by the Console API.
func userAgentString() string {
	return info.AppName + "/" + info.Version
}

func (c *ConsoleService) getClient(ctx context.Context) *http.Client {
	client := c.client.Load()
	if client != nil {
		return client
	}

	client = &http.Client{}
	client.Transport = newTransport(ctx, c.settings.AuthEndpoint, c.settings.ClientID, c.settings.ClientSecret)
	c.client.Store(client)
	return client
}
