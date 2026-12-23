// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"context"
	"errors"
	"fmt"

	asset "cloud.google.com/go/asset/apiv1"
	"cloud.google.com/go/pubsub/v2"
	"golang.org/x/oauth2"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"
)

// errImpersonation reports that the impersonated credentials cannot be set up.
var errImpersonation = errors.New("cannot set up the impersonated credentials")

// newAssetClientFunc creates a Cloud Asset client, as asset.NewClient.
type newAssetClientFunc func(ctx context.Context, opts ...option.ClientOption) (*asset.Client, error)

// newPubSubClientFunc creates a Pub/Sub client of the project projectID, as pubsub.NewClient.
type newPubSubClientFunc func(ctx context.Context, projectID string, opts ...option.ClientOption) (*pubsub.Client, error)

// tokenSourceFunc creates the token source of impersonated credentials, as
// impersonate.CredentialsTokenSource; opts are the base credentials.
type tokenSourceFunc func(ctx context.Context, config impersonate.CredentialsConfig, opts ...option.ClientOption) (oauth2.TokenSource, error)

// credentials are the identity the Cloud Asset and Pub/Sub clients authenticate as. The zero value
// authenticates with Application Default Credentials.
type credentials struct {
	// method is the authentication method of the connection; empty is AuthMethodDefault.
	method string
	// serviceAccountKey is the JSON key of a service account: the identity of
	// AuthMethodServiceAccountKey, the optional base identity of AuthMethodImpersonation.
	serviceAccountKey []byte
	// configFile is the path of the external account configuration file of
	// AuthMethodExternalAccount.
	configFile string
	// targetServiceAccount, delegates and scopes are the impersonation of AuthMethodImpersonation.
	targetServiceAccount string
	delegates            []string
	scopes               []string
}

// String returns the authentication method only, so that the key never reaches a log or an error.
func (c credentials) String() string {
	return "credentials(" + c.method + ")"
}

// GoString returns the same as String.
func (c credentials) GoString() string {
	return c.String()
}

// clientOptions returns the options that authenticate a client of the Cloud Asset or Pub/Sub API
// with the credentials: none for Application Default Credentials, the key or the configuration
// file with its credential type, or the token source of the impersonated service account, created
// with newTokenSource over the key or Application Default Credentials. The error never quotes the
// key.
func (c credentials) clientOptions(ctx context.Context, newTokenSource tokenSourceFunc) ([]option.ClientOption, error) {
	switch c.method {
	case AuthMethodServiceAccountKey:
		return []option.ClientOption{option.WithAuthCredentialsJSON(option.ServiceAccount, c.serviceAccountKey)}, nil
	case AuthMethodExternalAccount:
		return []option.ClientOption{option.WithAuthCredentialsFile(option.ExternalAccount, c.configFile)}, nil
	case AuthMethodImpersonation:
		var base []option.ClientOption
		if len(c.serviceAccountKey) > 0 {
			base = append(base, option.WithAuthCredentialsJSON(option.ServiceAccount, c.serviceAccountKey))
		}
		tokenSource, err := newTokenSource(ctx, impersonate.CredentialsConfig{
			TargetPrincipal: c.targetServiceAccount,
			Delegates:       c.delegates,
			Scopes:          c.scopes,
		}, base...)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errImpersonation, err)
		}
		return []option.ClientOption{option.WithTokenSource(tokenSource)}, nil
	default:
		return nil, nil
	}
}
