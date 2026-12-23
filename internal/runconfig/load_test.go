// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/destination/catalog"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/server"
	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	testTokenValue   = "my-token-value"
	testWebhookValue = "my-webhook-value"
	testKeyValue     = "my-private-key-value"
	testEnvName      = "IBDM_RUNCONFIG_TEST_TOKEN"
)

// secretFile writes value to a new file and returns its path.
func secretFile(t *testing.T, name, value string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(value+"\n"), 0o600))
	return path
}

// privateKeyPEM returns a PEM private key generated for the test.
func privateKeyPEM(t *testing.T) string {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// fileSecret returns the JSON of a file secret reference to path.
func fileSecret(path string) string {
	return fmt.Sprintf(`{"type": "file", "path": %q}`, path)
}

// exampleDocument returns a document of the example integration with token as its connection
// token and extra fields added to the source block.
func exampleDocument(token, sourceExtra, rest string) string {
	if sourceExtra != "" {
		sourceExtra = ", " + sourceExtra
	}
	if rest != "" {
		rest = ", " + rest
	}
	return `{
  "version": 1,
  "source": {
    "type": "example",
    "connection": {"authMethod": "pat", "secrets": {"token": ` + token + `}},
    "organization": "my-org"` + sourceExtra + `
  },
  "destination": {"type": "stdout"}` + rest + `
}`
}

// load loads document with the test integrations.
func load(document string, opts LoadOptions) (*Loaded, error) {
	opts.integrations = testIntegrations()
	return Load(strings.NewReader(document), opts)
}

func TestLoadAppliesDefaultsAndResolvesSecrets(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	loaded, err := load(exampleDocument(fileSecret(tokenPath), "", ""), LoadOptions{Mode: settings.ModeSync})
	require.NoError(t, err)

	assert.Equal(t, exampleName, loaded.Integration.Name)
	assert.Empty(t, loaded.Warnings)
	assert.Nil(t, loaded.Document.Source, "the source block is not kept once decoded")
	assert.Equal(t, DocumentVersion, loaded.Document.Version)
	assert.Equal(t, server.DefaultConfig(), loaded.Document.Server)
	assert.Equal(t, LogLevelInfo, loaded.Document.Log.Level)
	assert.Equal(t, logger.INFO, loaded.Document.Log.LoggerLevel())
	assert.Equal(t, DestinationTypeStdout, loaded.Document.Destination.Type)
	assert.Nil(t, loaded.Document.Mappings.Include, "an absent include stays absent")
	assert.Nil(t, loaded.Document.Mappings.Exclude)

	config, ok := loaded.Source.(*exampleConfig)
	require.True(t, ok)
	assert.Equal(t, testTokenValue, config.Connection.Secrets.Token.Read(), "the trailing newline of the file is removed")
	assert.Equal(t, "my-org", config.Organization)
	assert.Equal(t, "https://example.com", config.Connection.Parameters.BaseURL)
	assert.Equal(t, 30*time.Second, config.HTTPTimeout.Std())
	assert.Equal(t, 100, config.PageSize)
	assert.Equal(t, "/example/webhook", config.Webhook.Path)
	assert.True(t, config.Webhook.Secret.IsZero())
}

func TestLoadEveryBlock(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	privateKey := privateKeyPEM(t)
	keyPath := secretFile(t, "private-key.pem", privateKey)
	document := `{
	  "$schema": "https://example.com/ibdm.schema.json",
	  "version": 1,
	  "source": {
	    "type": "example",
	    "connection": {"authMethod": "pat", "parameters": {"base-url": "https://git.example.com"}, "secrets": {"token": ` + fileSecret(tokenPath) + `}},
	    "organization": "my-org",
	    "httpTimeout": "1m30s",
	    "pageSize": 50,
	    "webhook": {"path": "/hooks/example", "secret": "` + testWebhookValue + `"}
	  },
	  "mappings": {"files": ["/etc/ibdm/mappings"], "include": ["repositories", "teams"], "exclude": ["teams"], "allowSharedItemTypes": true},
	  "destination": {
	    "type": "catalog",
	    "endpoint": "https://catalog.example.com",
	    "aclContext": {"organization": "my-org", "tenant": "my-tenant"},
	    "auth": {"method": "privateKeyJwt", "clientId": "my-client", "privateKey": ` + fileSecret(keyPath) + `, "keyId": "my-key", "tokenEndpoint": "https://auth.example.com/token", "scope": "catalog"}
	  },
	  "server": {"host": "127.0.0.1", "port": 8080, "maxBodySize": 1024, "disableStartupMessage": false},
	  "log": {"level": "debug"}
	}`

	loaded, err := load(document, LoadOptions{Mode: settings.ModeRun})
	require.NoError(t, err)

	assert.Equal(t, Mappings{
		Files:                []string{"/etc/ibdm/mappings"},
		Include:              &[]string{"repositories", "teams"},
		Exclude:              &[]string{"teams"},
		AllowSharedItemTypes: true,
	}, loaded.Document.Mappings)
	assert.Equal(t, server.Config{Host: "127.0.0.1", Port: 8080, MaxBodySize: 1024}, loaded.Document.Server)
	assert.Equal(t, logger.DEBUG, loaded.Document.Log.LoggerLevel())

	destination := loaded.Document.Destination
	assert.Equal(t, DestinationTypeCatalog, destination.Type)
	assert.Equal(t, "https://catalog.example.com", destination.Endpoint)
	assert.Equal(t, &catalog.ACLContext{Organization: "my-org", Tenant: "my-tenant"}, destination.ACLContext)
	assert.Equal(t, catalog.AuthMethodPrivateKeyJWT, destination.Auth.Method)
	assert.Equal(t, "my-client", destination.Auth.ClientID)
	assert.Equal(t, privateKey, destination.Auth.PrivateKey.Read())
	assert.Equal(t, "my-key", destination.Auth.KeyID)
	assert.Equal(t, "https://auth.example.com/token", destination.Auth.TokenEndpoint)
	assert.Equal(t, "catalog", destination.Auth.Scope)
	assert.Equal(t, catalog.DefaultDiscoveryPath, destination.Auth.DiscoveryPath)

	config, ok := loaded.Source.(*exampleConfig)
	require.True(t, ok)
	assert.Equal(t, "https://git.example.com", config.Connection.Parameters.BaseURL)
	assert.Equal(t, 90*time.Second, config.HTTPTimeout.Std())
	assert.Equal(t, 50, config.PageSize)
	assert.Equal(t, "/hooks/example", config.Webhook.Path)
	assert.Equal(t, testWebhookValue, config.Webhook.Secret.Read())
}

func TestLoadModes(t *testing.T) {
	t.Parallel()

	tokenPath := secretFile(t, "token", testTokenValue)
	token := fileSecret(tokenPath)

	testCases := map[string]struct {
		document         string
		mode             settings.Mode
		expectedErr      []error
		expectedMessage  string
		expectedWarnings []Warning
	}{
		"no mode reports the rules of each mode as warnings": {
			document: exampleDocument(token, `"httpTimeout": "500ms"`, ""),
			expectedWarnings: []Warning{
				{Mode: settings.ModeSync, Message: "invalid setting: httpTimeout must be at least 1s to sync"},
				{Mode: settings.ModeRun, Message: "missing setting: webhook.secret is required in run mode"},
			},
		},
		"no mode with a document valid for every mode": {
			document: exampleDocument(token, `"webhook": {"secret": "`+testWebhookValue+`"}`, ""),
		},
		"run mode rule is an error": {
			document:        exampleDocument(token, "", ""),
			mode:            settings.ModeRun,
			expectedErr:     []error{settings.ErrInvalidConfiguration, settings.ErrMissingSetting},
			expectedMessage: "invalid configuration: missing setting: webhook.secret is required in run mode",
		},
		"sync mode rule is an error": {
			document:        exampleDocument(token, `"httpTimeout": "500ms"`, ""),
			mode:            settings.ModeSync,
			expectedErr:     []error{settings.ErrInvalidConfiguration, settings.ErrInvalidSetting},
			expectedMessage: "invalid configuration: invalid setting: httpTimeout must be at least 1s to sync",
		},
		"common rule is an error without a mode": {
			document:        strings.Replace(exampleDocument(token, "", ""), `"organization": "my-org"`, `"pageSize": 10`, 1),
			expectedErr:     []error{settings.ErrInvalidConfiguration, settings.ErrMissingSetting},
			expectedMessage: "invalid configuration: missing setting: organization is required",
		},
		"unsupported mode": {
			document:        `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "stdout"}}`,
			mode:            settings.ModeRun,
			expectedErr:     []error{settings.ErrInvalidConfiguration, settings.ErrInvalidSetting},
			expectedMessage: "invalid configuration: invalid setting: example-sync does not support run: it supports sync only",
		},
		"integration without rules": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "stdout"}}`,
		},
		"invalid mode": {
			document:    validExampleDocument,
			mode:        settings.Mode("watch"),
			expectedErr: []error{errInvalidMode},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			loaded, err := load(tc.document, LoadOptions{Mode: tc.mode})
			if len(tc.expectedErr) > 0 {
				for _, expected := range tc.expectedErr {
					require.ErrorIs(t, err, expected)
				}
				if tc.expectedMessage != "" {
					assert.Equal(t, tc.expectedMessage, err.Error())
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectedWarnings, loaded.Warnings)
		})
	}
}

func TestLoadDocumentErrors(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	missingToken := filepath.Join(directory, "missing-token")
	missingKey := filepath.Join(directory, "missing-key")
	privateKeyDestination := `"destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "auth": {"method": "privateKeyJwt", "clientId": "my-client", "privateKey": ` + fileSecret(missingKey) + `}}`
	keyPath := secretFile(t, "private-key.pem", privateKeyPEM(t))

	testCases := map[string]struct {
		document           string
		expectedViolations []settings.FieldError
		expectedMessage    string
	}{
		"empty": {
			document:        "",
			expectedMessage: "invalid configuration: the document is empty",
		},
		"not JSON": {
			document:        `{"version": 1, "source": {"token": my-token-value}}`,
			expectedMessage: "invalid configuration: the document is not valid JSON at byte 36",
		},
		"too large": {
			document:        `{"version": 1, "pad": "` + strings.Repeat("x", MaxDocumentSize) + `"}`,
			expectedMessage: "invalid configuration: the document is larger than 1048576 bytes",
		},
		"schema violations": {
			document: exampleDocument(`{"type": "env", "key": "`+testEnvName+`", "pth": "/var/run/secrets/token"}`, `"organisation": "my-org"`, `"extra": 1`),
			expectedViolations: []settings.FieldError{
				{Path: "/extra", Message: "unknown field"},
				{Path: "/source/connection/secrets/token/pth", Message: "unknown field"},
				{Path: "/source/organisation", Message: "unknown field"},
			},
		},
		"secrets that cannot be read": {
			document: strings.Replace(
				exampleDocument(fileSecret(missingToken), `"webhook": {"secret": {"type": "env", "key": "IBDM_RUNCONFIG_TEST_UNSET"}}`, ""),
				`"destination": {"type": "stdout"}`, privateKeyDestination, 1),
			expectedViolations: []settings.FieldError{
				{Path: "/destination/auth/privateKey", Message: "file not found"},
				{Path: "/source/connection/secrets/token", Message: "file not found"},
				{Path: "/source/webhook/secret", Message: "variable not set"},
			},
		},
		"private key JWT without issuer": {
			document: strings.Replace(exampleDocument(`"`+testTokenValue+`"`, "", ""), `"destination": {"type": "stdout"}`,
				`"destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "auth": {"method": "privateKeyJwt", "clientId": "my-client", "privateKey": `+fileSecret(keyPath)+`}}`, 1),
			expectedViolations: []settings.FieldError{
				{Path: "/destination/auth", Message: "privateKeyJwt needs one of issuer, issuerMetadata or tokenEndpoint"},
			},
		},
		"private key that is not PEM": {
			document: strings.Replace(exampleDocument(`"`+testTokenValue+`"`, "", ""), `"destination": {"type": "stdout"}`,
				`"destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "auth": {"method": "privateKeyJwt", "clientId": "my-client", "issuer": "https://auth.example.com", "privateKey": "`+testKeyValue+`"}}`, 1),
			expectedViolations: []settings.FieldError{
				{Path: "/destination/auth/privateKey", Message: "must hold a PEM private key"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := load(tc.document, LoadOptions{})
			require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
			if tc.expectedMessage != "" {
				assert.Equal(t, tc.expectedMessage, err.Error())
			}
			if tc.expectedViolations != nil {
				assert.Equal(t, tc.expectedViolations, settings.FieldErrors(err))
			}
			for _, forbidden := range []string{directory, testEnvName, "IBDM_RUNCONFIG_TEST_UNSET", "/var/run/secrets", testTokenValue, testKeyValue} {
				assert.NotContains(t, err.Error(), forbidden, "errors never name a secret or its reference")
			}
		})
	}
}

func TestLoadSchemaOnly(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing-token")

	loaded, err := load(exampleDocument(fileSecret(missing), "", ""), LoadOptions{Mode: settings.ModeRun, SchemaOnly: true})
	require.NoError(t, err, "no secret is read and no rule is checked")

	config, ok := loaded.Source.(*exampleConfig)
	require.True(t, ok)
	assert.False(t, config.Connection.Secrets.Token.IsResolved())

	_, err = load(exampleDocument(fileSecret("relative"), "", ""), LoadOptions{SchemaOnly: true})
	require.ErrorIs(t, err, settings.ErrInvalidConfiguration, "the schema is still checked")

	_, err = load(`{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "stdout"}}`, LoadOptions{Mode: settings.ModeRun, SchemaOnly: true})
	require.ErrorIs(t, err, settings.ErrInvalidSetting, "the mode must be supported")
}

func TestLoadWarnsAboutLiteralSecretsInRunMode(t *testing.T) {
	t.Parallel()

	keyPath := secretFile(t, "private-key.pem", privateKeyPEM(t))
	document := strings.Replace(
		exampleDocument(`"`+testTokenValue+`"`, `"webhook": {"secret": "`+testWebhookValue+`"}`, ""),
		`"destination": {"type": "stdout"}`,
		`"destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "auth": {"method": "privateKeyJwt", "clientId": "my-client", "issuer": "https://auth.example.com", "privateKey": `+fileSecret(keyPath)+`}}`, 1)

	testCases := map[string]struct {
		mode          settings.Mode
		expectedPaths []string
	}{
		"run": {
			mode:          settings.ModeRun,
			expectedPaths: []string{"/source/connection/secrets/token", "/source/webhook/secret"},
		},
		"sync": {mode: settings.ModeSync},
		"none": {mode: settings.ModeNone},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var output bytes.Buffer
			loaded, err := load(document, LoadOptions{Mode: tc.mode, Logger: logger.NewLogger(&output)})
			require.NoError(t, err)

			config, ok := loaded.Source.(*exampleConfig)
			require.True(t, ok)
			assert.Equal(t, testTokenValue, config.Connection.Secrets.Token.Read())

			logged := output.String()
			assert.Equal(t, len(tc.expectedPaths), strings.Count(logged, literalSecretMessage))
			for _, path := range tc.expectedPaths {
				assert.Contains(t, logged, `"path":"`+path+`"`)
			}
			for _, forbidden := range []string{testTokenValue, testWebhookValue, testKeyValue, keyPath} {
				assert.NotContains(t, logged, forbidden)
			}
		})
	}

	_, err := load(document, LoadOptions{Mode: settings.ModeRun})
	require.NoError(t, err, "a nil logger logs nothing")
}

func TestLoadedConfigurationIsNeverPrinted(t *testing.T) {
	t.Setenv(testEnvName, testTokenValue)
	webhookPath := secretFile(t, "webhook-secret", testWebhookValue)
	document := strings.Replace(
		exampleDocument(`{"type": "env", "key": "`+testEnvName+`"}`, `"webhook": {"secret": `+fileSecret(webhookPath)+`}`, ""),
		`"destination": {"type": "stdout"}`,
		`"destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "auth": {"method": "clientCredentials", "clientId": "my-client", "clientSecret": "`+testKeyValue+`"}}`, 1)

	loaded, err := load(document, LoadOptions{Mode: settings.ModeRun})
	require.NoError(t, err)

	config, ok := loaded.Source.(*exampleConfig)
	require.True(t, ok)
	require.Equal(t, testTokenValue, config.Connection.Secrets.Token.Read())
	require.Equal(t, testWebhookValue, config.Webhook.Secret.Read())
	require.Equal(t, testKeyValue, loaded.Document.Destination.Auth.ClientSecret.Read())

	forbidden := []string{testTokenValue, testWebhookValue, testKeyValue, testEnvName, webhookPath, filepath.Base(webhookPath)}
	for _, format := range []string{"%v", "%+v", "%#v"} {
		for name, value := range map[string]any{"loaded": loaded, "document": loaded.Document, "source": config, "destination": loaded.Document.Destination} {
			printed := fmt.Sprintf(format, value)
			for _, text := range forbidden {
				assert.NotContains(t, printed, text, "%s of the %s", format, name)
			}
		}
	}
}

func TestRawSourceIsNeverPrinted(t *testing.T) {
	t.Parallel()

	raw := RawSource(`{"type": "example", "connection": {"secrets": {"token": "` + testTokenValue + `"}}}`)
	document := Document{Source: raw}

	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		assert.NotContains(t, fmt.Sprintf(format, document), testTokenValue, format)
		assert.NotContains(t, fmt.Sprintf(format, raw), testTokenValue, format)
	}
	assert.Equal(t, rawSourceText, raw.String())
	assert.Equal(t, rawSourceText, raw.GoString())

	_, err := raw.MarshalJSON()
	require.ErrorIs(t, err, errMarshalRawSource)
}

func TestLoadWithTheBuiltinIntegrations(t *testing.T) {
	t.Parallel()

	_, err := Load(strings.NewReader(`{"version": 1, "source": {"type": "not-an-integration"}, "destination": {"type": "stdout"}}`), LoadOptions{})
	require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
	violations := settings.FieldErrors(err)
	require.Len(t, violations, 1, "an unknown type is rejected by the schema")
	assert.Equal(t, "/source/type", violations[0].Path)
}

func TestLoadRejectsAnInvalidRegistry(t *testing.T) {
	t.Parallel()

	_, err := Load(strings.NewReader(validExampleDocument), LoadOptions{integrations: []Integration{exampleIntegration(), exampleIntegration()}})
	require.ErrorIs(t, err, errInvalidIntegration)

	notPointer := exampleIntegration()
	notPointer.NewConfig = func() any { return exampleConfig{} }
	_, err = Load(strings.NewReader(validExampleDocument), LoadOptions{integrations: []Integration{notPointer}})
	require.ErrorIs(t, err, errNewConfig)
}

func TestWarningString(t *testing.T) {
	t.Parallel()

	warning := Warning{Mode: settings.ModeRun, Message: "/source/webhook/secret: required to run"}
	assert.Equal(t, "warning (run): /source/webhook/secret: required to run", warning.String())
}

func TestSplitJoined(t *testing.T) {
	t.Parallel()

	first := fmt.Errorf("%w: first", settings.ErrMissingSetting)
	second := fmt.Errorf("%w: second", settings.ErrInvalidSetting)

	assert.Nil(t, splitJoined(nil))
	assert.Equal(t, []error{first}, splitJoined(first))
	assert.Equal(t, []error{first, second}, splitJoined(errors.Join(first, second)))

	wrapped := fmt.Errorf("%w: %w", settings.ErrMissingSetting, first)
	assert.Equal(t, []error{wrapped}, splitJoined(wrapped), "an error wrapping several errors in one message stays whole")
}
