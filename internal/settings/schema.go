// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// Messages of the violations whose library text would repeat the value of the document.
const (
	messageUnknownField = "unknown field"
	messageRequired     = "required"
	messageNotAllowed   = "not allowed"
	messageInvalidValue = "invalid value"
)

// maxDecimals is the number of decimals written for a fractional limit of the schema.
const maxDecimals = 6

var (
	errSchemaCompile = errors.New("cannot compile the configuration schema")
	errEmptyDocument = errors.New("the document is empty")
	errNotJSON       = errors.New("the document is not valid JSON")
)

// SchemaResource is one JSON Schema document, identified by its URL (a URN such as
// "urn:ibdm:config:v1"); schemas reference each other through these URLs, and nothing is fetched.
type SchemaResource struct {
	// URL identifies the document; it is the document's $id.
	URL string
	// Document is the JSON text of the schema.
	Document []byte
}

// SchemaOption changes how a Schema reports violations.
type SchemaOption func(*Schema)

// WithPatternMessage reports a value that does not match pattern with message, instead of the
// generic text that quotes the pattern.
func WithPatternMessage(pattern, message string) SchemaOption {
	return func(s *Schema) {
		s.patternMessages[pattern] = message
	}
}

// Schema validates JSON values against a set of JSON Schema documents (draft 2020-12, format
// assertions enabled). The documents are compiled once, the first time they are needed.
type Schema struct {
	rootURL         string
	resources       []SchemaResource
	patternMessages map[string]string

	compile  sync.Once
	compiled *jsonschema.Schema
	err      error
}

// NewSchema returns a Schema that validates against the document at rootURL, which, like every
// document it references, must be one of resources.
func NewSchema(rootURL string, resources []SchemaResource, opts ...SchemaOption) *Schema {
	schema := &Schema{
		rootURL:         rootURL,
		resources:       resources,
		patternMessages: make(map[string]string),
	}
	for _, opt := range opts {
		opt(schema)
	}
	return schema
}

// Compile compiles the documents, if not done yet, and reports whether they are valid schemas.
func (s *Schema) Compile() error {
	s.compile.Do(func() {
		s.compiled, s.err = compileSchema(s.rootURL, s.resources)
	})
	return s.err
}

// Validate checks instance, a JSON value as decoded by ParseJSON, and returns the violations
// sorted by path. Messages never quote a value of instance. The error reports a schema that does
// not compile.
func (s *Schema) Validate(instance any) ([]FieldError, error) {
	if err := s.Compile(); err != nil {
		return nil, err
	}

	err := s.compiled.Validate(instance)
	if err == nil {
		return nil, nil
	}

	var validationErr *jsonschema.ValidationError
	if !errors.As(err, &validationErr) {
		return []FieldError{{Message: messageInvalidValue}}, nil
	}

	violations := s.collect(validationErr, nil)
	sortFieldErrors(violations)
	return slices.Compact(violations), nil
}

// ParseJSON decodes data, which must hold exactly one JSON value, into the representation Schema
// validates: objects as map[string]any, arrays as []any and numbers as json.Number. Errors match
// ErrInvalidConfiguration and never quote data: a syntax error gives its byte offset only.
func ParseJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfiguration, parseError(err))
	}

	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfiguration, errTrailingData)
	}
	return value, nil
}

// parseError describes a decoding error of ParseJSON without the text of the document.
func parseError(err error) error {
	var syntaxErr *json.SyntaxError
	switch {
	case errors.Is(err, io.EOF):
		return errEmptyDocument
	case errors.As(err, &syntaxErr):
		return fmt.Errorf("%w at byte %d", errNotJSON, syntaxErr.Offset)
	default:
		return errNotJSON
	}
}

// compileSchema compiles the document at rootURL from resources.
func compileSchema(rootURL string, resources []SchemaResource) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()
	compiler.UseLoader(noLoader{})

	for _, resource := range resources {
		document, err := jsonschema.UnmarshalJSON(bytes.NewReader(resource.Document))
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errSchemaCompile, resource.URL, err)
		}
		if err := compiler.AddResource(resource.URL, document); err != nil {
			return nil, fmt.Errorf("%w: %w", errSchemaCompile, err)
		}
	}

	compiled, err := compiler.Compile(rootURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSchemaCompile, err)
	}
	return compiled, nil
}

// collect appends to violations one entry per leaf of the error tree.
func (s *Schema) collect(err *jsonschema.ValidationError, violations []FieldError) []FieldError {
	if len(err.Causes) > 0 {
		for _, cause := range err.Causes {
			violations = s.collect(cause, violations)
		}
		return violations
	}

	path := pointer(err.InstanceLocation)
	switch errorKind := err.ErrorKind.(type) {
	case *kind.AdditionalProperties:
		for _, property := range errorKind.Properties {
			violations = append(violations, FieldError{Path: path + "/" + escapePointerToken(property), Message: messageUnknownField})
		}
	case *kind.Required:
		for _, property := range errorKind.Missing {
			violations = append(violations, FieldError{Path: path + "/" + escapePointerToken(property), Message: messageRequired})
		}
	case *kind.FalseSchema:
		violations = append(violations, FieldError{Path: path, Message: messageNotAllowed})
	case *kind.Pattern:
		violations = append(violations, FieldError{Path: path, Message: s.patternMessage(errorKind.Want)})
	case *kind.Format:
		violations = append(violations, FieldError{Path: path, Message: "must be a valid " + errorKind.Want})
	default:
		violations = append(violations, FieldError{Path: path, Message: boundMessage(err)})
	}
	return violations
}

// boundMessage returns the message of a limit on numbers, lengths and counts, written without the
// thousands separators of the library's English messages, or the library's message for the other
// kinds.
func boundMessage(err *jsonschema.ValidationError) string {
	switch errorKind := err.ErrorKind.(type) {
	case *kind.Minimum:
		return "must be at least " + ratString(errorKind.Want)
	case *kind.Maximum:
		return "must be at most " + ratString(errorKind.Want)
	case *kind.ExclusiveMinimum:
		return "must be greater than " + ratString(errorKind.Want)
	case *kind.ExclusiveMaximum:
		return "must be less than " + ratString(errorKind.Want)
	case *kind.MultipleOf:
		return "must be a multiple of " + ratString(errorKind.Want)
	case *kind.MinLength:
		if errorKind.Want == 1 {
			return "must not be empty"
		}
		return "must be at least " + count(errorKind.Want, "character") + " long"
	case *kind.MaxLength:
		return "must be at most " + count(errorKind.Want, "character") + " long"
	case *kind.MinItems:
		return "must have at least " + count(errorKind.Want, "item")
	case *kind.MaxItems:
		return "must have at most " + count(errorKind.Want, "item")
	case *kind.MinProperties:
		return "must have at least " + count(errorKind.Want, "field")
	case *kind.MaxProperties:
		return "must have at most " + count(errorKind.Want, "field")
	default:
		return leafMessage(err)
	}
}

// ratString writes a number of a schema keyword in decimal.
func ratString(value *big.Rat) string {
	if value.IsInt() {
		return value.RatString()
	}
	return strings.TrimRight(value.FloatString(maxDecimals), "0")
}

// count returns n followed by noun, plural when n is not 1.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// patternMessage returns the message registered for pattern, or a generic one naming it.
func (s *Schema) patternMessage(pattern string) string {
	if message, ok := s.patternMessages[pattern]; ok {
		return message
	}
	return "must match the pattern " + pattern
}

// leafMessage returns the library's message of a validation error without causes. Only the kinds
// that do not quote the value of the document reach it: see collect.
func leafMessage(err *jsonschema.ValidationError) string {
	output := err.BasicOutput()
	if output == nil || output.Error == nil {
		return messageInvalidValue
	}
	return output.Error.String()
}

// pointer returns the JSON Pointer of the tokens of an instance location.
func pointer(tokens []string) string {
	var path strings.Builder
	for _, token := range tokens {
		path.WriteString("/")
		path.WriteString(escapePointerToken(token))
	}
	return path.String()
}

// noLoader refuses every URL that is not one of the resources: schemas are never fetched.
type noLoader struct{}

var _ jsonschema.URLLoader = noLoader{}

// Load fails for every url.
func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("%w: unknown schema %s", errSchemaCompile, url)
}
