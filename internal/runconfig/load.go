// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/settings"
)

// MaxDocumentSize is the largest configuration document Load reads, in bytes: 1 MiB.
const MaxDocumentSize = 1 << 20

const loggerName = "ibdm:runconfig"

// literalSecretMessage is logged in run mode for every secret written as a value in the document.
const literalSecretMessage = "a secret is written as a value in the configuration document: reference an environment variable or a file instead"

var (
	errDocumentTooLarge = fmt.Errorf("the document is larger than %d bytes", MaxDocumentSize)
	errInvalidMode      = errors.New("invalid mode")
	errUnknownSource    = errors.New("unknown source type")
	errNewConfig        = errors.New("the configuration constructor must return a non-nil pointer")
)

// LoadOptions changes how Load checks a document.
type LoadOptions struct {
	// Mode is the mode the document is loaded for. With settings.ModeNone, the rules common to
	// every mode are errors and the rules of each mode the integration supports are returned as
	// warnings. With a mode, the rules of that mode are errors too, and a mode the integration does
	// not support is an error.
	Mode settings.Mode
	// SchemaOnly stops once the document is checked against the schema and decoded: no secret is
	// read and the rules of the integration are not checked, so a document can be checked on a
	// machine that does not have its secrets.
	SchemaOnly bool
	// Logger receives the warnings about secrets written as values in run mode. When nil, nothing
	// is logged.
	Logger logger.Logger

	// integrations replaces the built-in integrations; for tests.
	integrations []Integration
}

// Loaded is a configuration document that passed every check Load ran.
type Loaded struct {
	// Document holds the blocks other than source, decoded with their defaults; its Source is
	// cleared.
	Document Document
	// Integration is the integration source.type selects.
	Integration Integration
	// Source is the configuration of the integration, as returned by Integration.NewConfig, with
	// its secrets resolved unless the document was loaded with SchemaOnly.
	Source any
	// Warnings are the rules of the modes not selected that the document does not follow.
	Warnings []Warning
}

// Warning is a rule of a mode that a document loaded without a mode does not follow.
type Warning struct {
	// Mode is the mode the rule belongs to.
	Mode settings.Mode
	// Message describes the rule.
	Message string
}

// String returns the warning as "warning (<mode>): <message>".
func (w Warning) String() string {
	return "warning (" + string(w.Mode) + "): " + w.Message
}

// secretHolder gives the secrets of a document their JSON paths.
type secretHolder struct {
	Source      any          `json:"source"`
	Destination *Destination `json:"destination"`
}

// Load reads a configuration document from r and checks it: its size (at most MaxDocumentSize),
// its JSON syntax, the schema, strict decoding of every block over its defaults, the mode, then,
// unless opts.SchemaOnly, the secrets and the rules of the destination and of the integration.
// Every error about the document matches settings.ErrInvalidConfiguration and names JSON paths,
// never the value or the reference of a secret.
func Load(r io.Reader, opts LoadOptions) (*Loaded, error) {
	if !opts.Mode.Valid() {
		return nil, fmt.Errorf("%w: %q", errInvalidMode, opts.Mode)
	}

	integrations, schema, err := opts.registry()
	if err != nil {
		return nil, err
	}

	data, err := readDocument(r)
	if err != nil {
		return nil, err
	}
	if err := validateSchema(schema, data); err != nil {
		return nil, err
	}

	loaded, err := decode(data, integrations)
	if err != nil {
		return nil, err
	}

	if !loaded.Integration.Supports(opts.Mode) {
		return nil, invalid(fmt.Errorf("%w: %s does not support %s: it %s", settings.ErrInvalidSetting,
			loaded.Integration.Name, opts.Mode, loaded.Integration.ModesDescription()))
	}
	if opts.SchemaOnly {
		return loaded, nil
	}

	holder := &secretHolder{Source: loaded.Source, Destination: &loaded.Document.Destination}
	if opts.Mode == settings.ModeRun {
		if err := warnLiteralSecrets(opts.Logger, holder); err != nil {
			return nil, err
		}
	}
	if err := settings.ResolveSecrets(holder); err != nil {
		return nil, settings.NewInvalidConfiguration(settings.FieldErrors(err))
	}

	if err := loaded.Document.Destination.validate(); err != nil {
		return nil, invalid(err)
	}
	warnings, err := validateIntegration(loaded.Integration, loaded.Source, opts.Mode)
	if err != nil {
		return nil, invalid(err)
	}
	loaded.Warnings = warnings
	return loaded, nil
}

// registry returns the integrations Load uses and their compiled schema.
func (opts LoadOptions) registry() ([]Integration, *settings.Schema, error) {
	if opts.integrations == nil {
		schema, err := builtinSchema()
		return Integrations(), schema, err
	}

	schema, err := newSchema(opts.integrations)
	return opts.integrations, schema, err
}

// readDocument reads the whole document from r, failing when it is larger than MaxDocumentSize.
func readDocument(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxDocumentSize+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read the configuration document: %w", err)
	}
	if len(data) > MaxDocumentSize {
		return nil, invalid(errDocumentTooLarge)
	}
	return data, nil
}

// validateSchema parses data and checks it against schema.
func validateSchema(schema *settings.Schema, data []byte) error {
	instance, err := settings.ParseJSON(data)
	if err != nil {
		return err
	}
	violations, err := schema.Validate(instance)
	if err != nil {
		return err
	}
	if len(violations) > 0 {
		return settings.NewInvalidConfiguration(violations)
	}
	return nil
}

// decode decodes data, already checked against the schema, over the defaults of every block, and
// the source block into the configuration of its integration.
func decode(data []byte, integrations []Integration) (*Loaded, error) {
	document := defaultDocument()
	if err := settings.DecodeStrict(data, &document); err != nil {
		return nil, err
	}

	var source map[string]json.RawMessage
	if err := json.Unmarshal(document.Source, &source); err != nil {
		return nil, invalid(err)
	}
	var sourceType string
	if err := json.Unmarshal(source[keyType], &sourceType); err != nil {
		return nil, invalid(err)
	}
	integration, ok := lookup(integrations, sourceType)
	if !ok {
		return nil, invalid(fmt.Errorf("%w: %q", errUnknownSource, sourceType))
	}

	// The type selects the integration and is not part of its configuration.
	delete(source, keyType)
	settingsData, err := json.Marshal(source)
	if err != nil {
		return nil, invalid(err)
	}

	config := integration.NewConfig()
	if value := reflect.ValueOf(config); value.Kind() != reflect.Pointer || value.IsNil() {
		return nil, fmt.Errorf("%w: %w: %s", errInvalidIntegration, errNewConfig, integration.Name)
	}
	if err := settings.DecodeStrict(settingsData, config); err != nil {
		return nil, err
	}

	document.Source = nil
	return &Loaded{Document: document, Integration: integration, Source: config}, nil
}

// warnLiteralSecrets logs the JSON path of every secret of holder written as a value.
func warnLiteralSecrets(log logger.Logger, holder *secretHolder) error {
	paths, err := settings.LiteralSecretPaths(holder)
	if err != nil {
		return err
	}
	if log == nil {
		log = logger.FromContext(context.Background())
	}
	log = log.WithName(loggerName)
	for _, path := range paths {
		log.Warn(literalSecretMessage, "path", path)
	}
	return nil
}

// validateIntegration checks the rules of integration for mode. Without a mode, the rules common
// to every mode are errors and those of each supported mode are returned as warnings.
func validateIntegration(integration Integration, config any, mode settings.Mode) ([]Warning, error) {
	if integration.Validate == nil {
		return nil, nil
	}
	if mode != settings.ModeNone {
		return nil, integration.Validate(config, mode)
	}

	if err := integration.Validate(config, settings.ModeNone); err != nil {
		return nil, err
	}
	var warnings []Warning
	for _, supported := range integration.Modes() {
		for _, failure := range splitJoined(integration.Validate(config, supported)) {
			warnings = append(warnings, Warning{Mode: supported, Message: failure.Error()})
		}
	}
	return warnings, nil
}

// splitJoined returns the errors joined in err by errors.Join, or err alone. An error wrapping
// several errors in one message, as fmt.Errorf with several %w does, is kept whole.
func splitJoined(err error) []error {
	if err == nil {
		return nil
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return []error{err}
	}

	members := joined.Unwrap()
	texts := make([]string, 0, len(members))
	for _, member := range members {
		texts = append(texts, member.Error())
	}
	if strings.Join(texts, "\n") != err.Error() {
		return []error{err}
	}
	return members
}

// invalid wraps err with settings.ErrInvalidConfiguration.
func invalid(err error) error {
	return fmt.Errorf("%w: %w", settings.ErrInvalidConfiguration, err)
}
