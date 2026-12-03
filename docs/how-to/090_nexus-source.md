# Sonatype Nexus Repository Manager Integration

The Sonatype Nexus Repository Manager Integration of `ibdm` connects to
[Nexus Repository Manager](https://help.sonatype.com/en/automation.html#rest-api) via its REST API.
It supports both pull-based sync and real-time webhook events.

## Commands

The commands below use every internal mapping shipped for the integration. To choose which of
them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

### Sync

```sh
ibdm sync nexus --include-internal-mappings=all
```

Performs a one-off synchronisation: fetches all configured data from the Nexus REST API and exits.

A failure while reading one repository is logged and does not stop the other repositories; the
failures are reported when the sync ends, and `ibdm sync` exits with a non-zero code. Components are
read page by page, so a failed page ends that repository: the images of the pages read before it
are still written. A failure while listing the repositories, or while reading the one set in
`NEXUS_SPECIFIC_REPOSITORY`, stops the sync at once.

### Run (Webhook Listener)

```sh
ibdm run nexus --include-internal-mappings=all
```

Starts a long-running HTTP server that listens for inbound Nexus webhook events and streams
component changes to the Mia-Platform Catalog in real time.

## Configuration

All configuration is read from environment variables.

### Environment Variables

| Env Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `NEXUS_URL_SCHEMA` | Yes | _(empty)_ | URL scheme of the Nexus instance (e.g. `https`). |
| `NEXUS_URL_HOST` | Yes | _(empty)_ | Hostname (and optional port) of the Nexus instance (e.g. `nexus.example.com`). No scheme, no trailing slash. |
| `NEXUS_TOKEN_NAME` | Yes | _(empty)_ | Nexus user token name — first part of a [user token](https://help.sonatype.com/en/user-tokens.html) pair. Sent as the HTTP Basic Auth username. |
| `NEXUS_TOKEN_PASSCODE` | Yes | _(empty)_ | Nexus user token passcode — second part of the token pair. Sent as the HTTP Basic Auth password. |
| `NEXUS_HTTP_TIMEOUT` | No | `30s` | Timeout for HTTP requests, parsed as a Go `time.Duration`. |
| `NEXUS_SPECIFIC_REPOSITORY` | No | _(empty)_ | Restrict sync to this single repository name. When not set, all repositories are iterated. |
| `NEXUS_WEBHOOK_SECRET` | No | _(empty)_ | HMAC-SHA1 secret for webhook signature validation. When set, every inbound request must carry a valid `X-Nexus-Webhook-Signature` header. When empty, unsigned requests are accepted and signed requests are rejected. |
| `NEXUS_WEBHOOK_PATH` | No | `/nexus/webhook` | HTTP path on which the webhook listener accepts inbound events. |

## Supported Data Types

| Type | Sync | Webhook |
| --- | --- | --- |
| `dockerimage` | ✅ | ✅ |

### `dockerimage`

One entry per Docker image component. The source emits one `dockerimage` item per component,
embedding all of its assets as a list under the `assets` key. Each item contains component-level
fields (`host`, `name`, `version`, `repository`, `format`, `tags`) plus an `assets` array where
each element is an asset object from the Nexus REST API. Mapping templates access the asset list
via `{{ .assets }}`. Components with no assets are skipped. Available in both sync and webhook modes.

In both sync and webhook modes the source operates on Docker repositories only — non-Docker
components are skipped.

## Authentication

The source authenticates using a [Nexus user token](https://help.sonatype.com/en/user-tokens.html)
pair via HTTP Basic Auth. `NEXUS_TOKEN_NAME` is sent as the username and `NEXUS_TOKEN_PASSCODE`
as the password.

To create a user token, navigate to your Nexus user profile and select **User Token** in the
left-hand menu. Click **Access user token** and copy the token name code and the token pass code.

The token must have read permissions on the repositories and components you intend to synchronise.

## Webhook Events

The webhook listener registers on `X-Nexus-Webhook-Id: rm:repository:component` events only.
All other event types are silently ignored.

| Action | Operation |
| --- | --- |
| `CREATED` | Upsert — fetches full component details from the REST API and emits one `dockerimage` item per component with all assets embedded. If the API call fails, the event is logged and skipped. |
| `UPDATED` | Upsert — same behaviour as `CREATED`: fetches full component details and emits one `dockerimage` item per component with all assets embedded. |
| `DELETED` | Delete — emits one `dockerimage` delete using the `host`, `name`, and `version` from the webhook payload. No API call is made. |

The event time recorded on each emitted item is taken from the `timestamp` field of the
webhook payload (RFC 3339 format). Events with a missing or unparsable timestamp are skipped.

### Signature Validation

When `NEXUS_WEBHOOK_SECRET` is set, each inbound request is validated against the
`X-Nexus-Webhook-Signature` header using HMAC-SHA1. Requests with a missing or invalid signature
are rejected with an HTTP error.

When `NEXUS_WEBHOOK_SECRET` is not set, requests without a signature are accepted, and requests
that carry one are rejected, because `ibdm` has no secret to verify them with. Without a secret the
webhook endpoint is unauthenticated: set one whenever the webhook path is reachable from outside a
trusted network.

To enable Nexus to send a signature, configure the **Secret Key** field when creating the webhook
in the Nexus administration UI.

## Internal Mappings

`ibdm` ships one internal mapping for Nexus (`ibdm mappings list nexus`):

- `dockerimages` — maps Docker image assets to Catalog items.

Select it with `--include-internal-mappings`:

```sh
ibdm sync nexus --include-internal-mappings=dockerimages
```

For local development and debugging, add the `--local-output` flag to send results to stdout:

```sh
ibdm sync nexus --include-internal-mappings=all --local-output
```

The sync and the webhook both produce `dockerimages`, and only from Docker format components: the
webhook upserts the images of a created or updated component, and deletes them when the component
is deleted. `dockerimages` creates no relationship itself, but its items are the targets of the
relationships of the Console `services` and of the Sysdig `vulnerabilities`, which only resolve when
this integration publishes them.
