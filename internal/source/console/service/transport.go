// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package service

import (
	"context"
	"net/http"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// newTransport returns the transport of the requests to the Console API: when settings has client
// credentials, it adds the access tokens of the client credentials flow, requested from the token
// endpoint; otherwise it sends the requests as they are. The token requests go through their own
// client with the timeout of settings: the timeout of the client of the API calls does not
// interrupt a token request, which runs inside its round trip.
func newTransport(ctx context.Context, settings Settings) http.RoundTripper {
	var source oauth2.TokenSource
	if len(settings.ClientID) > 0 && len(settings.ClientSecret) > 0 {
		config := clientcredentials.Config{
			ClientID:     settings.ClientID,
			ClientSecret: settings.ClientSecret,
			TokenURL:     settings.AuthEndpoint,
			AuthStyle:    oauth2.AuthStyleInHeader,
		}

		tokenClient := &http.Client{Timeout: settings.HTTPTimeout}
		source = config.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, tokenClient))
	}

	if source == nil {
		return http.DefaultTransport
	}

	oauthTransport := &oauth2.Transport{
		Source: source,
	}
	return roundTripperFunc(oauthTransport.RoundTrip)
}

// roundTripperFunc is an http.RoundTripper made of its RoundTrip function. It hides the deprecated
// CancelRequest method of oauth2.Transport, which an http.Client with a timeout calls when the
// timeout expires and which only logs a deprecation warning: the request is cancelled through its
// context anyway.
type roundTripperFunc func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}
