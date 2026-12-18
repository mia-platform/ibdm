// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source/gcp"
)

const (
	gcpServiceAccount = "sa@my-project.iam.gserviceaccount.com"
	gcpDelegate       = "delegate@my-project.iam.gserviceaccount.com"
	gcpSyncParent     = "organizations/123456789"
	gcpReadOnlyScope  = "https://www.googleapis.com/auth/cloud-platform.read-only"
)

// gcpSettings is the sync parent and Pub/Sub subscription of a gcp source block valid in every
// mode.
const gcpSettings = `"syncParent": "` + gcpSyncParent + `", "pubsub": {"project": "my-project", "subscription": "my-subscription"}`

// gcpDocument returns a document of the gcp integration whose source block holds the fields
// fields.
func gcpDocument(fields string) string {
	if fields != "" {
		fields = ", " + fields
	}
	return `{
  "version": 1,
  "source": {"type": "gcp"` + fields + `},
  "destination": {"type": "stdout"}
}`
}

// gcpConnection returns a gcp connection field with the authentication method method, the
// parameters parameters and the secrets secrets.
func gcpConnection(method, parameters, secrets string) string {
	return `"connection": {"authMethod": "` + method + `", "parameters": ` + parameters + `, "secrets": ` + secrets + `}`
}

// gcpCredentialsJSON returns the JSON credentials of a fictional service account whose type field
// is fileType, with a private key generated for the test.
func gcpCredentialsJSON(t *testing.T, fileType string) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	data, err := json.Marshal(map[string]string{
		"type":         fileType,
		"project_id":   "my-project",
		"client_email": gcpServiceAccount,
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	require.NoError(t, err)
	return string(data)
}

// gcpExternalAccountFile writes an external account configuration file of a fictional workload
// identity pool whose type field is fileType, and returns its path.
func gcpExternalAccountFile(t *testing.T, fileType string) string {
	t.Helper()

	data, err := json.Marshal(map[string]any{
		"type":               fileType,
		"audience":           "//iam.googleapis.com/projects/123456789/locations/global/workloadIdentityPools/my-pool/providers/my-provider",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url":          "https://sts.googleapis.com/v1/token",
		"credential_source":  map[string]string{"file": "/var/run/my-token"},
	})
	require.NoError(t, err)
	return secretFile(t, "credentials.json", string(data))
}

// gcpJSON returns value as a JSON string literal.
func gcpJSON(t *testing.T, value string) string {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

func TestLoadGCPDocument(t *testing.T) {
	t.Parallel()

	key := gcpCredentialsJSON(t, "service_account")
	keyPath := secretFile(t, "service-account-key", key)
	configFile := gcpExternalAccountFile(t, "external_account")

	testCases := map[string]struct {
		connection string
		check      func(t *testing.T, connection gcp.Connection)
	}{
		"no connection": {
			check: func(t *testing.T, connection gcp.Connection) {
				t.Helper()
				assert.Equal(t, gcp.AuthMethodDefault, connection.AuthMethod)
				assert.Zero(t, connection.Parameters)
				assert.True(t, connection.Secrets.ServiceAccountKey.IsZero())
			},
		},
		"default": {
			connection: `"connection": {"name": "my-connection", "authMethod": "default"}`,
			check: func(t *testing.T, connection gcp.Connection) {
				t.Helper()
				assert.Equal(t, gcp.AuthMethodDefault, connection.AuthMethod)
				assert.Equal(t, "my-connection", connection.Name)
			},
		},
		"service-account-key": {
			connection: gcpConnection("service-account-key", `{}`, `{"service-account-key": `+fileSecret(keyPath)+`}`),
			check: func(t *testing.T, connection gcp.Connection) {
				t.Helper()
				assert.Equal(t, gcp.AuthMethodServiceAccountKey, connection.AuthMethod)
				assert.Equal(t, key, connection.Secrets.ServiceAccountKey.Read())
			},
		},
		"external-account": {
			connection: `"connection": {"authMethod": "external-account", "parameters": {"config-file": ` + gcpJSON(t, configFile) + `}}`,
			check: func(t *testing.T, connection gcp.Connection) {
				t.Helper()
				assert.Equal(t, gcp.AuthMethodExternalAccount, connection.AuthMethod)
				assert.Equal(t, configFile, connection.Parameters.ConfigFile)
				assert.True(t, connection.Secrets.ServiceAccountKey.IsZero())
			},
		},
		"impersonation with application default credentials": {
			connection: `"connection": {"authMethod": "impersonation", "parameters": {"target-service-account": "` + gcpServiceAccount + `"}}`,
			check: func(t *testing.T, connection gcp.Connection) {
				t.Helper()
				assert.Equal(t, gcp.AuthMethodImpersonation, connection.AuthMethod)
				assert.Equal(t, gcpServiceAccount, connection.Parameters.TargetServiceAccount)
				assert.Empty(t, connection.Parameters.Delegates)
				assert.Empty(t, connection.Parameters.Scopes, "the default scope is applied when the clients are created")
				assert.True(t, connection.Secrets.ServiceAccountKey.IsZero())
			},
		},
		"impersonation with every field": {
			connection: gcpConnection("impersonation",
				`{"target-service-account": "`+gcpServiceAccount+`", "delegates": ["`+gcpDelegate+`"], "scopes": ["`+gcpReadOnlyScope+`"]}`,
				`{"service-account-key": `+fileSecret(keyPath)+`}`),
			check: func(t *testing.T, connection gcp.Connection) {
				t.Helper()
				assert.Equal(t, gcp.AuthMethodImpersonation, connection.AuthMethod)
				assert.Equal(t, gcpServiceAccount, connection.Parameters.TargetServiceAccount)
				assert.Equal(t, []string{gcpDelegate}, connection.Parameters.Delegates)
				assert.Equal(t, []string{gcpReadOnlyScope}, connection.Parameters.Scopes)
				assert.Equal(t, key, connection.Secrets.ServiceAccountKey.Read())
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fields := gcpSettings
			if tc.connection != "" {
				fields = tc.connection + ", " + fields
			}
			for _, mode := range []settings.Mode{settings.ModeSync, settings.ModeRun} {
				loaded, err := Load(strings.NewReader(gcpDocument(fields)), LoadOptions{Mode: mode})
				require.NoError(t, err, "mode %q", mode)
				assert.Equal(t, "gcp", loaded.Integration.Name)
				assert.Empty(t, loaded.Warnings)

				cfg, ok := loaded.Source.(*gcp.Config)
				require.True(t, ok, "the source block decodes into the configuration of the integration")
				assert.Equal(t, gcpSyncParent, cfg.SyncParent)
				assert.Equal(t, gcp.PubSubConfig{Project: "my-project", Subscription: "my-subscription"}, cfg.Pubsub)
				tc.check(t, cfg.Connection)

				src, err := loaded.Integration.New(t.Context(), loaded.Source)
				require.NoError(t, err)
				assert.IsType(t, &gcp.Source{}, src)
			}
		})
	}
}

func TestLoadGCPDocumentPerMode(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		document string
		mode     settings.Mode
	}{
		"sync needs no subscription": {
			document: gcpDocument(`"syncParent": "projects/my-project"`),
			mode:     settings.ModeSync,
		},
		"run needs no sync parent": {
			document: gcpDocument(`"pubsub": {"project": "my-project", "subscription": "my-subscription"}`),
			mode:     settings.ModeRun,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			loaded, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.NoError(t, err)
			assert.Empty(t, loaded.Warnings)

			src, err := loaded.Integration.New(t.Context(), loaded.Source)
			require.NoError(t, err)
			assert.IsType(t, &gcp.Source{}, src)
		})
	}
}

func TestLoadGCPDocumentDefaults(t *testing.T) {
	t.Parallel()

	loaded, err := Load(strings.NewReader(gcpDocument("")), LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Warning{
		{Mode: settings.ModeSync, Message: "missing setting: /source/syncParent: required in sync mode"},
		{Mode: settings.ModeRun, Message: "missing setting: /source/pubsub/project: required in run mode"},
		{Mode: settings.ModeRun, Message: "missing setting: /source/pubsub/subscription: required in run mode"},
	}, loaded.Warnings, "without a mode, the rules of each mode are warnings")

	cfg, ok := loaded.Source.(*gcp.Config)
	require.True(t, ok)
	assert.Equal(t, gcp.DefaultConfig(), *cfg)

	src, err := loaded.Integration.New(t.Context(), loaded.Source)
	require.NoError(t, err)
	assert.IsType(t, &gcp.Source{}, src)
}

func TestLoadGCPDocumentErrors(t *testing.T) {
	t.Parallel()

	key := gcpCredentialsJSON(t, "service_account")
	keyPath := secretFile(t, "service-account-key", key)
	userCredentials := gcpCredentialsJSON(t, "authorized_user")
	configFile := gcpExternalAccountFile(t, "external_account")
	keyFile := gcpExternalAccountFile(t, "service_account")
	keySecret := `{"service-account-key": ` + fileSecret(keyPath) + `}`
	impersonationParameters := `{"target-service-account": "` + gcpServiceAccount + `", "delegates": ["` + gcpDelegate + `"], "scopes": ["` + gcpReadOnlyScope + `"]}`

	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"unknown method": {
			document: gcpDocument(gcpConnection("workload-identity", `{"token-file": "/var/run/my-token"}`, `{}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be one of 'default', 'service-account-key', 'external-account', 'impersonation'"},
				{Path: "/source/connection/parameters/token-file", Message: "unknown field"},
			},
		},
		"connection without a method": {
			document: gcpDocument(`"connection": {}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "required"},
			},
		},
		"default with the fields of the other methods": {
			document: gcpDocument(`"connection": {"authMethod": "default", "parameters": ` + impersonationParameters + `, "secrets": ` + keySecret + `}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/delegates", Message: "not allowed"},
				{Path: "/source/connection/parameters/scopes", Message: "not allowed"},
				{Path: "/source/connection/parameters/target-service-account", Message: "not allowed"},
				{Path: "/source/connection/secrets/service-account-key", Message: "not allowed"},
			},
		},
		"service-account-key without secrets": {
			document: gcpDocument(`"connection": {"authMethod": "service-account-key"}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets", Message: "required"},
			},
		},
		"service-account-key with the parameters of the other methods": {
			document: gcpDocument(gcpConnection("service-account-key", `{"config-file": `+gcpJSON(t, configFile)+`, "target-service-account": "`+gcpServiceAccount+`"}`, keySecret)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/config-file", Message: "not allowed"},
				{Path: "/source/connection/parameters/target-service-account", Message: "not allowed"},
			},
		},
		"service-account-key with an empty key": {
			document: gcpDocument(gcpConnection("service-account-key", `{}`, `{"service-account-key": ""}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/service-account-key", Message: "required"},
			},
		},
		"service-account-key with a key that is not JSON": {
			document: gcpDocument(gcpConnection("service-account-key", `{}`, `{"service-account-key": "`+testKeyValue+`"}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/service-account-key", Message: "not valid JSON"},
			},
		},
		"service-account-key with credentials that are not a service account key": {
			document: gcpDocument(gcpConnection("service-account-key", `{}`, `{"service-account-key": `+gcpJSON(t, userCredentials)+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/service-account-key", Message: "must be a service account key"},
			},
		},
		"external-account without parameters": {
			document: gcpDocument(`"connection": {"authMethod": "external-account"}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters", Message: "required"},
			},
		},
		"external-account with a relative configuration file": {
			document: gcpDocument(`"connection": {"authMethod": "external-account", "parameters": {"config-file": "config/credentials.json"}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/config-file", Message: "must be an absolute path"},
			},
		},
		"external-account with a service account key file": {
			document: gcpDocument(`"connection": {"authMethod": "external-account", "parameters": {"config-file": ` + gcpJSON(t, keyFile) + `}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/config-file", Message: "must be an external account configuration"},
			},
		},
		"external-account with the fields of the other methods": {
			document: gcpDocument(gcpConnection("external-account", `{"config-file": `+gcpJSON(t, configFile)+`, "delegates": ["`+gcpDelegate+`"]}`, keySecret)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/delegates", Message: "not allowed"},
				{Path: "/source/connection/secrets/service-account-key", Message: "not allowed"},
			},
		},
		"impersonation without a target": {
			document: gcpDocument(gcpConnection("impersonation", `{"delegates": ["`+gcpDelegate+`"]}`, `{}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/target-service-account", Message: "required"},
			},
		},
		"impersonation with the parameter of external-account": {
			document: gcpDocument(gcpConnection("impersonation", `{"target-service-account": "`+gcpServiceAccount+`", "config-file": `+gcpJSON(t, configFile)+`}`, `{}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/config-file", Message: "not allowed"},
			},
		},
		"impersonation with empty scopes": {
			document: gcpDocument(gcpConnection("impersonation", `{"target-service-account": "`+gcpServiceAccount+`", "scopes": []}`, `{}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/parameters/scopes", Message: "must have at least 1 item"},
			},
		},
		"impersonation with a base key that is not a service account key": {
			document: gcpDocument(gcpConnection("impersonation", `{"target-service-account": "`+gcpServiceAccount+`"}`, `{"service-account-key": `+gcpJSON(t, userCredentials)+`}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connection/secrets/service-account-key", Message: "must be a service account key"},
			},
		},
		"schema violations of the settings": {
			document: gcpDocument(`"syncParent": "", "pubsub": {"project": "", "topic": "my-topic"}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/pubsub/project", Message: "must not be empty"},
				{Path: "/source/pubsub/topic", Message: "unknown field"},
				{Path: "/source/syncParent", Message: "must not be empty"},
			},
		},
		"sync parent of another resource": {
			document: gcpDocument(`"syncParent": "my-project"`),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/syncParent", Message: "must start with organizations/, projects/ or folders/"},
			},
		},
		"sync mode without a sync parent": {
			document: gcpDocument(`"pubsub": {"project": "my-project", "subscription": "my-subscription"}`),
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/syncParent", Message: "required in sync mode"},
			},
		},
		"run mode without a subscription": {
			document: gcpDocument(`"syncParent": "` + gcpSyncParent + `", "pubsub": {"project": "my-project"}`),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/pubsub/subscription", Message: "required in run mode"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
			assert.Equal(t, tc.expectedViolations, settings.FieldErrors(err))
			assert.NotContains(t, err.Error(), testKeyValue, "errors never contain a secret")
			assert.NotContains(t, err.Error(), "PRIVATE KEY", "errors never contain a key")
			assert.NotContains(t, err.Error(), keyPath, "errors never contain the reference of a secret")
		})
	}
}
