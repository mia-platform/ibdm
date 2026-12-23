// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

// validate checks document against schema and returns the violations.
func validate(t *testing.T, schema *settings.Schema, document string) []settings.FieldError {
	t.Helper()

	instance, err := settings.ParseJSON([]byte(document))
	require.NoError(t, err)
	violations, err := schema.Validate(instance)
	require.NoError(t, err)
	return violations
}

const validExampleDocument = `{
  "version": 1,
  "source": {
    "type": "example",
    "connection": {"authMethod": "pat", "secrets": {"token": {"type": "file", "path": "/var/run/secrets/example/token"}}},
    "organization": "my-org"
  },
  "destination": {"type": "stdout"}
}`

func TestSchemaViolations(t *testing.T) {
	t.Parallel()

	schema, err := newSchema(testIntegrations())
	require.NoError(t, err)

	testCases := map[string]struct {
		document string
		expected []settings.FieldError
	}{
		"valid example": {
			document: validExampleDocument,
		},
		"valid with every block": {
			document: `{
			  "$schema": "https://example.com/ibdm.schema.json",
			  "version": 1,
			  "source": {"type": "example-sync"},
			  "mappings": {"files": ["/etc/ibdm/mappings", "C:\\ibdm\\mappings"], "include": ["all"], "allowSharedItemTypes": true},
			  "destination": {
			    "type": "catalog",
			    "endpoint": "https://catalog.example.com",
			    "aclContext": {"organization": "my-org", "tenant": "my-tenant"},
			    "auth": {
			      "method": "privateKeyJwt",
			      "clientId": "my-client",
			      "privateKey": {"type": "file", "path": "/keys/private-key.pem"},
			      "keyId": "my-key",
			      "issuer": "https://auth.example.com",
			      "scope": "catalog",
			      "discoveryPath": ".well-known/openid-configuration"
			    }
			  },
			  "server": {"host": "127.0.0.1", "port": 8080, "maxBodySize": 1024, "disableStartupMessage": false},
			  "log": {"level": "debug"}
			}`,
		},
		"envelope": {
			document: `{"version": 2, "source": {"type": "other"}, "extra": true}`,
			expected: []settings.FieldError{
				{Path: "/destination", Message: "required"},
				{Path: "/extra", Message: "unknown field"},
				{Path: "/source/type", Message: "value must be one of 'example', 'example-sync'"},
				{Path: "/version", Message: "value must be 1"},
			},
		},
		"source without type": {
			document: `{"version": 1, "source": {}, "destination": {"type": "stdout"}}`,
			expected: []settings.FieldError{{Path: "/source/type", Message: "required"}},
		},
		"source block of the integration": {
			document: `{"version": 1, "source": {"type": "example", "connection": {"authMethod": "oauth", "parameters": {"base-url": "ftp://example.com"}, "secrets": {"token": {"type": "file", "path": "relative/token"}}}, "organisation": "my-org", "httpTimeout": "30", "pageSize": 1000, "webhook": {"secret": {"type": "vault"}}}, "destination": {"type": "stdout"}}`,
			expected: []settings.FieldError{
				{Path: "/source/connection/authMethod", Message: "value must be 'pat'"},
				{Path: "/source/connection/parameters/base-url", Message: "must be an http or https URL"},
				{Path: "/source/connection/secrets/token/path", Message: "must be an absolute path"},
				{Path: "/source/httpTimeout", Message: "must be a duration such as 30s or 1m30s"},
				{Path: "/source/organisation", Message: "unknown field"},
				{Path: "/source/pageSize", Message: "must be at most 100"},
				{Path: "/source/webhook/secret/type", Message: "value must be one of 'env', 'file'"},
			},
		},
		"mappings": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "mappings": {"files": ["mappings"], "include": [], "exclude": ["all"]}, "destination": {"type": "stdout"}}`,
			expected: []settings.FieldError{
				{Path: "/mappings/exclude/0", Message: "not allowed"},
				{Path: "/mappings/files/0", Message: "must be an absolute path"},
				{Path: "/mappings/include", Message: "must have at least 1 item"},
			},
		},
		"all with other mappings": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "mappings": {"include": ["all", "repositories"]}, "destination": {"type": "stdout"}}`,
			expected: []settings.FieldError{{Path: "/mappings/include", Message: "must have at most 1 item"}},
		},
		"stdout destination takes no other field": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "stdout", "endpoint": "https://catalog.example.com", "aclContext": {"tenant": "my-tenant"}, "auth": {}}}`,
			expected: []settings.FieldError{
				{Path: "/destination/aclContext", Message: "not allowed"},
				{Path: "/destination/auth", Message: "not allowed"},
				{Path: "/destination/endpoint", Message: "not allowed"},
			},
		},
		"catalog destination": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "auth": {"clientId": "my-client"}}}`,
			expected: []settings.FieldError{
				{Path: "/destination/auth/clientId", Message: "not allowed"},
				{Path: "/destination/endpoint", Message: "required"},
			},
		},
		"tenant selector with one field and no credentials": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "aclContext": {"tenant": "019f1cb8-0000-7000-8000-000000000001"}}}`,
		},
		"empty tenant selector": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "aclContext": {}}}`,
			expected: []settings.FieldError{{Path: "/destination/aclContext", Message: "must have at least 1 field"}},
		},
		"tenant selector with empty values": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "aclContext": {"organization": "", "tenant": ""}}}`,
			expected: []settings.FieldError{
				{Path: "/destination/aclContext/organization", Message: "must not be empty"},
				{Path: "/destination/aclContext/tenant", Message: "must not be empty"},
			},
		},
		"tenant selector with an unknown field": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "aclContext": {"tenant": "my-tenant", "project": "my-project"}}}`,
			expected: []settings.FieldError{{Path: "/destination/aclContext/project", Message: "unknown field"}},
		},
		"tenant selector that is not an object": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "aclContext": "my-tenant"}}`,
			expected: []settings.FieldError{{Path: "/destination/aclContext", Message: "got string, want object"}},
		},
		"client credentials": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "auth": {"method": "clientCredentials", "clientId": "my-client", "keyId": "my-key"}}}`,
			expected: []settings.FieldError{
				{Path: "/destination/auth/clientSecret", Message: "required"},
				{Path: "/destination/auth/keyId", Message: "not allowed"},
			},
		},
		"private key JWT": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "catalog", "endpoint": "https://catalog.example.com", "auth": {"method": "privateKeyJwt", "clientSecret": "my-secret-value"}}}`,
			expected: []settings.FieldError{
				{Path: "/destination/auth/clientId", Message: "required"},
				{Path: "/destination/auth/clientSecret", Message: "not allowed"},
				{Path: "/destination/auth/privateKey", Message: "required"},
			},
		},
		"server and log": {
			document: `{"version": 1, "source": {"type": "example-sync"}, "destination": {"type": "stdout"}, "server": {"port": 0, "maxBodySize": 0, "host": ""}, "log": {"level": "verbose"}}`,
			expected: []settings.FieldError{
				{Path: "/log/level", Message: "value must be one of 'trace', 'debug', 'info', 'warn', 'error'"},
				{Path: "/server/host", Message: "must not be empty"},
				{Path: "/server/maxBodySize", Message: "must be at least 1"},
				{Path: "/server/port", Message: "must be at least 1"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, validate(t, schema, tc.document))
		})
	}
}

func TestSecretDefinition(t *testing.T) {
	t.Parallel()

	schema, err := newSchema(testIntegrations())
	require.NoError(t, err)

	testCases := map[string]struct {
		secret   string
		expected []settings.FieldError
	}{
		"literal":       {secret: `"my-secret-value"`},
		"env":           {secret: `{"type": "env", "key": "EXAMPLE_WEBHOOK_SECRET"}`},
		"env encoded":   {secret: `{"type": "env", "key": "EXAMPLE_WEBHOOK_SECRET", "encoding": "base64"}`},
		"file":          {secret: `{"type": "file", "path": "/var/run/secrets/example/webhook"}`},
		"file with key": {secret: `{"type": "file", "path": "/var/run/secrets/example.json", "key": "webhook.secret", "encoding": "base64"}`},
		"windows path":  {secret: `{"type": "file", "path": "C:\\secrets\\webhook"}`},
		"number": {
			secret:   `42`,
			expected: []settings.FieldError{{Path: "/source/webhook/secret", Message: "got number, want string or object"}},
		},
		"no type": {
			secret:   `{"key": "EXAMPLE_WEBHOOK_SECRET"}`,
			expected: []settings.FieldError{{Path: "/source/webhook/secret/type", Message: "required"}},
		},
		"env without key": {
			secret:   `{"type": "env"}`,
			expected: []settings.FieldError{{Path: "/source/webhook/secret/key", Message: "required"}},
		},
		"env with path": {
			secret: `{"type": "env", "key": "EXAMPLE_WEBHOOK_SECRET", "path": "/var/run/secrets/example/webhook"}`,
			expected: []settings.FieldError{
				{Path: "/source/webhook/secret/path", Message: "unknown field"},
			},
		},
		"file with unknown field": {
			secret:   `{"type": "file", "pth": "/var/run/secrets/example/webhook"}`,
			expected: []settings.FieldError{{Path: "/source/webhook/secret/path", Message: "required"}, {Path: "/source/webhook/secret/pth", Message: "unknown field"}},
		},
		"unsupported encoding": {
			secret:   `{"type": "env", "key": "EXAMPLE_WEBHOOK_SECRET", "encoding": "hex"}`,
			expected: []settings.FieldError{{Path: "/source/webhook/secret/encoding", Message: "value must be 'base64'"}},
		},
		"registry reference": {
			secret: `{"collection": "example", "key": "webhook", "version": 1}`,
			expected: []settings.FieldError{
				{Path: "/source/webhook/secret/type", Message: "required"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			document := `{"version": 1, "source": {"type": "example", "organization": "my-org", "connection": {"authMethod": "pat", "secrets": {"token": "my-token"}}, "webhook": {"secret": ` + tc.secret + `}}, "destination": {"type": "stdout"}}`
			violations := validate(t, schema, document)
			assert.Equal(t, tc.expected, violations)
			for _, violation := range violations {
				assert.NotContains(t, violation.Message, "EXAMPLE_WEBHOOK_SECRET")
				assert.NotContains(t, violation.Message, "/var/run/secrets")
			}
		})
	}
}

func TestBundledSchemaIsSelfContained(t *testing.T) {
	t.Parallel()

	bundle, err := bundledSchema(testIntegrations())
	require.NoError(t, err)

	var bundled map[string]any
	require.NoError(t, json.Unmarshal(bundle, &bundled))
	assert.Equal(t, "https://json-schema.org/draft/2020-12/schema", bundled[keySchema])
	assert.Equal(t, rootSchemaURL, bundled[keyID])
	defs, ok := bundled[keyDefs].(map[string]any)
	require.True(t, ok)
	for _, name := range []string{"secret", "duration", "absolutePath", "httpUrl", "mappings", "destination", "server", "log", "source-example", "source-example-sync"} {
		assert.Contains(t, defs, name)
	}
	example, ok := defs["source-example"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, sourceSchemaURL(exampleName), example[keyID])
	assert.NotContains(t, example, keySchema)

	alone := settings.NewSchema(rootSchemaURL, []settings.SchemaResource{{URL: rootSchemaURL, Document: bundle}}, schemaOptions()...)
	require.NoError(t, alone.Compile(), "the bundle needs no other document")

	split, err := newSchema(testIntegrations())
	require.NoError(t, err)
	for _, document := range []string{
		validExampleDocument,
		`{"version": 2, "source": {"type": "other"}}`,
		`{"version": 1, "source": {"type": "example", "connection": {"authMethod": "pat", "secrets": {"token": {"type": "file", "path": "relative"}}}, "webhook": {"secret": 1}}, "mappings": {"exclude": ["all"]}, "destination": {"type": "catalog", "auth": {"method": "clientCredentials"}}, "server": {"port": 70000}}`,
	} {
		assert.Equal(t, validate(t, split, document), validate(t, alone, document), document)
	}
}

func TestBundledSchemaOfTheBuiltinIntegrations(t *testing.T) {
	t.Parallel()

	bundle, err := BundledSchema()
	require.NoError(t, err)

	alone := settings.NewSchema(rootSchemaURL, []settings.SchemaResource{{URL: rootSchemaURL, Document: bundle}}, schemaOptions()...)
	require.NoError(t, alone.Compile())

	schema, err := builtinSchema()
	require.NoError(t, err)
	require.NoError(t, schema.Compile())
}

func TestRootSchemaListsTheIntegrations(t *testing.T) {
	t.Parallel()

	root, err := rootSchema([]Integration{exampleIntegration(), exampleSyncIntegration()})
	require.NoError(t, err)

	sourceType, err := nestedObject(root, keyProperties, keySource, keyProperties, keyType)
	require.NoError(t, err)
	assert.Equal(t, []any{exampleName, exampleSyncName}, sourceType[keyEnum], "sorted by name")

	rules, ok := root[keyAllOf].([]any)
	require.True(t, ok)
	assert.Len(t, rules, 2)

	empty, err := rootSchema(nil)
	require.NoError(t, err)
	assert.NotContains(t, empty, keyAllOf)
}

func TestSchemaOfInvalidIntegrations(t *testing.T) {
	t.Parallel()

	withSchema := func(schema string) Integration {
		integration := exampleIntegration()
		integration.Schema = []byte(schema)
		return integration
	}
	noName := exampleIntegration()
	noName.Name = ""
	noSchema := exampleIntegration()
	noSchema.Schema = nil
	noConfig := exampleIntegration()
	noConfig.NewConfig = nil
	noMode := exampleIntegration()
	noMode.SupportsRun, noMode.SupportsSync = false, false

	testCases := map[string]struct {
		integrations []Integration
		expected     error
	}{
		"no name":                {integrations: []Integration{noName}, expected: errInvalidIntegration},
		"no schema":              {integrations: []Integration{noSchema}, expected: errInvalidIntegration},
		"no configuration":       {integrations: []Integration{noConfig}, expected: errInvalidIntegration},
		"no mode":                {integrations: []Integration{noMode}, expected: errInvalidIntegration},
		"registered twice":       {integrations: []Integration{exampleIntegration(), exampleIntegration()}, expected: errInvalidIntegration},
		"schema not an object":   {integrations: []Integration{withSchema(`[]`)}, expected: errSchemaDocument},
		"schema not JSON":        {integrations: []Integration{withSchema(`{`)}, expected: errSchemaDocument},
		"another $id":            {integrations: []Integration{withSchema(`{"$id": "urn:example:other"}`)}, expected: errSchemaDocument},
		"invalid schema keyword": {integrations: []Integration{withSchema(`{"type": "example"}`)}},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := newSchema(tc.integrations)
			require.Error(t, err)
			if tc.expected != nil {
				require.ErrorIs(t, err, tc.expected)
			}
			_, err = bundledSchema(tc.integrations)
			if tc.expected != nil {
				require.ErrorIs(t, err, tc.expected)
			}
		})
	}
}
