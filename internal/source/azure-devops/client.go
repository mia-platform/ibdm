// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"context"
	"net/http"
	"net/url"

	"github.com/mia-platform/ibdm/internal/urlpath"
)

type client struct {
	organizationURL *url.URL
	personalToken   string

	client http.Client
}

func newClient(organizationURL, personalToken string) (*client, error) {
	url, err := url.Parse(organizationURL)
	if err != nil {
		return nil, err
	}

	return &client{
		organizationURL: url,
		personalToken:   personalToken,
		client:          http.Client{},
	}, nil
}

// doRequest sends a request to the organization URL followed by segments, each escaped as a
// single path segment, and returns the response. The caller is responsible for closing the body.
func (c *client) doRequest(ctx context.Context, method string, segments []string, queryParam url.Values) (*http.Response, error) {
	requestURL, err := urlpath.Join(c.organizationURL, segments...)
	if err != nil {
		return nil, err
	}
	requestURL.RawQuery = queryParam.Encode()

	req, err := http.NewRequestWithContext(ctx, method, requestURL.String(), nil)
	if err != nil {
		return nil, err
	}

	if c.personalToken != "" {
		req.SetBasicAuth("", c.personalToken)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json;api-version=7.1;charset=utf-8")
	return c.client.Do(req)
}
