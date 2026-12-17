// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"context"
	"net/http"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/mia-platform/ibdm/internal/jwk"
	"github.com/mia-platform/ibdm/internal/tokensource/oauth2source"
)

// NewTransport creates an HTTP transport configured with either private-key JWT client
// authentication or the client-credentials flow. authEndpoint is the token URL used by the
// client-credentials flow. issuer, discoveryPath, issuerMetadata, tokenEndpoint and customScope
// are only used by the private-key JWT branch: see oauth2source.NewSource for their meaning.
func NewTransport(ctx context.Context, authEndpoint, clientID, clientSecret, issuer, discoveryPath, issuerMetadata, tokenEndpoint, customScope string, keys *jwk.Keys) (http.RoundTripper, error) {
	var source oauth2.TokenSource
	switch {
	case len(clientID) > 0 && len(clientSecret) > 0:
		config := clientcredentials.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			TokenURL:     authEndpoint,
			AuthStyle:    oauth2.AuthStyleInHeader,
		}

		source = config.TokenSource(ctx)
	case len(clientID) > 0 && keys != nil && keys.PrivateKey != nil:
		oauth2Source, err := oauth2source.NewSource(ctx, clientID, issuer, discoveryPath, issuerMetadata, tokenEndpoint, customScope, keys.PrivateKey)
		if err != nil {
			return nil, err
		}
		source = oauth2Source
	}

	if source == nil {
		return http.DefaultTransport, nil
	}

	return &oauth2.Transport{
		Source: source,
	}, nil
}
