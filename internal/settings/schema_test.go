// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRootURL   = "urn:example:root"
	testDefsURL   = "urn:example:defs"
	testPathRegex = "^/"
)

var testResources = []SchemaResource{
	{
		URL: testRootURL,
		Document: []byte(`{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type": "object",
			"properties": {
				"name": {"type": "string", "pattern": "^[a-z-]+$"},
				"path": {"$ref": "urn:example:defs#/$defs/path"},
				"url": {"type": "string", "format": "uri"},
				"count": {"type": "integer", "minimum": 1},
				"ratio": {"type": "number", "exclusiveMinimum": 0, "exclusiveMaximum": 1.5, "multipleOf": 0.25},
				"tags": {"type": "array", "minItems": 2, "maxItems": 3, "items": {"type": "string", "minLength": 2, "maxLength": 4}},
				"labels": {"type": "object", "minProperties": 1, "maxProperties": 1},
				"forbidden": false,
				"nested": {
					"type": "object",
					"properties": {"token": {"type": "string"}},
					"required": ["token"],
					"additionalProperties": false
				}
			},
			"required": ["name"],
			"additionalProperties": false
		}`),
	},
	{
		URL:      testDefsURL,
		Document: []byte(`{"$defs": {"path": {"type": "string", "pattern": "^/"}}}`),
	},
}

func TestSchemaValidate(t *testing.T) {
	t.Parallel()

	schema := NewSchema(testRootURL, testResources, WithPatternMessage(testPathRegex, "must be an absolute path"))

	testCases := map[string]struct {
		document string
		expected []FieldError
	}{
		"valid": {
			document: `{"name": "my-org", "path": "/etc/example", "count": 2, "nested": {"token": "x"}}`,
		},
		"not an object": {
			document: `[]`,
			expected: []FieldError{{Path: "", Message: "got array, want object"}},
		},
		"every violation sorted by path": {
			document: `{"path": "relative/my-secret-path", "url": "not a url my-secret-url", "count": 0, "forbidden": 1, "extra": true, "nested": {"other": 1}}`,
			expected: []FieldError{
				{Path: "/count", Message: "must be at least 1"},
				{Path: "/extra", Message: "unknown field"},
				{Path: "/forbidden", Message: "not allowed"},
				{Path: "/name", Message: "required"},
				{Path: "/nested/other", Message: "unknown field"},
				{Path: "/nested/token", Message: "required"},
				{Path: "/path", Message: "must be an absolute path"},
				{Path: "/url", Message: "must be a valid uri"},
			},
		},
		"limits": {
			document: `{"name": "my-org", "ratio": 1.6, "tags": ["a", "abcdef", "ab", "ab"], "labels": {}}`,
			expected: []FieldError{
				{Path: "/labels", Message: "must have at least 1 field"},
				{Path: "/ratio", Message: "must be a multiple of 0.25"},
				{Path: "/ratio", Message: "must be less than 1.5"},
				{Path: "/tags", Message: "must have at most 3 items"},
				{Path: "/tags/0", Message: "must be at least 2 characters long"},
				{Path: "/tags/1", Message: "must be at most 4 characters long"},
			},
		},
		"more limits": {
			document: `{"name": "my-org", "ratio": 0, "tags": ["ab"], "labels": {"a": 1, "b": 2}}`,
			expected: []FieldError{
				{Path: "/labels", Message: "must have at most 1 field"},
				{Path: "/ratio", Message: "must be greater than 0"},
				{Path: "/tags", Message: "must have at least 2 items"},
			},
		},
		"pattern without a registered message": {
			document: `{"name": "My Secret Name"}`,
			expected: []FieldError{{Path: "/name", Message: "must match the pattern ^[a-z-]+$"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			instance, err := ParseJSON([]byte(tc.document))
			require.NoError(t, err)

			violations, err := schema.Validate(instance)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, violations)
			for _, violation := range violations {
				assert.NotContains(t, violation.Message, "my-secret", "messages never quote the document")
				assert.NotContains(t, violation.Message, "My Secret")
			}
		})
	}
}

func TestSchemaCompileErrors(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		resources []SchemaResource
	}{
		"unknown reference": {
			resources: []SchemaResource{{URL: testRootURL, Document: []byte(`{"$ref": "urn:example:missing"}`)}},
		},
		"not JSON": {
			resources: []SchemaResource{{URL: testRootURL, Document: []byte(`{`)}},
		},
		"invalid schema": {
			resources: []SchemaResource{{URL: testRootURL, Document: []byte(`{"type": 1}`)}},
		},
		"no root": {
			resources: []SchemaResource{{URL: testDefsURL, Document: []byte(`{}`)}},
		},
		"duplicate resource": {
			resources: []SchemaResource{
				{URL: testRootURL, Document: []byte(`{}`)},
				{URL: testRootURL, Document: []byte(`{}`)},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			schema := NewSchema(testRootURL, tc.resources)
			require.ErrorIs(t, schema.Compile(), errSchemaCompile)

			_, err := schema.Validate(map[string]any{})
			require.ErrorIs(t, err, errSchemaCompile, "the compile error is kept")
		})
	}
}

func TestParseJSON(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input    string
		expected string
	}{
		"empty":    {input: "", expected: "invalid configuration: the document is empty"},
		"syntax":   {input: `{"token": my-secret-value}`, expected: "invalid configuration: the document is not valid JSON at byte 11"},
		"trailing": {input: `{} {"token": "my-secret-value"}`, expected: "invalid configuration: unexpected data after the JSON value"},
		"cut":      {input: `{"token": "my-secret-val`, expected: "invalid configuration: the document is not valid JSON"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := ParseJSON([]byte(tc.input))
			require.ErrorIs(t, err, ErrInvalidConfiguration)
			assert.Equal(t, tc.expected, err.Error())
		})
	}

	value, err := ParseJSON([]byte(`{"count": 3}`))
	require.NoError(t, err)
	assert.Equal(t, "3", value.(map[string]any)["count"].(interface{ String() string }).String(), "numbers are kept as json.Number")
}
