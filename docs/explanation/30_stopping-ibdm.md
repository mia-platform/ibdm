# Stopping `ibdm`

`ibdm` stops gracefully when it receives `SIGTERM`, the signal an orchestrator such as Kubernetes
sends before it removes a container, or `SIGINT`, the signal Ctrl-C sends in a terminal.
It stops taking in new data, sends to the destination what it has already read, stops its server
and its source, then exits.

## The Grace Period

Everything `ibdm` does after the signal is bounded by a grace period of 25 seconds.
When the grace period ends before the data already read reaches the destination, `ibdm` stops
anyway, logs a warning and exits with status `1`.

The grace period is fixed. It stays below the 30 seconds Kubernetes waits by default between the
termination signal and the kill, so `ibdm` can finish on its own. When `ibdm` runs in Kubernetes,
keep `terminationGracePeriodSeconds` of its pod at 30 seconds or more: with a shorter value the pod
can be killed while `ibdm` is still sending data.

A second signal does not wait for the grace period: the process is killed by it at once, and the
data not sent yet is lost.

## `ibdm sync`

When the signal arrives while the source is still reading, the sync is interrupted: the source
stops reading, and the items it has already handed over are mapped and sent to the destination.
The Mia-Care P4SaMD source reads a whole product before it hands over its items, so part of what it
has read can be dropped: see [What Can Still Be Lost](#what-can-still-be-lost).
The command prints `interrupted`, followed by the errors of the source if any, and exits with
status `128` plus the signal number: `143` for `SIGTERM`, `130` for `SIGINT`.
Running the sync again reads everything from the start.

When the signal arrives after the source has finished reading, the sync is not interrupted: the
items still being sent are sent, and the exit status is the one the sync would have had without
the signal.

## `ibdm run`

With a webhook source, the server stops at once: it accepts no new connection, and the readiness
route stops answering. The requests already received are answered, and the work they started
after the answer, such as reading more data from the source system, goes on until its items reach
the destination.

With an event-stream source, the source stops receiving events, and the events it has already
received are sent to the destination. The server that answers the health routes stops too.

In both cases `ibdm run` exits with status `0` once everything is sent. It does so too when the
signal arrives while a webhook source is still being set up, before the server starts.

## Exit Statuses

| Case | Exit status |
| --- | --- |
| `sync` completed, no signal | `0`, or `1` on error |
| `sync` interrupted by a signal while the source was reading | `143` for `SIGTERM`, `130` for `SIGINT` |
| `sync` that had finished reading when the signal arrived, all data sent | `0`, or `1` on error |
| `sync` that had finished reading when the signal arrived, grace period ended | `1` |
| `run` stopped by a signal, all data sent | `0` |
| `run` stopped by a signal, grace period ended | `1` |
| Second signal | killed by the signal: shells and Kubernetes report `143` or `130` |

## What Can Still Be Lost

- **Webhook work not finished within the grace period.** A webhook delivery is answered before
  its items are sent: when the grace period ends first, those items are not written, and the
  source system does not send the delivery again because it was answered. The next sync writes
  them.
- **Data not handed over by a sync.** An interrupted sync sends what the source has handed over, but
  not what it had not read yet; the next sync writes it. The Mia-Care P4SaMD source reads a whole
  product before it hands over its items, and stops handing them over at the signal: what it has
  read of the current product and not handed over yet is dropped, and the next sync writes it.
- **Events already handed over, for Pub/Sub and Event Hubs.** The Google Cloud Platform source does
  not acknowledge a Pub/Sub message it has not handed over to be sent, and the Microsoft Azure
  source does not checkpoint an Event Hubs event it has not handed over: both are delivered again to
  the next `ibdm` that reads the same subscription or consumer group. A message or event already
  handed over is acknowledged or checkpointed, so it is lost only when the grace period ends before
  its items are written.
- **Recomputes waiting for their delay, for Jira.** The Jira source recomputes the signals and
  hours of a project a while after its changes: the recomputes not started yet when the signal
  arrives are dropped, and those values stay as they were until the next change in the project or
  the next sync. See [Stopping](../how-to/150_jira-source.md#stopping) in the Jira guide.
- **Large operations, for Mia-Care P4SaMD.** The P4SaMD source reads many items again after an
  operation on many of them: the reading still running when the signal arrives is dropped, with a
  warning, and the next sync writes those items. The changes of single items are written. See
  [Webhook Events](../how-to/160_p4samd-source.md#webhook-events) in the P4SaMD guide.
