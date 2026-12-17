// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"fmt"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

// Types of the destination block.
const (
	// DestinationTypeCatalog sends the items to the Mia-Platform Catalog.
	DestinationTypeCatalog = "catalog"
	// DestinationTypeStdout writes the items to the standard output.
	DestinationTypeStdout = "stdout"
)

// Authentication methods of the Catalog destination.
const (
	// AuthMethodNone sends no credentials.
	AuthMethodNone = "none"
	// AuthMethodClientCredentials uses the OAuth2 client credentials flow.
	AuthMethodClientCredentials = "clientCredentials"
	// AuthMethodPrivateKeyJWT authenticates the client with a JWT signed by its private key.
	AuthMethodPrivateKeyJWT = "privateKeyJwt"
)

// defaultDiscoveryPath is the path of the OIDC discovery document under the issuer.
const defaultDiscoveryPath = ".well-known/openid-configuration"

// destinationAuthPath is the JSON path of the authentication of the Catalog destination.
const destinationAuthPath = "/destination/auth"

// Destination is the destination block: the Mia-Platform Catalog or the standard output. The
// fields other than Type apply to the Catalog only.
type Destination struct {
	// Type is DestinationTypeCatalog or DestinationTypeStdout.
	Type string `json:"type"`
	// Endpoint is the base URL of the Catalog API.
	Endpoint string `json:"endpoint,omitempty"`
	// Auth is how ibdm authenticates to the Catalog.
	Auth CatalogAuth `json:"auth"`
}

// CatalogAuth is how ibdm authenticates to the Catalog. The schema decides which fields go with
// which method.
type CatalogAuth struct {
	// Method is AuthMethodNone, AuthMethodClientCredentials or AuthMethodPrivateKeyJWT.
	Method string `json:"method"`
	// ClientID is the OAuth2 client identifier.
	ClientID string `json:"clientId,omitempty"`
	// ClientSecret is the OAuth2 client secret of the client credentials flow.
	ClientSecret secret.Ref `json:"clientSecret"`
	// TokenEndpoint is the token endpoint. For the client credentials flow it defaults to the
	// /oauth/token path on the host of the endpoint; for private-key JWT it skips the discovery.
	TokenEndpoint string `json:"tokenEndpoint,omitempty"`
	// PrivateKey is the PEM private key that signs the client assertion of private-key JWT.
	PrivateKey secret.Ref `json:"privateKey"`
	// KeyID is the key ID of the private key; when empty it is derived from the key.
	KeyID string `json:"keyId,omitempty"`
	// Issuer is the OIDC issuer used to discover the token endpoint.
	Issuer string `json:"issuer,omitempty"`
	// IssuerMetadata is the URL of the OIDC discovery document, fetched instead of the one derived
	// from Issuer.
	IssuerMetadata string `json:"issuerMetadata,omitempty"`
	// Scope is the scope requested with the token.
	Scope string `json:"scope,omitempty"`
	// DiscoveryPath is the path of the OIDC discovery document under Issuer.
	DiscoveryPath string `json:"discoveryPath"`
}

// defaultDestination returns the defaults of the destination block.
func defaultDestination() Destination {
	return Destination{
		Auth: CatalogAuth{
			Method:        AuthMethodNone,
			DiscoveryPath: defaultDiscoveryPath,
		},
	}
}

// validate checks the rules of the destination block the schema does not express.
func (d Destination) validate() error {
	if d.Type != DestinationTypeCatalog || d.Auth.Method != AuthMethodPrivateKeyJWT {
		return nil
	}
	if d.Auth.Issuer == "" && d.Auth.IssuerMetadata == "" && d.Auth.TokenEndpoint == "" {
		return fmt.Errorf("%w: %w", settings.ErrMissingSetting, settings.FieldError{
			Path:    destinationAuthPath,
			Message: AuthMethodPrivateKeyJWT + " needs one of issuer, issuerMetadata or tokenEndpoint",
		})
	}
	return nil
}
