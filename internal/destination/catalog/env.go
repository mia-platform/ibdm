// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"

	"github.com/caarlos0/env/v11"
	"github.com/mia-platform/secret-go/secret"
)

var (
	errMissingClientID            = errors.New("MIA_CATALOG_CLIENT_ID is required when MIA_CATALOG_CLIENT_SECRET is set")
	errMissingClientSecret        = errors.New("MIA_CATALOG_CLIENT_SECRET is required when MIA_CATALOG_CLIENT_ID is set")
	errMissingClientIDForPrivKey  = errors.New("MIA_CATALOG_CLIENT_ID is required when MIA_CATALOG_PRIVATE_KEY is set")
	errPrivateKeyWithClientSecret = errors.New("MIA_CATALOG_PRIVATE_KEY cannot be used with MIA_CATALOG_CLIENT_SECRET")
	errMissingIssuerConfig        = errors.New("private-key JWT authentication requires one of MIA_CATALOG_ISSUER, MIA_CATALOG_ISSUER_METADATA or MIA_CATALOG_TOKEN_ENDPOINT")
)

// envConfig holds the settings of the Catalog destination read from the environment.
type envConfig struct {
	// CatalogEndpoint is the URL of the Catalog API that receives the items.
	CatalogEndpoint string `env:"MIA_CATALOG_ENDPOINT,required"`
	// ClientID is the OAuth2 client identifier used for either the client-credentials flow (with
	// MIA_CATALOG_CLIENT_SECRET) or private-key JWT authentication (with MIA_CATALOG_PRIVATE_KEY_PATH).
	ClientID string `env:"MIA_CATALOG_CLIENT_ID"`
	// ClientSecret is the OAuth2 client secret used together with MIA_CATALOG_CLIENT_ID for the
	// client-credentials flow. It cannot be combined with MIA_CATALOG_PRIVATE_KEY_PATH.
	ClientSecret string `env:"MIA_CATALOG_CLIENT_SECRET"`
	// PrivateKeyPath is the filesystem path to the private key used for private-key JWT
	// authentication together with MIA_CATALOG_CLIENT_ID.
	PrivateKeyPath string `env:"MIA_CATALOG_PRIVATE_KEY_PATH"`
	// AuthEndpoint is the token endpoint used by the client-credentials flow. When unset it defaults
	// to the host of MIA_CATALOG_ENDPOINT with the /oauth/token path.
	AuthEndpoint string `env:"MIA_CATALOG_AUTH_ENDPOINT"`
	// Issuer is the OIDC issuer URL used as the discovery base and expected issuer for private-key
	// JWT authentication.
	Issuer string `env:"MIA_CATALOG_ISSUER"`
	// IssuerMetadata, when set, is fetched verbatim as the OIDC discovery document instead of the
	// URL derived from MIA_CATALOG_ISSUER, for private-key JWT authentication.
	IssuerMetadata string `env:"MIA_CATALOG_ISSUER_METADATA"`
	// TokenEndpoint, when set, is used directly as the token endpoint for private-key JWT
	// authentication, skipping OIDC discovery entirely.
	TokenEndpoint string `env:"MIA_CATALOG_TOKEN_ENDPOINT"`
	// CustomScope, when set, is used as the scope for private-key JWT authentication.
	CustomScope string `env:"MIA_CATALOG_CUSTOM_SCOPE"`
	// CustomKeyID is the key ID (kid) of the private key; when empty it is derived from the key.
	CustomKeyID string `env:"CUSTOM_KEY_ID"`
	// DiscoveryPath is the path of the OIDC discovery document under MIA_CATALOG_ISSUER. Its "/"
	// separated segments are taken literally, and "." or ".." segments are rejected.
	DiscoveryPath string `env:"OIDC_DISCOVERY_PATH" envDefault:".well-known/openid-configuration"`
}

// ConfigFromEnv reads the configuration of the Catalog destination from the MIA_CATALOG_*,
// CUSTOM_KEY_ID and OIDC_DISCOVERY_PATH environment variables. The authentication method follows
// from the variables that are set: private-key JWT with MIA_CATALOG_PRIVATE_KEY_PATH, whose file
// it reads, the client credentials flow with MIA_CATALOG_CLIENT_ID and MIA_CATALOG_CLIENT_SECRET,
// none otherwise. Every error is a *CatalogError naming the variables.
func ConfigFromEnv() (Config, error) {
	vars := new(envConfig)
	if err := env.Parse(vars); err != nil {
		var parseErr env.AggregateError
		if errors.As(err, &parseErr) {
			err = parseErr.Errors[0]
		}
		return Config{}, handleError(err)
	}

	if _, err := url.Parse(vars.CatalogEndpoint); err != nil {
		return Config{}, handleError(fmt.Errorf("invalid MIA_CATALOG_ENDPOINT: %w", err))
	}
	if err := vars.validateAuth(); err != nil {
		return Config{}, handleError(err)
	}

	var privateKey []byte
	if len(vars.PrivateKeyPath) > 0 {
		var err error
		if privateKey, err = os.ReadFile(vars.PrivateKeyPath); err != nil {
			return Config{}, handleError(fmt.Errorf("cannot read private key from %q: %w", vars.PrivateKeyPath, err))
		}
	}

	if err := vars.validateURLs(); err != nil {
		return Config{}, handleError(err)
	}

	cfg, err := vars.toConfig(privateKey)
	if err != nil {
		return Config{}, handleError(err)
	}
	return cfg, nil
}

// validateAuth ensures that the configured authentication method has all of its required
// environment variables set.
func (v *envConfig) validateAuth() error {
	hasClientID := len(v.ClientID) > 0
	hasClientSecret := len(v.ClientSecret) > 0
	hasPrivateKey := len(v.PrivateKeyPath) > 0

	switch {
	case hasPrivateKey:
		return v.validatePrivateKeyAuth()
	case hasClientID && !hasClientSecret:
		return errMissingClientSecret
	case hasClientSecret && !hasClientID:
		return errMissingClientID
	}

	return nil
}

// validatePrivateKeyAuth validates the environment variables required by the private-key JWT
// authentication method. It assumes MIA_CATALOG_PRIVATE_KEY_PATH is set.
func (v *envConfig) validatePrivateKeyAuth() error {
	hasIssuerSource := len(v.Issuer) > 0 || len(v.IssuerMetadata) > 0 || len(v.TokenEndpoint) > 0

	switch {
	case len(v.ClientSecret) > 0:
		return errPrivateKeyWithClientSecret
	case len(v.ClientID) == 0:
		return errMissingClientIDForPrivKey
	case !hasIssuerSource:
		return errMissingIssuerConfig
	}

	return nil
}

// validateURLs checks that the URL variables that are set parse.
func (v *envConfig) validateURLs() error {
	for _, variable := range []struct{ name, value string }{
		{"MIA_CATALOG_AUTH_ENDPOINT", v.AuthEndpoint},
		{"MIA_CATALOG_ISSUER", v.Issuer},
		{"MIA_CATALOG_ISSUER_METADATA", v.IssuerMetadata},
		{"MIA_CATALOG_TOKEN_ENDPOINT", v.TokenEndpoint},
	} {
		if len(variable.value) == 0 {
			continue
		}
		if _, err := url.Parse(variable.value); err != nil {
			return fmt.Errorf("invalid %s: %w", variable.name, err)
		}
	}
	return nil
}

// toConfig returns the Config the variables describe, with the fields of the authentication method
// they select. privateKey is the content of the private key file, if any.
func (v *envConfig) toConfig(privateKey []byte) (Config, error) {
	cfg := DefaultConfig()
	cfg.Endpoint = v.CatalogEndpoint

	switch {
	case len(v.PrivateKeyPath) > 0:
		key, err := literalSecret(string(privateKey))
		if err != nil {
			return Config{}, err
		}
		cfg.Auth = Auth{
			Method:         AuthMethodPrivateKeyJWT,
			ClientID:       v.ClientID,
			PrivateKey:     key,
			KeyID:          v.CustomKeyID,
			TokenEndpoint:  v.TokenEndpoint,
			Issuer:         v.Issuer,
			IssuerMetadata: v.IssuerMetadata,
			Scope:          v.CustomScope,
			DiscoveryPath:  v.DiscoveryPath,
		}
	case len(v.ClientID) > 0:
		clientSecret, err := literalSecret(v.ClientSecret)
		if err != nil {
			return Config{}, err
		}
		cfg.Auth.Method = AuthMethodClientCredentials
		cfg.Auth.ClientID = v.ClientID
		cfg.Auth.ClientSecret = clientSecret
		cfg.Auth.TokenEndpoint = v.AuthEndpoint
	}
	return cfg, nil
}

// literalSecret returns a secret.Ref holding value, as a plain string in a configuration document
// decodes to.
func literalSecret(value string) (secret.Ref, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return secret.Ref{}, err
	}
	var ref secret.Ref
	if err := json.Unmarshal(data, &ref); err != nil {
		return secret.Ref{}, err
	}
	return ref, nil
}
