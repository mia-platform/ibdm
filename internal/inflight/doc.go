// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package inflight tracks work that goes on after the request that started it has been answered.
//
// A webhook handler answers as soon as the delivery is authenticated and accepted, then processes
// it in the background: it may call the upstream API and send the resulting items to the pipeline.
// Nothing waits for that work once the response is sent, so a shutdown would cut it off and lose
// the items it was about to send. A [Group] records that work so that a shutdown can wait for it.
//
// The server puts its Group in the context of every webhook handler with [WithGroup], and the
// sources start their background work with the package-level [Go], which uses the Group found in
// the context. Without a Group in the context, as when a handler is called directly by a test,
// [Go] runs the work in a plain goroutine.
package inflight
