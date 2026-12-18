// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"context"
	"errors"
	"testing"

	asset "cloud.google.com/go/asset/apiv1"
	"cloud.google.com/go/pubsub/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

var (
	errFakeClient      = errors.New("fake client not created")
	errFakeTokenSource = errors.New("fake token source not created")
)

// fakeTokenSource is a token source that never returns a token.
type fakeTokenSource struct{}

func (*fakeTokenSource) Token() (*oauth2.Token, error) {
	return nil, errFakeTokenSource
}

// tokenSourceRecorder is a tokenSourceFunc that records its calls and returns its token source.
type tokenSourceRecorder struct {
	tokenSource oauth2.TokenSource
	err         error

	calls  int
	config impersonate.CredentialsConfig
	opts   []option.ClientOption
}

func (r *tokenSourceRecorder) newTokenSource(_ context.Context, config impersonate.CredentialsConfig, opts ...option.ClientOption) (oauth2.TokenSource, error) {
	r.calls++
	r.config = config
	r.opts = opts
	if r.err != nil {
		return nil, r.err
	}
	return r.tokenSource, nil
}

// clientRecorder records the options the Cloud Asset and Pub/Sub clients are created with, and
// creates none.
type clientRecorder struct {
	assetCalls  int
	assetOpts   []option.ClientOption
	pubSubCalls int
	projectID   string
	pubSubOpts  []option.ClientOption
}

func (r *clientRecorder) newAssetClient(_ context.Context, opts ...option.ClientOption) (*asset.Client, error) {
	r.assetCalls++
	r.assetOpts = opts
	return nil, errFakeClient
}

func (r *clientRecorder) newPubSubClient(_ context.Context, projectID string, opts ...option.ClientOption) (*pubsub.Client, error) {
	r.pubSubCalls++
	r.projectID = projectID
	r.pubSubOpts = opts
	return nil, errFakeClient
}

// withFakeConstructors replaces the client and token source constructors of src with clients and
// tokenSource.
func withFakeConstructors(src *Source, clients *clientRecorder, tokenSource *tokenSourceRecorder) {
	src.a.newClient = clients.newAssetClient
	src.a.tokenSource = tokenSource.newTokenSource
	src.p.newClient = clients.newPubSubClient
	src.p.tokenSource = tokenSource.newTokenSource
}

func TestClientsGetTheOptionsOfTheMethod(t *testing.T) {
	t.Parallel()

	key := testServiceAccountKey(t)
	configFile := testExternalAccountFile(t, externalAccountFileType)
	tokenSource := &fakeTokenSource{}

	testCases := map[string]struct {
		cfg                    Config
		expectedOptions        []option.ClientOption
		expectedImpersonation  *impersonate.CredentialsConfig
		expectedBaseIdentities []option.ClientOption
	}{
		"default": {
			cfg: methodConfig(AuthMethodDefault),
		},
		"service-account-key": {
			cfg: func() Config {
				cfg := methodConfig(AuthMethodServiceAccountKey)
				cfg.Connection.Secrets.ServiceAccountKey = secretRef(t, key)
				return cfg
			}(),
			expectedOptions: []option.ClientOption{option.WithAuthCredentialsJSON(option.ServiceAccount, []byte(key))},
		},
		"external-account": {
			cfg: func() Config {
				cfg := methodConfig(AuthMethodExternalAccount)
				cfg.Connection.Parameters.ConfigFile = configFile
				return cfg
			}(),
			expectedOptions: []option.ClientOption{option.WithAuthCredentialsFile(option.ExternalAccount, configFile)},
		},
		"impersonation with application default credentials": {
			cfg: func() Config {
				cfg := methodConfig(AuthMethodImpersonation)
				cfg.Connection.Parameters.TargetServiceAccount = testServiceAccount
				return cfg
			}(),
			expectedOptions: []option.ClientOption{option.WithTokenSource(tokenSource)},
			expectedImpersonation: &impersonate.CredentialsConfig{
				TargetPrincipal: testServiceAccount,
				Scopes:          []string{CloudPlatformScope},
			},
		},
		"impersonation with a key": {
			cfg: func() Config {
				cfg := methodConfig(AuthMethodImpersonation)
				cfg.Connection.Parameters = ConnectionParameters{
					TargetServiceAccount: testServiceAccount,
					Delegates:            []string{testDelegate},
					Scopes:               []string{testScope},
				}
				cfg.Connection.Secrets.ServiceAccountKey = secretRef(t, key)
				return cfg
			}(),
			expectedOptions: []option.ClientOption{option.WithTokenSource(tokenSource)},
			expectedImpersonation: &impersonate.CredentialsConfig{
				TargetPrincipal: testServiceAccount,
				Delegates:       []string{testDelegate},
				Scopes:          []string{testScope},
			},
			expectedBaseIdentities: []option.ClientOption{option.WithAuthCredentialsJSON(option.ServiceAccount, []byte(key))},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, err := NewSource(tc.cfg)
			require.NoError(t, err)
			clients := &clientRecorder{}
			impersonation := &tokenSourceRecorder{tokenSource: tokenSource}
			withFakeConstructors(src, clients, impersonation)

			_, err = src.a.initAssetClient(t.Context())
			require.ErrorIs(t, err, errFakeClient)
			_, err = src.p.initPubSubClient(t.Context())
			require.ErrorIs(t, err, errFakeClient)

			assert.Equal(t, 1, clients.assetCalls)
			assert.Equal(t, 1, clients.pubSubCalls)
			assert.Equal(t, testProject, clients.projectID)
			assert.Equal(t, tc.expectedOptions, clients.assetOpts, "the Cloud Asset client options")
			assert.Equal(t, tc.expectedOptions, clients.pubSubOpts, "the Pub/Sub client gets the same options")

			if tc.expectedImpersonation == nil {
				assert.Zero(t, impersonation.calls, "no impersonation")
				return
			}
			assert.Equal(t, 2, impersonation.calls, "one token source per client")
			assert.Equal(t, *tc.expectedImpersonation, impersonation.config)
			assert.Equal(t, tc.expectedBaseIdentities, impersonation.opts, "the base identity")
		})
	}
}

func TestImpersonationFailure(t *testing.T) {
	t.Parallel()

	cfg := methodConfig(AuthMethodImpersonation)
	cfg.Connection.Parameters.TargetServiceAccount = testServiceAccount
	src, err := NewSource(cfg)
	require.NoError(t, err)
	clients := &clientRecorder{}
	withFakeConstructors(src, clients, &tokenSourceRecorder{err: errFakeTokenSource})

	_, err = src.a.initAssetClient(t.Context())
	require.ErrorIs(t, err, errImpersonation)
	require.ErrorIs(t, err, errFakeTokenSource)
	_, err = src.p.initPubSubClient(t.Context())
	require.ErrorIs(t, err, errImpersonation)
	assert.Zero(t, clients.assetCalls, "no client without its credentials")
	assert.Zero(t, clients.pubSubCalls, "no client without its credentials")
}

func TestClientsNeedTheirModeSettings(t *testing.T) {
	t.Parallel()

	src, err := NewSource(DefaultConfig())
	require.NoError(t, err)
	clients := &clientRecorder{}
	impersonation := &tokenSourceRecorder{}
	withFakeConstructors(src, clients, impersonation)

	err = src.StartSyncProcess(t.Context(), nil, make(chan<- source.Data))
	require.ErrorIs(t, err, ErrGCPSource)
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	require.EqualError(t, err, "gcp source: missing setting: /source/syncParent: required in sync mode")

	err = src.StartEventStream(t.Context(), nil, make(chan<- source.Data))
	require.ErrorIs(t, err, ErrGCPSource)
	require.ErrorIs(t, err, settings.ErrMissingSetting)
	require.EqualError(t, err, "gcp source: missing setting: /source/pubsub/project: required in run mode\n"+
		"missing setting: /source/pubsub/subscription: required in run mode")

	assert.Zero(t, clients.assetCalls)
	assert.Zero(t, clients.pubSubCalls)
	assert.Zero(t, impersonation.calls)
}

// TestLibrariesAcceptTheOptions creates real Cloud Asset and Pub/Sub clients with the options of
// the methods that need no Application Default Credentials, against an endpoint nobody listens on:
// creating a client reads the credentials but sends no request.
func TestLibrariesAcceptTheOptions(t *testing.T) {
	t.Parallel()

	key := testServiceAccountKey(t)
	configFile := testExternalAccountFile(t, externalAccountFileType)

	testCases := map[string]credentials{
		"service-account-key": {method: AuthMethodServiceAccountKey, serviceAccountKey: []byte(key)},
		"external-account":    {method: AuthMethodExternalAccount, configFile: configFile},
	}

	for name, creds := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts, err := creds.clientOptions(t.Context(), nil)
			require.NoError(t, err)
			opts = append(opts, option.WithEndpoint("127.0.0.1:1"))

			assetClient, err := asset.NewClient(t.Context(), opts...)
			require.NoError(t, err)
			require.NoError(t, assetClient.Close())

			pubSubClient, err := pubsub.NewClient(t.Context(), testProject, opts...)
			require.NoError(t, err)
			require.NoError(t, pubSubClient.Close())
		})
	}
}
