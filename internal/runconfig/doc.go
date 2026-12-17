// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package runconfig loads the JSON configuration document of an ibdm process.
//
// A document, version 1, selects one integration through source.type and configures it, the
// mappings, the destination, the HTTP server of run mode and the log level. Load checks a document
// in layers: the JSON Schema (the root schema of this package plus the schema of each registered
// integration), strict decoding into the Go types, the resolution of the secret references and
// the rules of the integration for the mode it runs in.
//
// The integrations are listed explicitly in integrations.go; Integrations and Lookup expose them.
// BundledSchema returns the whole schema as one self-contained document.
package runconfig
