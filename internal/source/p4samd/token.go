// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"context"
	"errors"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

const (
	tokenPath = "/oauth/token" //nolint:gosec // a path, not a credential

	// tokenFailureLifetime is how long a failure to get a token answers the requests that follow.
	// Without it, every request queued behind an endpoint that hangs would wait its own timeout.
	tokenFailureLifetime = 10 * time.Second
)

// tokenCache requests the access tokens of the service account and keeps the current one. Unlike
// the token source of the oauth2 package it follows the context of the request that needs the
// token, so a shutdown does not wait for an endpoint that hangs.
type tokenCache struct {
	credentials clientcredentials.Config
	httpClient  *http.Client

	// turn is held while the fields below are used. It is a channel so that waiting for it ends
	// with the context.
	turn        chan struct{}
	token       *oauth2.Token
	failure     error
	failedUntil time.Time
}

// newTokenCache returns an empty cache. The credentials go in the form body: the gateway in front
// of P4SaMD removes the Authorization header from the token requests.
func newTokenCache(cfg config, httpClient *http.Client) *tokenCache {
	return &tokenCache{
		credentials: clientcredentials.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			TokenURL:     cfg.URL + tokenPath,
			AuthStyle:    oauth2.AuthStyleInParams,
		},
		httpClient: httpClient,
		turn:       make(chan struct{}, 1),
	}
}

// get returns a valid token, requesting one when there is none or the current one expired.
func (c *tokenCache) get(ctx context.Context) (*oauth2.Token, error) {
	select {
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if c.token.Valid() {
		return c.token, nil
	}
	if c.failure != nil && timeSource().Before(c.failedUntil) {
		return nil, c.failure
	}

	token, err := c.credentials.Token(context.WithValue(ctx, oauth2.HTTPClient, c.httpClient))
	c.failure = nil
	if err != nil {
		// A transient refusal is retried, and a cancellation says nothing about the endpoint.
		if ctx.Err() == nil && !isTransientRefusal(err) {
			c.failure = err
			c.failedUntil = timeSource().Add(tokenFailureLifetime)
		}
		return nil, err
	}
	c.token = token
	return token, nil
}

// isTransientRefusal reports whether err is an answer of the token endpoint that is worth a retry.
func isTransientRefusal(err error) bool {
	var refused *oauth2.RetrieveError
	return errors.As(err, &refused) && refused.Response != nil && isRetryableStatus(refused.Response.StatusCode)
}
