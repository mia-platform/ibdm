// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/jwk"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/tokensource/oauth2source"
	"github.com/mia-platform/ibdm/internal/urlpath"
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

// DefaultDiscoveryPath is the path of the OIDC discovery document under the issuer.
const DefaultDiscoveryPath = oauth2source.DefaultDiscoveryPath

// JSON Pointers of the fields of the destination block in the configuration document, named by
// Validate.
const (
	endpointPath       = "/destination/endpoint"
	aclContextPath     = "/destination/aclContext"
	authPath           = "/destination/auth"
	methodPath         = authPath + "/method"
	clientIDPath       = authPath + "/clientId"
	clientSecretPath   = authPath + "/clientSecret"
	privateKeyPath     = authPath + "/privateKey"
	tokenEndpointPath  = authPath + "/tokenEndpoint"
	issuerPath         = authPath + "/issuer"
	issuerMetadataPath = authPath + "/issuerMetadata"
	discoveryPathPath  = authPath + "/discoveryPath"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration.
const (
	msgRequired       = "required"
	msgInvalidURL     = "not a valid URL"
	msgUnknownMethod  = "must be " + AuthMethodNone + ", " + AuthMethodClientCredentials + " or " + AuthMethodPrivateKeyJWT
	msgRequiredBy     = "required by "
	msgNotUsedBy      = "not used by "
	msgIssuerRequired = AuthMethodPrivateKeyJWT + " needs one of issuer, issuerMetadata or tokenEndpoint"
	msgDotSegment     = "must not contain . or .. segments"
	msgNotPrivateKey  = "must hold a PEM private key"
	msgDotClientID    = "must not be . or .."
	msgEndsWithClient = "must not end with the client id: remove it, ibdm appends auth.clientId"
	msgEmptyContext   = "must have organization, tenant or both"
)

// Config is the configuration of the Catalog destination: the fields of the destination block of
// the configuration document other than its type.
type Config struct {
	// Endpoint is the publish URL of the Catalog API. With AuthMethodClientCredentials and
	// AuthMethodPrivateKeyJWT the items are posted to Endpoint with Auth.ClientID appended as one
	// escaped path segment; with AuthMethodNone they are posted to Endpoint as written.
	Endpoint string `json:"endpoint,omitempty"`
	// ACLContext, when set, selects the tenant the Catalog publishes the items to, among the
	// tenants the account of the connector can publish to. When nil, the Catalog chooses the tenant
	// itself, which works only when the account can publish to one tenant.
	ACLContext *ACLContext `json:"aclContext,omitempty"`
	// Auth is how ibdm authenticates to the Catalog.
	Auth Auth `json:"auth"`
}

// ACLContext selects the tenant the Catalog publishes the items to. It is needed only when the
// account of the connector can publish to several tenants: it narrows that choice and never adds a
// tenant. The Catalog matches the values exactly, case included, and answers 403 to a selector
// naming no tenant the account can publish to; ibdm checks only that one of the fields is set.
type ACLContext struct {
	// Organization is the name of the organization. Alone, it selects the tenants of that
	// organization, which is useful only when that leaves one.
	Organization string `json:"organization,omitempty"`
	// Tenant is the identifier of the tenant, a lowercase UUID, or its name when Organization is
	// set too.
	Tenant string `json:"tenant,omitempty"`
}

// Auth is how ibdm authenticates to the Catalog. Method decides which of the other fields are
// used: ClientID and ClientSecret, plus TokenEndpoint, for AuthMethodClientCredentials; ClientID
// and PrivateKey, plus every field but ClientSecret, for AuthMethodPrivateKeyJWT; none of them for
// AuthMethodNone.
type Auth struct {
	// Method is AuthMethodNone, AuthMethodClientCredentials or AuthMethodPrivateKeyJWT.
	Method string `json:"method"`
	// ClientID is the OAuth2 client identifier.
	ClientID string `json:"clientId,omitempty"`
	// ClientSecret is the OAuth2 client secret of the client credentials flow.
	ClientSecret secret.Ref `json:"clientSecret"`
	// TokenEndpoint is the token endpoint. For the client credentials flow it defaults to the
	// /oauth/token path on the host of Endpoint; for private-key JWT it skips the OIDC discovery.
	TokenEndpoint string `json:"tokenEndpoint,omitempty"`
	// PrivateKey is the PEM private key that signs the client assertion of private-key JWT.
	PrivateKey secret.Ref `json:"privateKey"`
	// KeyID is the key ID (kid) of the private key; when empty it is derived from the key.
	KeyID string `json:"keyId,omitempty"`
	// Issuer is the OIDC issuer, used to discover the token endpoint and as the expected issuer.
	Issuer string `json:"issuer,omitempty"`
	// IssuerMetadata is the URL of the OIDC discovery document, fetched instead of the one derived
	// from Issuer.
	IssuerMetadata string `json:"issuerMetadata,omitempty"`
	// Scope is the scope requested with the token.
	Scope string `json:"scope,omitempty"`
	// DiscoveryPath is the path of the OIDC discovery document under Issuer.
	DiscoveryPath string `json:"discoveryPath"`
}

// DefaultConfig returns the defaults of Config: no credentials, and the standard discovery path.
func DefaultConfig() Config {
	return Config{
		Auth: Auth{
			Method:        AuthMethodNone,
			DiscoveryPath: DefaultDiscoveryPath,
		},
	}
}

// Validate checks that the configuration has the fields its authentication method needs, and none
// of the credentials of another method, that its tenant selector, when set, has a field, that its
// URLs parse, that the client id can be appended to the endpoint and is not already its last path
// segment, and that the private key of AuthMethodPrivateKeyJWT is a PEM private key. It reads the
// secrets, so they must be resolved first. Every error matches settings.ErrMissingSetting or
// settings.ErrInvalidSetting and carries a settings.FieldError naming the field.
func (c Config) Validate() error {
	errs := []error{validateURL(endpointPath, c.Endpoint, true), c.validateEndpointClientID(), c.validateACLContext()}
	errs = append(errs, c.Auth.validate()...)
	return errors.Join(append(errs,
		validateURL(tokenEndpointPath, c.Auth.TokenEndpoint, false),
		validateURL(issuerPath, c.Auth.Issuer, false),
		validateURL(issuerMetadataPath, c.Auth.IssuerMetadata, false),
	)...)
}

// validateEndpointClientID rejects an endpoint whose last path segment, ignoring a trailing slash,
// is already the client id that the destination appends to it.
func (c Config) validateEndpointClientID() error {
	if c.Auth.Method == AuthMethodNone || c.Auth.ClientID == "" {
		return nil
	}
	endpoint, err := url.Parse(c.Endpoint)
	if err != nil {
		return nil // reported by validateURL
	}

	escapedPath := strings.TrimSuffix(endpoint.EscapedPath(), "/")
	lastSegment := escapedPath[strings.LastIndex(escapedPath, "/")+1:]
	if unescaped, err := url.PathUnescape(lastSegment); err == nil && unescaped == c.Auth.ClientID {
		return fieldError(settings.ErrInvalidSetting, endpointPath, msgEndsWithClient)
	}
	return nil
}

// validateACLContext rejects a tenant selector that selects nothing: without a selector, the
// ACLContext is nil.
func (c Config) validateACLContext() error {
	if c.ACLContext == nil || c.ACLContext.Organization != "" || c.ACLContext.Tenant != "" {
		return nil
	}
	return fieldError(settings.ErrInvalidSetting, aclContextPath, msgEmptyContext)
}

// validateClientID checks that the client id, when set, can be appended to the endpoint as a path
// segment.
func (a Auth) validateClientID() error {
	if a.ClientID == "" {
		return nil
	}
	if _, err := urlpath.Join(&url.URL{}, a.ClientID); err != nil {
		return fieldError(settings.ErrInvalidSetting, clientIDPath, msgDotClientID)
	}
	return nil
}

// validate checks the fields of the authentication method.
func (a Auth) validate() []error {
	switch a.Method {
	case AuthMethodNone:
		return []error{
			notUsedBy(clientIDPath, a.ClientID != "", a.Method),
			notUsedBy(clientSecretPath, !a.ClientSecret.IsZero(), a.Method),
			notUsedBy(privateKeyPath, !a.PrivateKey.IsZero(), a.Method),
		}
	case AuthMethodClientCredentials:
		return []error{
			requiredBy(clientIDPath, a.ClientID == "", a.Method),
			a.validateClientID(),
			requiredBy(clientSecretPath, a.ClientSecret.Read() == "", a.Method),
			notUsedBy(privateKeyPath, !a.PrivateKey.IsZero(), a.Method),
		}
	case AuthMethodPrivateKeyJWT:
		errs := []error{
			requiredBy(clientIDPath, a.ClientID == "", a.Method),
			a.validateClientID(),
			a.validatePrivateKey(),
			notUsedBy(clientSecretPath, !a.ClientSecret.IsZero(), a.Method),
		}
		if a.Issuer == "" && a.IssuerMetadata == "" && a.TokenEndpoint == "" {
			errs = append(errs, fieldError(settings.ErrMissingSetting, authPath, msgIssuerRequired))
		}
		if _, err := urlpath.Split(a.DiscoveryPath); err != nil {
			errs = append(errs, fieldError(settings.ErrInvalidSetting, discoveryPathPath, msgDotSegment))
		}
		return errs
	default:
		return []error{fieldError(settings.ErrInvalidSetting, methodPath, msgUnknownMethod)}
	}
}

// validatePrivateKey checks that the private key is set and that NewDestination can load it. The
// error of the parser is replaced by a fixed message: it may quote the key.
func (a Auth) validatePrivateKey() error {
	key := a.PrivateKey.Read()
	if key == "" {
		return requiredBy(privateKeyPath, true, a.Method)
	}
	if _, err := jwk.LoadKeys([]byte(key), a.KeyID); err != nil {
		return fieldError(settings.ErrInvalidSetting, privateKeyPath, msgNotPrivateKey)
	}
	return nil
}

// validateURL checks that value is a URL; an empty value is accepted unless required.
func validateURL(path, value string, required bool) error {
	if value == "" {
		if required {
			return fieldError(settings.ErrMissingSetting, path, msgRequired)
		}
		return nil
	}
	if _, err := url.Parse(value); err != nil {
		return fieldError(settings.ErrInvalidSetting, path, msgInvalidURL)
	}
	return nil
}

// requiredBy returns the error of a field that method needs and that is missing, or nil.
func requiredBy(path string, missing bool, method string) error {
	if !missing {
		return nil
	}
	return fieldError(settings.ErrMissingSetting, path, msgRequiredBy+method)
}

// notUsedBy returns the error of a field that method does not use and that is set, or nil.
func notUsedBy(path string, set bool, method string) error {
	if !set {
		return nil
	}
	return fieldError(settings.ErrInvalidSetting, path, msgNotUsedBy+method)
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
