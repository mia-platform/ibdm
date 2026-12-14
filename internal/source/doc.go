// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package source defines the contracts and helpers used to implement ibdm data sources.
// Sources expose event streams, sync processes, webhooks setup and optional shutdown semantics through shared interfaces.
//
// # Shutdown
//
// When ibdm stops, the context passed to a Source is cancelled and the pipeline closes the results
// channel once no sender can remain. A send on a closed channel panics, so a Source follows three
// rules:
//   - every send on results selects on the context, so it does not block once ibdm is stopping;
//   - a Source never sends after the method that received results has returned, so
//     [SyncableSource.StartSyncProcess] and [EventSource.StartEventStream] return only after their
//     last send, once every goroutine they started has ended or can no longer send;
//   - a webhook handler starts the work that goes on after it returns with
//     [github.com/mia-platform/ibdm/internal/inflight.Go] on the handler context, never with a plain
//     go statement, so the server waits for that work before the channel is closed.
package source
