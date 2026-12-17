// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mia-platform/secret-go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/destination/catalog"
	"github.com/mia-platform/ibdm/internal/server"
	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	secretDefSuffix   = "#/$defs/secret"
	durationDefSuffix = "#/$defs/duration"
)

var (
	refType       = reflect.TypeFor[secret.Ref]()
	durationType  = reflect.TypeFor[settings.Duration]()
	rawSourceType = reflect.TypeFor[RawSource]()
)

// conformanceT is the part of *testing.T the conformance assertions use, so that a test can check
// that they fail.
type conformanceT interface {
	require.TestingT
	Helper()
}

// failureRecorder is a conformanceT that records failures instead of failing a test.
type failureRecorder struct {
	failed bool
}

// errRecorderStopped is the panic value of failureRecorder.FailNow.
var errRecorderStopped = errors.New("stopped")

func (r *failureRecorder) Errorf(string, ...any) { r.failed = true }

func (r *failureRecorder) FailNow() {
	r.failed = true
	panic(errRecorderStopped)
}

func (r *failureRecorder) Helper() {}

// record runs check with r, stopping at the first FailNow.
func (r *failureRecorder) record(check func(conformanceT)) {
	defer func() {
		if recovered := recover(); recovered != nil && recovered != errRecorderStopped { //nolint:errorlint // the panic value is compared, not an error chain
			panic(recovered)
		}
	}()
	check(r)
}

// schemaSet holds parsed schema documents by URL, to follow the references between them.
type schemaSet map[string]map[string]any

// newSchemaSet parses the schema documents of integrations.
func newSchemaSet(t *testing.T, integrations []Integration) schemaSet {
	t.Helper()

	resources, err := schemaResources(integrations)
	require.NoError(t, err)

	set := make(schemaSet, len(resources))
	for _, resource := range resources {
		var document map[string]any
		require.NoError(t, json.Unmarshal(resource.Document, &document), resource.URL)
		set[resource.URL] = document
	}
	return set
}

// assertConformance checks that the Go type of value and the schema node describe the same
// document: every json field of a struct is a schema property with the same name and no schema
// property is missing from the struct (except ignored, at the top level), every struct is a closed
// object, every secret.Ref is a reference to the shared secret definition and every
// settings.Duration to the shared duration definition, and every schema default equals the value
// of the field in value, which holds the defaults. A field with a default that is not its zero
// value must declare it in the schema.
func assertConformance(t conformanceT, set schemaSet, baseURL string, node map[string]any, value reflect.Value, path string, ignored ...string) {
	t.Helper()

	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			value = reflect.Zero(value.Type().Elem())
			continue
		}
		value = value.Elem()
	}
	valueType := value.Type()
	ref, _ := node["$ref"].(string)

	switch {
	case valueType == refType:
		assert.True(t, strings.HasSuffix(ref, secretDefSuffix), "%s: a secret must reference the shared secret definition, got %q", path, ref)
		_, hasDefault := node["default"]
		assert.False(t, hasDefault, "%s: a secret has no default", path)
		return
	case strings.HasSuffix(ref, secretDefSuffix):
		assert.Fail(t, "schema references a secret", "%s: the Go field is a %s, not a secret.Ref", path, valueType)
		return
	case valueType == durationType:
		assert.True(t, strings.HasSuffix(ref, durationDefSuffix), "%s: a duration must reference the shared duration definition, got %q", path, ref)
		assertDurationDefault(t, node, value, path)
		return
	case valueType == rawSourceType:
		return
	}

	if ref != "" && valueType.Kind() == reflect.Struct {
		baseURL, node = resolveRef(t, set, baseURL, ref, path)
	}

	switch valueType.Kind() {
	case reflect.Struct:
		assertStructConformance(t, set, baseURL, node, value, path, ignored)
	case reflect.Slice:
		assertDefault(t, node, value, path)
		if items, ok := node["items"].(map[string]any); ok && value.Len() == 0 {
			assertConformance(t, set, baseURL, items, reflect.New(valueType.Elem()).Elem(), path+"/0")
		}
	case reflect.Map:
		assertDefault(t, node, value, path)
		if items, ok := node["additionalProperties"].(map[string]any); ok {
			assertConformance(t, set, baseURL, items, reflect.New(valueType.Elem()).Elem(), path+"/*")
		}
	default:
		assertDefault(t, node, value, path)
	}
}

// assertStructConformance checks a struct against an object schema.
func assertStructConformance(t conformanceT, set schemaSet, baseURL string, node map[string]any, value reflect.Value, path string, ignored []string) {
	t.Helper()

	properties, ok := node["properties"].(map[string]any)
	if !assert.True(t, ok, "%s: the schema of a struct must have properties", path) {
		return
	}
	assert.Equal(t, false, node["additionalProperties"], "%s: the schema of a struct must be closed", path)

	fields := jsonFields(value)
	for name, field := range fields {
		property, ok := properties[name].(map[string]any)
		if !assert.True(t, ok, "%s/%s: the Go field has no schema property", path, name) {
			continue
		}
		assertConformance(t, set, baseURL, property, field, path+"/"+name)
	}
	for name := range properties {
		if _, ok := fields[name]; !ok && !slices.Contains(ignored, name) {
			assert.Fail(t, "schema property without a Go field", "%s/%s", path, name)
		}
	}
}

// resolveRef returns the schema ref points at, and the URL of its document.
func resolveRef(t conformanceT, set schemaSet, baseURL, ref, path string) (string, map[string]any) {
	t.Helper()

	documentURL, fragment, _ := strings.Cut(ref, "#")
	if documentURL == "" {
		documentURL = baseURL
	}
	document, ok := set[documentURL]
	require.True(t, ok, "%s: unknown schema %s", path, documentURL)

	node := document
	for token := range strings.SplitSeq(strings.TrimPrefix(fragment, "/"), "/") {
		if token == "" {
			continue
		}
		next, ok := node[token].(map[string]any)
		require.True(t, ok, "%s: %s does not resolve", path, ref)
		node = next
	}
	return documentURL, node
}

// jsonFields returns the fields of a struct value by json name, with embedded structs flattened.
func jsonFields(value reflect.Value) map[string]reflect.Value {
	fields := make(map[string]reflect.Value)
	valueType := value.Type()
	for i := range valueType.NumField() {
		field := valueType.Field(i)
		tag := field.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if !field.IsExported() || tag == "-" {
			continue
		}
		if field.Anonymous && name == "" {
			for embeddedName, embedded := range jsonFields(value.Field(i)) {
				fields[embeddedName] = embedded
			}
			continue
		}
		if name == "" {
			name = field.Name
		}
		fields[name] = value.Field(i)
	}
	return fields
}

// assertDefault checks that the schema default of a field equals its Go default.
func assertDefault(t conformanceT, node map[string]any, value reflect.Value, path string) {
	t.Helper()

	schemaDefault, hasDefault := node["default"]
	if !hasDefault {
		assert.True(t, value.IsZero(), "%s: the Go default %v is not declared in the schema", path, value.Interface())
		return
	}

	data, err := json.Marshal(value.Interface())
	require.NoError(t, err, path)
	var goDefault any
	require.NoError(t, json.Unmarshal(data, &goDefault), path)
	assert.Equal(t, schemaDefault, goDefault, "%s: schema default and Go default differ", path)
}

// assertDurationDefault checks the default of a duration, comparing durations rather than text.
func assertDurationDefault(t conformanceT, node map[string]any, value reflect.Value, path string) {
	t.Helper()

	goDefault, ok := value.Interface().(settings.Duration)
	require.True(t, ok, path)

	schemaDefault, hasDefault := node["default"].(string)
	if !hasDefault {
		assert.Zero(t, goDefault, "%s: the Go default %s is not declared in the schema", path, goDefault)
		return
	}
	parsed, err := time.ParseDuration(schemaDefault)
	require.NoError(t, err, path)
	assert.Equal(t, parsed, goDefault.Std(), "%s: schema default and Go default differ", path)
}

func TestDocumentConformsToSchema(t *testing.T) {
	t.Parallel()

	set := newSchemaSet(t, testIntegrations())
	document := defaultDocument()
	assertConformance(t, set, rootSchemaURL, set[rootSchemaURL], reflect.ValueOf(document), "")
}

// TestBlocksConformToSchema checks the schema of every block configured by the type of another
// package against that type and its defaults.
func TestBlocksConformToSchema(t *testing.T) {
	t.Parallel()

	set := newSchemaSet(t, testIntegrations())
	testCases := map[string]struct {
		url   string
		value any
	}{
		"destination": {
			url:   rootSchemaURL + ":destination",
			value: Destination{Config: catalog.DefaultConfig()},
		},
		"server": {
			url:   rootSchemaURL + ":server",
			value: server.DefaultConfig(),
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			schema, ok := set[tc.url]
			require.True(t, ok, "the schema of the %s block is registered", name)
			assertConformance(t, set, tc.url, schema, reflect.ValueOf(tc.value), "/"+name)
		})
	}
}

func TestIntegrationsConformToSchema(t *testing.T) {
	t.Parallel()

	integrations := append(Integrations(), testIntegrations()...)
	set := newSchemaSet(t, integrations)

	for _, integration := range integrations {
		t.Run(integration.Name, func(t *testing.T) {
			t.Parallel()

			url := sourceSchemaURL(integration.Name)
			schema := set[url]
			typeProperty, err := nestedObject(schema, keyProperties, keyType)
			require.NoError(t, err)
			assert.Equal(t, integration.Name, typeProperty[keyConst], "the source schema fixes type to the integration name")
			assert.Contains(t, schema[keyRequired], keyType)

			assertConformance(t, set, url, schema, reflect.ValueOf(integration.NewConfig()), "/source", keyType)
		})
	}
}

// TestConformanceDetectsDrift checks that assertConformance fails on the differences it guards
// against.
func TestConformanceDetectsDrift(t *testing.T) {
	t.Parallel()

	type config struct {
		Name    string     `json:"name"`
		Token   secret.Ref `json:"token"`
		Timeout settings.Duration
	}

	testCases := map[string]struct {
		schema string
		value  config
	}{
		"missing property": {
			schema: `{"type": "object", "properties": {"token": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}, "Timeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration"}}, "additionalProperties": false}`,
		},
		"extra property": {
			schema: `{"type": "object", "properties": {"name": {}, "other": {}, "token": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}, "Timeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration"}}, "additionalProperties": false}`,
		},
		"open object": {
			schema: `{"type": "object", "properties": {"name": {}, "token": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}, "Timeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration"}}}`,
		},
		"secret not referencing the definition": {
			schema: `{"type": "object", "properties": {"name": {}, "token": {"type": "string"}, "Timeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration"}}, "additionalProperties": false}`,
		},
		"different default": {
			schema: `{"type": "object", "properties": {"name": {"default": "other"}, "token": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}, "Timeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration"}}, "additionalProperties": false}`,
			value:  config{Name: "my-org"},
		},
		"undeclared default": {
			schema: `{"type": "object", "properties": {"name": {}, "token": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}, "Timeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration"}}, "additionalProperties": false}`,
			value:  config{Name: "my-org"},
		},
		"different duration default": {
			schema: `{"type": "object", "properties": {"name": {}, "token": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}, "Timeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration", "default": "1m"}}, "additionalProperties": false}`,
			value:  config{Timeout: settings.Duration(30 * time.Second)},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var schema map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.schema), &schema))

			recorder := &failureRecorder{}
			recorder.record(func(ct conformanceT) {
				assertConformance(ct, schemaSet{}, "", schema, reflect.ValueOf(tc.value), "")
			})
			assert.True(t, recorder.failed, "the drift is reported")
		})
	}
}
