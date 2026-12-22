// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"

	"github.com/mia-platform/ibdm/internal/destination"
	"github.com/mia-platform/ibdm/internal/info"
	"github.com/mia-platform/ibdm/internal/jwk"
	"github.com/mia-platform/ibdm/internal/urlpath"
)

// defaultAuthEndpointPath is the path of the default token endpoint of the client credentials
// flow, on the host of the Catalog endpoint.
const defaultAuthEndpointPath = "/oauth/token"

var _ destination.Sender = &catalogDestination{}

// CatalogError wraps lower-level errors produced by the Catalog destination.
type CatalogError struct {
	err error
}

func (e *CatalogError) Error() string {
	return "catalog: " + e.err.Error()
}

func (e *CatalogError) Unwrap() error {
	return e.err
}

func (e *CatalogError) Is(target error) bool {
	cre, ok := target.(*CatalogError)
	if !ok {
		return false
	}

	return e.err.Error() == cre.err.Error()
}

// catalogDestination implements destination.Sender against the Mia-Platform Catalog API.
type catalogDestination struct {
	// CatalogEndpoint is the URL the items are posted to: the endpoint of the configuration, with
	// the client id appended as one escaped path segment when the authentication method has one.
	CatalogEndpoint string
	// ClientID is the OAuth2 client identifier of the client credentials flow or of private-key
	// JWT authentication.
	ClientID string
	// ClientSecret is the OAuth2 client secret of the client credentials flow.
	ClientSecret string
	// AuthEndpoint is the token endpoint of the client credentials flow.
	AuthEndpoint string
	// Issuer is the OIDC issuer of private-key JWT authentication.
	Issuer string
	// DiscoveryPath is the path of the OIDC discovery document under Issuer.
	DiscoveryPath string
	// IssuerMetadata is the URL of the OIDC discovery document of private-key JWT authentication,
	// fetched instead of the one derived from Issuer.
	IssuerMetadata string
	// TokenEndpoint is the token endpoint of private-key JWT authentication, which skips the OIDC
	// discovery.
	TokenEndpoint string
	// CustomScope is the scope requested by private-key JWT authentication.
	CustomScope string
	// ACLContextHeader is the value of the tenant selector header sent with every item, or empty
	// to send no such header.
	ACLContextHeader string

	keys   *jwk.Keys
	client atomic.Pointer[http.Client]
}

// NewDestination returns a Catalog-backed destination.Sender configured by cfg, which it validates
// first (see Config.Validate). The secrets of cfg must be resolved. Every error is a *CatalogError.
func NewDestination(cfg Config) (destination.Sender, error) {
	if err := cfg.Validate(); err != nil {
		return nil, handleError(err)
	}

	publish, err := publishURL(cfg)
	if err != nil {
		return nil, handleError(err)
	}

	endpointURL, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, handleError(err)
	}
	endpointURL.Path = defaultAuthEndpointPath

	dest := &catalogDestination{
		CatalogEndpoint: publish,
		AuthEndpoint:    endpointURL.String(),
	}

	if cfg.ACLContext != nil {
		dest.ACLContextHeader, err = cfg.ACLContext.headerValue()
		if err != nil {
			return nil, handleError(err)
		}
	}

	switch cfg.Auth.Method {
	case AuthMethodClientCredentials:
		dest.ClientID = cfg.Auth.ClientID
		dest.ClientSecret = cfg.Auth.ClientSecret.Read()
		if len(cfg.Auth.TokenEndpoint) > 0 {
			dest.AuthEndpoint = cfg.Auth.TokenEndpoint
		}
	case AuthMethodPrivateKeyJWT:
		keys, err := jwk.LoadKeys([]byte(cfg.Auth.PrivateKey.Read()), cfg.Auth.KeyID)
		if err != nil {
			return nil, handleError(err)
		}
		dest.keys = keys
		dest.ClientID = cfg.Auth.ClientID
		dest.Issuer = cfg.Auth.Issuer
		dest.DiscoveryPath = cfg.Auth.DiscoveryPath
		dest.IssuerMetadata = cfg.Auth.IssuerMetadata
		dest.TokenEndpoint = cfg.Auth.TokenEndpoint
		dest.CustomScope = cfg.Auth.Scope
	}

	return dest, nil
}

// publishURL returns the URL the items are posted to: the endpoint of cfg with its client id
// appended as one escaped path segment, or the endpoint as written when the authentication method
// has no client id.
func publishURL(cfg Config) (string, error) {
	if cfg.Auth.Method == AuthMethodNone || cfg.Auth.ClientID == "" {
		return cfg.Endpoint, nil
	}

	endpoint, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return "", err
	}
	joined, err := urlpath.Join(endpoint, cfg.Auth.ClientID)
	if err != nil {
		return "", err
	}
	return joined.String(), nil
}

// SendData implements destination.Sender.
func (d *catalogDestination) SendData(ctx context.Context, data *destination.Data) error {
	return d.handleRequest(ctx, http.MethodPost, data)
}

// DeleteData implements destination.Sender.
func (d *catalogDestination) DeleteData(ctx context.Context, data *destination.Data) error {
	// Catalog API does not have a DELETE endpoint, so we use POST with a specific payload to indicate deletion.
	// DeleteData interface implementation is still provided to allow flexibility in the pipeline and
	// to enable potential future support for a DELETE endpoint without changing the pipeline logic.
	return d.handleRequest(ctx, http.MethodPost, data)
}

// handleRequest issues an HTTP call to the Catalog API using the provided method and payload.
func (d *catalogDestination) handleRequest(ctx context.Context, method string, data *destination.Data) error {
	body, err := json.Marshal(data)
	if err != nil {
		return handleError(err)
	}

	request, err := http.NewRequestWithContext(ctx, method, d.CatalogEndpoint, bytes.NewReader(body))
	if err != nil {
		return handleError(err)
	}

	request.Header.Set("User-Agent", userAgentString())
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if d.ACLContextHeader != "" {
		request.Header.Set(aclContextHeader, d.ACLContextHeader)
	}

	//nolint:contextcheck // need a new context because it will be used in token requests
	client, err := d.getClient(context.Background())
	if err != nil {
		return handleError(err)
	}

	resp, err := client.Do(request)
	if err != nil {
		return handleError(err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return handleError(errors.New("invalid credentials"))
	case http.StatusForbidden:
		return handleError(errors.New("insufficient permissions"))
	case http.StatusNotFound:
		return handleError(errors.New("integration registration not found"))
	case http.StatusNoContent:
		return nil
	default:
		decoder := json.NewDecoder(resp.Body)
		var respBody map[string]any
		if err := decoder.Decode(&respBody); err == nil {
			if message, ok := respBody["message"].(string); ok {
				return handleError(errors.New(message))
			}
		}

		return handleError(errors.New("unexpected error"))
	}
}

// userAgentString builds the User-Agent header consumed by the Catalog API.
func userAgentString() string {
	return info.AppName + "/" + info.Version
}

// handleError normalizes errors emitted by the Catalog destination.
func handleError(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}

	return &CatalogError{
		err: err,
	}
}

func (d *catalogDestination) getClient(ctx context.Context) (*http.Client, error) {
	client := d.client.Load()
	if client != nil {
		return client, nil
	}

	transport, err := NewTransport(ctx, d.AuthEndpoint, d.ClientID, d.ClientSecret, d.Issuer, d.DiscoveryPath, d.IssuerMetadata, d.TokenEndpoint, d.CustomScope, d.keys)
	if err != nil {
		return nil, err
	}

	client = &http.Client{Transport: transport}
	d.client.Store(client)
	return client, nil
}
