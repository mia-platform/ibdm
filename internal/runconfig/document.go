// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"errors"
	"fmt"
	"io"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/server"
)

// DocumentVersion is the only version of the configuration document ibdm reads.
const DocumentVersion = 1

// Levels of the log block.
const (
	LogLevelTrace = "trace"
	LogLevelDebug = "debug"
	LogLevelInfo  = "info"
	LogLevelWarn  = "warn"
	LogLevelError = "error"
)

// rawSourceText is how a RawSource prints: the block may hold secret values.
const rawSourceText = "[source block]"

var errMarshalRawSource = errors.New("the source block is not written as JSON")

// Document is a configuration document, version 1.
type Document struct {
	// Schema is the schema of the document, for editors; it is ignored.
	Schema string `json:"$schema,omitempty"` //nolint:tagliatelle // the JSON Schema keyword
	// Version is the version of the document format.
	Version int `json:"version"`
	// Source is the source block as written, decoded into the configuration of its integration by
	// Load. Load clears it once decoded.
	Source RawSource `json:"source"`
	// Mappings selects the mappings applied to the data of the source.
	Mappings Mappings `json:"mappings"`
	// Destination is where the items are written.
	Destination Destination `json:"destination"`
	// Server is the HTTP server of run mode.
	Server server.Config `json:"server"`
	// Log configures the logging.
	Log Log `json:"log"`
}

// RawSource holds the JSON text of the source block. It never prints its content and is never
// written as JSON, because the block may hold secret values.
type RawSource []byte

// UnmarshalJSON keeps a copy of data.
func (s *RawSource) UnmarshalJSON(data []byte) error {
	*s = append((*s)[:0], data...)
	return nil
}

// MarshalJSON always fails: the block may hold secret values.
func (s RawSource) MarshalJSON() ([]byte, error) {
	return nil, errMarshalRawSource
}

// String returns a placeholder instead of the content.
func (s RawSource) String() string {
	return rawSourceText
}

// GoString returns a placeholder instead of the content.
func (s RawSource) GoString() string {
	return rawSourceText
}

// Format prints a placeholder instead of the content, for every verb.
func (s RawSource) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, rawSourceText)
}

// Mappings selects the mappings applied to the data of the source. A nil Include or Exclude means
// the field is absent from the document.
type Mappings struct {
	// Files are external mapping files or directories, always loaded in full.
	Files []string `json:"files,omitempty"`
	// Include lists the built-in mappings to use, or ["all"]; nil selects the default ones.
	Include *[]string `json:"include,omitempty"`
	// Exclude lists built-in mappings removed from the ones Include selects.
	Exclude *[]string `json:"exclude,omitempty"`
	// AllowSharedItemTypes allows several mappings to produce items of the same item type.
	AllowSharedItemTypes bool `json:"allowSharedItemTypes"`
}

// Log configures the logging.
type Log struct {
	// Level is the lowest level of the messages written: trace, debug, info, warn or error.
	Level string `json:"level"`
}

// LoggerLevel returns Level as a logger.Level.
func (l Log) LoggerLevel() logger.Level {
	return logger.LevelFromString(l.Level)
}

// defaultDocument returns the document every configuration is decoded over: the defaults of
// every block.
func defaultDocument() Document {
	return Document{
		Destination: defaultDestination(),
		Server:      server.DefaultConfig(),
		Log:         defaultLog(),
	}
}

// defaultLog returns the defaults of the log block.
func defaultLog() Log {
	return Log{Level: LogLevelInfo}
}
