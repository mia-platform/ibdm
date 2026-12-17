// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package settings holds the building blocks shared by every part of ibdm that is configured from
// the JSON configuration document: the Duration type, strict JSON decoding, the JSON Schema
// validator, the resolution of secret references and the errors that describe an invalid
// configuration.
//
// Secret settings are secret.Ref values from github.com/mia-platform/secret-go. Decoding a document
// only checks the shape of each reference; ResolveSecrets reads the values afterwards and reports
// every failure with the JSON path of the setting, never with the text of the underlying error,
// which may name the variable or the file that holds the secret.
//
// The package is a leaf: it imports no other ibdm package, so sources, destinations and the server
// can use its types without import cycles.
package settings
