// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jwk

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lestrrat-go/jwx/v3/jwk"
)

// ErrNotPrivateKey is returned by LoadKeys when the PEM data parses to a key that is not the private
// key of an asymmetric key pair, such as a public key or a certificate.
var ErrNotPrivateKey = errors.New("the PEM data holds no private key")

// Keys holds the private key used to sign JWT assertions and the corresponding public JWKS
// document, derived from it by LoadKeys.
type Keys struct {
	// PrivateKey is used to sign the JWT assertion sent to the token endpoint.
	PrivateKey jwk.Key
	// JWKSBytes is the JSON-serialized public JWK set matching PrivateKey.
	JWKSBytes []byte
}

// LoadKeys parses the PEM private key in pemBytes, builds the corresponding public JWKS, and
// returns the result. A non-empty keyID is used as the key ID (kid) of both the public and the
// private key; otherwise a key ID is derived from the key material. A malformed PEM or a
// serialization error is returned as an error; PEM data holding a public key or a certificate is
// refused with ErrNotPrivateKey.
func LoadKeys(pemBytes []byte, keyID string) (*Keys, error) {
	privateKey, err := jwk.ParseKey(pemBytes, jwk.WithPEM(true))
	if err != nil {
		return nil, fmt.Errorf("cannot parse private key PEM: %w", err)
	}
	if isPrivate, err := jwk.IsPrivateKey(privateKey); err != nil || !isPrivate {
		return nil, ErrNotPrivateKey
	}

	publicKey, err := jwk.PublicKeyOf(privateKey)
	if err != nil {
		return nil, fmt.Errorf("cannot derive public key from private key: %w", err)
	}

	if err := publicKey.Set(jwk.KeyUsageKey, "sig"); err != nil {
		return nil, fmt.Errorf("cannot set key usage on public key: %w", err)
	}

	// Use the operator-provided key ID when set, otherwise derive one automatically from the key.
	if len(keyID) > 0 {
		if err := publicKey.Set(jwk.KeyIDKey, keyID); err != nil {
			return nil, fmt.Errorf("cannot set custom key ID on public key: %w", err)
		}
	} else if err := jwk.AssignKeyID(publicKey); err != nil {
		return nil, fmt.Errorf("cannot assign key ID to public key: %w", err)
	}

	kid, _ := publicKey.KeyID()
	if err := privateKey.Set(jwk.KeyIDKey, kid); err != nil {
		return nil, fmt.Errorf("cannot set key ID on private key: %w", err)
	}

	set := jwk.NewSet()
	if err := set.AddKey(publicKey); err != nil {
		return nil, fmt.Errorf("cannot add public key to JWK set: %w", err)
	}

	jwksBytes, err := json.Marshal(set)
	if err != nil {
		return nil, fmt.Errorf("cannot serialize JWKS to JSON: %w", err)
	}

	return &Keys{
		PrivateKey: privateKey,
		JWKSBytes:  jwksBytes,
	}, nil
}
