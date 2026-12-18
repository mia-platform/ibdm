// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/mia-platform/ibdm/internal/urlpath"
)

type client struct {
	organizationURL *url.URL
	personalToken   string

	client http.Client
}

// newClient returns a client of the REST API of the organization at organizationURL,
// authenticated with personalToken. Every request times out after timeout; zero means no timeout.
func newClient(organizationURL, personalToken string, timeout time.Duration) (*client, error) {
	url, err := url.Parse(organizationURL)
	if err != nil {
		return nil, err
	}

	return &client{
		organizationURL: url,
		personalToken:   personalToken,
		client:          http.Client{Timeout: timeout},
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
