// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	// documentFileMode is the mode of the configuration documents and secret files the tests write.
	documentFileMode = 0o600
)

// configDocument is the configuration document of one ibdm process, and the environment of that
// process: the variables read by its {"type": "env"} secrets. They are set only in the
// environment of the process, never in the one of the test.
type configDocument struct {
	Version     int            `json:"version"`
	Source      map[string]any `json:"source"`
	Mappings    *mappingsBlock `json:"mappings,omitempty"`
	Destination map[string]any `json:"destination"`
	Server      map[string]any `json:"server,omitempty"`
	Log         map[string]any `json:"log,omitempty"`

	env map[string]string
}

// mappingsBlock is the mappings block of a document.
type mappingsBlock struct {
	Files                []string `json:"files,omitempty"`
	Include              []string `json:"include,omitempty"`
	Exclude              []string `json:"exclude,omitempty"`
	AllowSharedItemTypes bool     `json:"allowSharedItemTypes,omitempty"`
}

// newDocument returns a document of the integration sourceType that writes to catalog, with the
// client credentials flow, and logs at debug level, so failures are easy to diagnose. The test fills the rest of the source block.
func newDocument(sourceType string, catalog *fakeCatalog) *configDocument {
	doc := &configDocument{
		Version: 1,
		Source:  map[string]any{"type": sourceType},
		Log:     map[string]any{"level": levelDebug},
		env:     map[string]string{},
	}
	doc.Destination = catalog.destination(doc)
	return doc
}

// envSecret returns a secret reading the variable name, which is set to value in the environment
// of the process.
func (d *configDocument) envSecret(name, value string) map[string]any {
	d.env[name] = value
	return map[string]any{"type": "env", "key": name}
}

// connection returns the connection block of the source, creating it when missing.
func (d *configDocument) connection() map[string]any {
	return object(d.Source, "connection")
}

// withMappings sets the mappings block and returns the document.
func (d *configDocument) withMappings(block mappingsBlock) *configDocument {
	d.Mappings = &block
	return d
}

// write writes the document to a file of a new temporary directory and returns its absolute path.
func (d *configDocument) write(t *testing.T) string {
	t.Helper()

	content, err := json.MarshalIndent(d, "", "  ")
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, content, documentFileMode))
	return path
}

// object returns the object at key of parent, creating it when missing.
func object(parent map[string]any, key string) map[string]any {
	child, ok := parent[key].(map[string]any)
	if !ok {
		child = map[string]any{}
		parent[key] = child
	}
	return child
}

// includeAll selects every internal mapping.
func includeAll() mappingsBlock {
	return include("all")
}

// include selects the internal mappings names.
func include(names ...string) mappingsBlock {
	return mappingsBlock{Include: names}
}

// excluding removes names from the internal mappings the block selects.
func (m mappingsBlock) excluding(names ...string) mappingsBlock {
	m.Exclude = names
	return m
}

// withFiles adds the external mapping files or directories paths, relative to the package
// directory, as the absolute paths a document requires.
func (m mappingsBlock) withFiles(t *testing.T, paths ...string) mappingsBlock {
	t.Helper()

	files := append([]string{}, m.Files...)
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		require.NoError(t, err)
		files = append(files, absolute)
	}
	m.Files = files
	return m
}

// allowingSharedItemTypes lets several mappings write the same item type.
func (m mappingsBlock) allowingSharedItemTypes() mappingsBlock {
	m.AllowSharedItemTypes = true
	return m
}
