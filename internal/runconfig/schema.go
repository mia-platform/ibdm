// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/mia-platform/ibdm/internal/settings"
)

// URNs of the schema documents. They are identifiers only: nothing is fetched.
const (
	rootSchemaURL        = "urn:ibdm:config:v1"
	sourceSchemaURLStart = rootSchemaURL + ":source:"
)

// Keys of the JSON Schema documents changed or read by this package.
const (
	keyID         = "$id"
	keySchema     = "$schema"
	keyDefs       = "$defs"
	keyProperties = "properties"
	keyAllOf      = "allOf"
	keyIf         = "if"
	keyThen       = "then"
	keyRef        = "$ref"
	keyRequired   = "required"
	keyConst      = "const"
	keyEnum       = "enum"
	keyType       = "type"
	keySource     = "source"
)

// Patterns of the shared definitions, and the messages that replace the pattern in violations.
const (
	durationPattern     = `^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	absolutePathPattern = `^(/|[A-Za-z]:\\)`
	httpURLPattern      = `^https?://`
)

const (
	schemaDir      = "schema/"
	rootSchemaFile = schemaDir + "ibdm.schema.json"
	bundleIndent   = "  "
)

// blockSchemas are the schema documents of the blocks other than source, by $defs name in the
// bundled schema.
var blockSchemas = []struct {
	name string
	url  string
	file string
}{
	{name: "mappings", url: rootSchemaURL + ":mappings", file: schemaDir + "mappings.schema.json"},
	{name: "destination", url: rootSchemaURL + ":destination", file: schemaDir + "destination.schema.json"},
	{name: "server", url: rootSchemaURL + ":server", file: schemaDir + "server.schema.json"},
	{name: "log", url: rootSchemaURL + ":log", file: schemaDir + "log.schema.json"},
}

var errSchemaDocument = errors.New("invalid schema document")

//go:embed schema/*.json
var schemaFiles embed.FS

// builtinSchema is the schema of the documents of the built-in integrations, compiled once.
var builtinSchema = sync.OnceValues(func() (*settings.Schema, error) {
	return newSchema(Integrations())
})

// BundledSchema returns the JSON Schema of the configuration document as one self-contained
// document: the schemas of the blocks and of every integration are embedded under $defs, keeping
// their $id, so the references between them resolve inside the document.
func BundledSchema() ([]byte, error) {
	return bundledSchema(Integrations())
}

// newSchema returns the validator of the documents of integrations.
func newSchema(integrations []Integration) (*settings.Schema, error) {
	resources, err := schemaResources(integrations)
	if err != nil {
		return nil, err
	}

	schema := settings.NewSchema(rootSchemaURL, resources, schemaOptions()...)
	if err := schema.Compile(); err != nil {
		return nil, err
	}
	return schema, nil
}

// schemaOptions returns the options of the validators of documents.
func schemaOptions() []settings.SchemaOption {
	return []settings.SchemaOption{
		settings.WithPatternMessage(durationPattern, "must be a duration such as 30s or 1m30s"),
		settings.WithPatternMessage(absolutePathPattern, "must be an absolute path"),
		settings.WithPatternMessage(httpURLPattern, "must be an http or https URL"),
	}
}

// schemaResources returns the root schema, completed with the integrations, and the schema of
// every block and integration.
func schemaResources(integrations []Integration) ([]settings.SchemaResource, error) {
	root, err := rootSchema(integrations)
	if err != nil {
		return nil, err
	}
	rootDocument, err := json.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSchemaDocument, err)
	}

	resources := []settings.SchemaResource{{URL: rootSchemaURL, Document: rootDocument}}
	for _, block := range blockSchemas {
		document, err := schemaFiles.ReadFile(block.file)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errSchemaDocument, err)
		}
		resources = append(resources, settings.SchemaResource{URL: block.url, Document: document})
	}
	for _, integration := range integrations {
		schema, err := integrationSchema(integration)
		if err != nil {
			return nil, err
		}
		document, err := json.Marshal(schema)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errSchemaDocument, err)
		}
		resources = append(resources, settings.SchemaResource{URL: sourceSchemaURL(integration.Name), Document: document})
	}
	return resources, nil
}

// bundledSchema returns the root schema of integrations with every other schema embedded under
// $defs.
func bundledSchema(integrations []Integration) ([]byte, error) {
	root, err := rootSchema(integrations)
	if err != nil {
		return nil, err
	}
	defs, ok := root[keyDefs].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: the root schema has no %s", errSchemaDocument, keyDefs)
	}

	for _, block := range blockSchemas {
		schema, err := readSchemaFile(block.file)
		if err != nil {
			return nil, err
		}
		delete(schema, keySchema)
		defs[block.name] = schema
	}
	for _, integration := range integrations {
		schema, err := integrationSchema(integration)
		if err != nil {
			return nil, err
		}
		delete(schema, keySchema)
		defs["source-"+integration.Name] = schema
	}

	bundle, err := json.MarshalIndent(root, "", bundleIndent)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSchemaDocument, err)
	}
	return append(bundle, '\n'), nil
}

// rootSchema returns the root schema with source.type limited to the names of integrations and
// one rule per integration that applies its schema to the source block.
func rootSchema(integrations []Integration) (map[string]any, error) {
	if err := validateIntegrations(integrations); err != nil {
		return nil, err
	}

	root, err := readSchemaFile(rootSchemaFile)
	if err != nil {
		return nil, err
	}
	sourceType, err := nestedObject(root, keyProperties, keySource, keyProperties, keyType)
	if err != nil {
		return nil, err
	}

	sorted := sortedIntegrations(integrations)
	names := make([]any, 0, len(sorted))
	rules := make([]any, 0, len(sorted))
	for _, integration := range sorted {
		names = append(names, integration.Name)
		rules = append(rules, sourceRule(integration.Name))
	}
	sourceType[keyEnum] = names
	if len(rules) > 0 {
		root[keyAllOf] = rules
	}
	return root, nil
}

// sourceRule returns the rule that applies the schema of the integration named name to a source
// block of that type.
func sourceRule(name string) map[string]any {
	return map[string]any{
		keyIf: map[string]any{
			keyRequired: []any{keySource},
			keyProperties: map[string]any{
				keySource: map[string]any{
					keyRequired:   []any{keyType},
					keyProperties: map[string]any{keyType: map[string]any{keyConst: name}},
				},
			},
		},
		keyThen: map[string]any{
			keyProperties: map[string]any{
				keySource: map[string]any{keyRef: sourceSchemaURL(name)},
			},
		},
	}
}

// integrationSchema returns the schema of integration with its $id set.
func integrationSchema(integration Integration) (map[string]any, error) {
	var schema map[string]any
	if err := json.Unmarshal(integration.Schema, &schema); err != nil || schema == nil {
		return nil, fmt.Errorf("%w: the schema of %s is not a JSON object", errSchemaDocument, integration.Name)
	}

	url := sourceSchemaURL(integration.Name)
	if id, ok := schema[keyID]; ok && id != url {
		return nil, fmt.Errorf("%w: the schema of %s must have %s %q", errSchemaDocument, integration.Name, keyID, url)
	}
	schema[keyID] = url
	return schema, nil
}

// sourceSchemaURL returns the URN of the schema of the integration named name.
func sourceSchemaURL(name string) string {
	return sourceSchemaURLStart + name
}

// readSchemaFile returns an embedded schema document as a new map.
func readSchemaFile(name string) (map[string]any, error) {
	data, err := schemaFiles.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSchemaDocument, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errSchemaDocument, name, err)
	}
	return schema, nil
}

// nestedObject returns the object found in document by following keys.
func nestedObject(document map[string]any, keys ...string) (map[string]any, error) {
	current := document
	for _, key := range keys {
		next, ok := current[key].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: no object at %s", errSchemaDocument, key)
		}
		current = next
	}
	return current, nil
}
