// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

// allModes are the modes Validate is checked in.
var allModes = []settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun}

func TestDefaultConfig(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Config{Connection: Connection{AuthMethod: AuthMethodDefault}}, DefaultConfig())
}

func TestConfigFromDocument(t *testing.T) {
	t.Parallel()

	key := testServiceAccountKey(t)
	configFile := testExternalAccountFile(t, externalAccountFileType)
	settingsBlock := `"syncParent": "` + testSyncParent + `", "pubsub": {"project": "` + testProject + `", "subscription": "` + testSubscription + `"}`

	testCases := map[string]struct {
		document            string
		expectedCredentials credentials
	}{
		"no connection": {
			document:            `{` + settingsBlock + `}`,
			expectedCredentials: credentials{method: AuthMethodDefault},
		},
		"default": {
			document:            `{"connection": {"authMethod": "default"}, ` + settingsBlock + `}`,
			expectedCredentials: credentials{method: AuthMethodDefault},
		},
		"service-account-key": {
			document: `{"connection": {"authMethod": "service-account-key", "secrets": {"service-account-key": ` + jsonString(t, key) + `}}, ` + settingsBlock + `}`,
			expectedCredentials: credentials{
				method:            AuthMethodServiceAccountKey,
				serviceAccountKey: []byte(key),
			},
		},
		"external-account": {
			document: `{"connection": {"authMethod": "external-account", "parameters": {"config-file": ` + jsonString(t, configFile) + `}}, ` + settingsBlock + `}`,
			expectedCredentials: credentials{
				method:     AuthMethodExternalAccount,
				configFile: configFile,
			},
		},
		"impersonation with application default credentials": {
			document: `{"connection": {"authMethod": "impersonation", "parameters": {"target-service-account": "` + testServiceAccount + `"}}, ` + settingsBlock + `}`,
			expectedCredentials: credentials{
				method:               AuthMethodImpersonation,
				targetServiceAccount: testServiceAccount,
				scopes:               []string{CloudPlatformScope},
			},
		},
		"impersonation with every parameter and a key": {
			document: `{"connection": {"authMethod": "impersonation",
				"parameters": {"target-service-account": "` + testServiceAccount + `", "delegates": ["` + testDelegate + `"], "scopes": ["` + testScope + `"]},
				"secrets": {"service-account-key": ` + jsonString(t, key) + `}}, ` + settingsBlock + `}`,
			expectedCredentials: credentials{
				method:               AuthMethodImpersonation,
				serviceAccountKey:    []byte(key),
				targetServiceAccount: testServiceAccount,
				delegates:            []string{testDelegate},
				scopes:               []string{testScope},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := decodeConfig(t, tc.document)
			for _, mode := range allModes {
				require.NoError(t, cfg.Validate(mode), "mode %q", mode)
			}

			resolved := cfg.resolve()
			assert.Equal(t, tc.expectedCredentials, resolved.credentials)
			assert.Equal(t, assetSettings{Parent: testSyncParent}, resolved.asset)
			assert.Equal(t, pubSubSettings{ProjectID: testProject, SubscriptionID: testSubscription}, resolved.pubSub)
		})
	}
}

func TestResolveMissingModeSettings(t *testing.T) {
	t.Parallel()

	resolved := DefaultConfig().resolve()
	require.EqualError(t, resolved.asset.syncError, "missing setting: /source/syncParent: required in sync mode")
	require.ErrorIs(t, resolved.asset.syncError, settings.ErrMissingSetting)
	require.EqualError(t, resolved.pubSub.streamError, "missing setting: /source/pubsub/project: required in run mode\n"+
		"missing setting: /source/pubsub/subscription: required in run mode")
	require.ErrorIs(t, resolved.pubSub.streamError, settings.ErrMissingSetting)

	resolved = Config{Connection: Connection{AuthMethod: AuthMethodDefault}, Pubsub: PubSubConfig{Project: testProject}}.resolve()
	require.EqualError(t, resolved.pubSub.streamError, "missing setting: /source/pubsub/subscription: required in run mode")
}

func TestValidate(t *testing.T) {
	t.Parallel()

	key := testServiceAccountKey(t)
	notServiceAccountKey := testCredentialsJSON(t, "authorized_user")
	configFile := testExternalAccountFile(t, externalAccountFileType)
	serviceAccountFile := testExternalAccountFile(t, serviceAccountKeyType)
	notJSONFile := writeTestFile(t, "my-configuration")

	withKey := func(cfg Config, value string) Config {
		cfg.Connection.Secrets.ServiceAccountKey = secretRef(t, value)
		return cfg
	}
	withParameters := func(cfg Config, parameters ConnectionParameters) Config {
		cfg.Connection.Parameters = parameters
		return cfg
	}
	otherParameters := ConnectionParameters{
		ConfigFile:           configFile,
		TargetServiceAccount: testServiceAccount,
		Delegates:            []string{testDelegate},
		Scopes:               []string{testScope},
	}

	testCases := map[string]struct {
		cfg             Config
		mode            settings.Mode
		expectedMissing []string
		expectedInvalid []string
	}{
		"unknown method": {
			cfg:             methodConfig("workload-identity"),
			expectedInvalid: []string{"/source/connection/authMethod: must be one of default, service-account-key, external-account or impersonation"},
		},
		"empty method": {
			cfg:             methodConfig(""),
			expectedInvalid: []string{"/source/connection/authMethod: must be one of default, service-account-key, external-account or impersonation"},
		},
		"default with the fields of the other methods": {
			cfg: withKey(withParameters(methodConfig(AuthMethodDefault), otherParameters), key),
			expectedInvalid: []string{
				"/source/connection/parameters/config-file: not allowed",
				"/source/connection/parameters/target-service-account: not allowed",
				"/source/connection/parameters/delegates: not allowed",
				"/source/connection/parameters/scopes: not allowed",
				"/source/connection/secrets/service-account-key: not allowed",
			},
		},
		"service-account-key without a key": {
			cfg:             methodConfig(AuthMethodServiceAccountKey),
			expectedMissing: []string{"/source/connection/secrets/service-account-key: required"},
		},
		"service-account-key with a key that is not JSON": {
			cfg:             withKey(methodConfig(AuthMethodServiceAccountKey), "my-key"),
			expectedInvalid: []string{"/source/connection/secrets/service-account-key: not valid JSON"},
		},
		"service-account-key with a JSON array": {
			cfg:             withKey(methodConfig(AuthMethodServiceAccountKey), `["service_account"]`),
			expectedInvalid: []string{"/source/connection/secrets/service-account-key: not valid JSON"},
		},
		"service-account-key with a key that is not of a service account": {
			cfg:             withKey(methodConfig(AuthMethodServiceAccountKey), notServiceAccountKey),
			expectedInvalid: []string{"/source/connection/secrets/service-account-key: must be a service account key"},
		},
		"service-account-key with a type that is not a string": {
			cfg:             withKey(methodConfig(AuthMethodServiceAccountKey), `{"type": 1}`),
			expectedInvalid: []string{"/source/connection/secrets/service-account-key: must be a service account key"},
		},
		"service-account-key with the parameters of the other methods": {
			cfg: withKey(withParameters(methodConfig(AuthMethodServiceAccountKey), otherParameters), key),
			expectedInvalid: []string{
				"/source/connection/parameters/config-file: not allowed",
				"/source/connection/parameters/target-service-account: not allowed",
				"/source/connection/parameters/delegates: not allowed",
				"/source/connection/parameters/scopes: not allowed",
			},
		},
		"external-account without a configuration file": {
			cfg:             methodConfig(AuthMethodExternalAccount),
			expectedMissing: []string{"/source/connection/parameters/config-file: required"},
		},
		"external-account with a relative configuration file": {
			cfg:             withParameters(methodConfig(AuthMethodExternalAccount), ConnectionParameters{ConfigFile: filepath.Join("config", "credentials.json")}),
			expectedInvalid: []string{"/source/connection/parameters/config-file: must be an absolute path"},
		},
		"external-account with a missing configuration file": {
			cfg:             withParameters(methodConfig(AuthMethodExternalAccount), ConnectionParameters{ConfigFile: filepath.Join(t.TempDir(), "missing.json")}),
			expectedInvalid: []string{"/source/connection/parameters/config-file: cannot be read"},
		},
		"external-account with a configuration file that is not JSON": {
			cfg:             withParameters(methodConfig(AuthMethodExternalAccount), ConnectionParameters{ConfigFile: notJSONFile}),
			expectedInvalid: []string{"/source/connection/parameters/config-file: not valid JSON"},
		},
		"external-account with a service account key file": {
			cfg:             withParameters(methodConfig(AuthMethodExternalAccount), ConnectionParameters{ConfigFile: serviceAccountFile}),
			expectedInvalid: []string{"/source/connection/parameters/config-file: must be an external account configuration"},
		},
		"external-account with the fields of the other methods": {
			cfg: withKey(withParameters(methodConfig(AuthMethodExternalAccount), otherParameters), key),
			expectedInvalid: []string{
				"/source/connection/parameters/target-service-account: not allowed",
				"/source/connection/parameters/delegates: not allowed",
				"/source/connection/parameters/scopes: not allowed",
				"/source/connection/secrets/service-account-key: not allowed",
			},
		},
		"impersonation without a target": {
			cfg:             methodConfig(AuthMethodImpersonation),
			expectedMissing: []string{"/source/connection/parameters/target-service-account: required"},
		},
		"impersonation with a base key that is not of a service account": {
			cfg:             withKey(withParameters(methodConfig(AuthMethodImpersonation), ConnectionParameters{TargetServiceAccount: testServiceAccount}), notServiceAccountKey),
			expectedInvalid: []string{"/source/connection/secrets/service-account-key: must be a service account key"},
		},
		"impersonation with the parameter of external-account": {
			cfg:             withParameters(methodConfig(AuthMethodImpersonation), otherParameters),
			expectedInvalid: []string{"/source/connection/parameters/config-file: not allowed"},
		},
		"sync parent of another resource": {
			cfg: func() Config {
				cfg := methodConfig(AuthMethodDefault)
				cfg.SyncParent = "my-project"
				return cfg
			}(),
			expectedInvalid: []string{"/source/syncParent: must start with organizations/, projects/ or folders/"},
		},
		"sync without a sync parent": {
			cfg: func() Config {
				cfg := methodConfig(AuthMethodDefault)
				cfg.SyncParent = ""
				return cfg
			}(),
			mode:            settings.ModeSync,
			expectedMissing: []string{"/source/syncParent: required in sync mode"},
		},
		"run without a subscription": {
			cfg:  DefaultConfig(),
			mode: settings.ModeRun,
			expectedMissing: []string{
				"/source/pubsub/project: required in run mode",
				"/source/pubsub/subscription: required in run mode",
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.cfg.Validate(tc.mode)
			require.Error(t, err)

			var messages []string
			for _, joined := range err.(interface{ Unwrap() []error }).Unwrap() {
				var fieldErr settings.FieldError
				require.ErrorAs(t, joined, &fieldErr)
				messages = append(messages, fieldErr.Error())
				if slices.Contains(tc.expectedMissing, fieldErr.Error()) {
					assert.ErrorIs(t, joined, settings.ErrMissingSetting, fieldErr.Error())
				} else {
					assert.ErrorIs(t, joined, settings.ErrInvalidSetting, fieldErr.Error())
				}
			}
			assert.ElementsMatch(t, append(slices.Clone(tc.expectedMissing), tc.expectedInvalid...), messages)
			assert.NotContains(t, err.Error(), "PRIVATE KEY", "a key is never quoted")
			assert.NotContains(t, err.Error(), testServiceAccount, "a value is never quoted")
		})
	}
}

func TestValidateModeRules(t *testing.T) {
	t.Parallel()

	runOnly := DefaultConfig()
	runOnly.Pubsub = PubSubConfig{Project: testProject, Subscription: testSubscription}
	require.NoError(t, runOnly.Validate(settings.ModeNone))
	require.NoError(t, runOnly.Validate(settings.ModeRun), "run mode needs no sync parent")
	require.Error(t, runOnly.Validate(settings.ModeSync))

	syncOnly := DefaultConfig()
	syncOnly.SyncParent = "folders/123456789"
	require.NoError(t, syncOnly.Validate(settings.ModeNone))
	require.NoError(t, syncOnly.Validate(settings.ModeSync), "sync mode needs no subscription")
	require.Error(t, syncOnly.Validate(settings.ModeRun))
}

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("valid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := methodConfig(AuthMethodServiceAccountKey)
		cfg.Connection.Secrets.ServiceAccountKey = secretRef(t, testServiceAccountKey(t))

		src, err := NewSource(cfg)
		require.NoError(t, err)
		assert.Equal(t, cfg.resolve().credentials, src.a.credentials)
		assert.Equal(t, src.a.credentials, src.p.credentials, "both clients authenticate the same way")
		assert.Equal(t, testSyncParent, src.a.settings.Parent)
		assert.Equal(t, testProject, src.p.settings.ProjectID)
		assert.Equal(t, testSubscription, src.p.settings.SubscriptionID)
		assert.NotNil(t, src.a.newClient)
		assert.NotNil(t, src.p.newClient)
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := methodConfig(AuthMethodServiceAccountKey)
		cfg.Connection.Secrets.ServiceAccountKey = secretRef(t, "my-key")

		src, err := NewSource(cfg)
		require.ErrorIs(t, err, ErrGCPSource)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		require.EqualError(t, err, "gcp source: invalid setting: /source/connection/secrets/service-account-key: not valid JSON")
		assert.Nil(t, src)
	})

	t.Run("a configuration without mode settings", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(DefaultConfig())
		require.NoError(t, err, "the sync parent and the subscription are checked when they are needed")
		assert.NotNil(t, src)
	})
}

func TestCredentialsAreNotPrinted(t *testing.T) {
	t.Parallel()

	key := testServiceAccountKey(t)
	creds := credentials{method: AuthMethodServiceAccountKey, serviceAccountKey: []byte(key)}
	assert.Equal(t, "credentials(service-account-key)", creds.String())
	assert.Equal(t, "credentials(service-account-key)", creds.GoString())
}
