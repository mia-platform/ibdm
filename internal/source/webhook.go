// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package source

import (
	"context"
	"net/http"
)

// WebhookHandler processes one webhook delivery. The delivery is answered when the handler
// returns: a non-nil error rejects it.
//
// Work that goes on after the handler returns, such as calling the upstream API and sending the
// resulting items, is started with [github.com/mia-platform/ibdm/internal/inflight.Go] on ctx, never
// with a plain go statement: the server waits for that work when it stops, before the results
// channel is closed, while a plain goroutine could send on the closed channel and panic. Its sends
// on the results channel select on ctx, which is cancelled when ibdm stops.
type WebhookHandler func(ctx context.Context, headers http.Header, body []byte) error

// Webhook describes the HTTP route a [WebhookSource] serves and the handler of its deliveries.
type Webhook struct {
	Method  string
	Path    string
	Handler WebhookHandler
}
