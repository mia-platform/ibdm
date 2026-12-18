# Sysdig Secure Integration

The Sysdig Secure Integration of `ibdm` fetches vulnerability data for container images. It
supports two modes:

- **Sync** — pull-based: queries the Sysdig SysQL API on demand and exits.
- **Run (Webhook)** — push-based: starts an HTTP server that receives pipeline scan failure
  notifications from Sysdig, calls the Sysdig Vulnerability API to retrieve the full scan result,
  and forwards each vulnerability to the Catalog.

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configuration](#configuration). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

### Sync

```sh
ibdm sync --config config.json
```

Performs a one-off synchronisation: queries the Sysdig SysQL API for all image vulnerabilities
and exits.

A failure while reading one data type is logged and does not stop the other data types; the
failures are reported when the sync ends, and `ibdm sync` exits with a non-zero code. Vulnerabilities
are read page by page, so a failed page ends the sync of that data type: the vulnerabilities of the
pages read before it are still written. A request that exceeds `httpTimeout` counts as a failure.

### Run (Webhook Listener)

```sh
ibdm run --config config.json
```

Starts a long-running HTTP server that listens for inbound Sysdig pipeline failure notifications.
For each notification, IBDM calls the Sysdig Vulnerability API to retrieve the full scan result
and forwards each vulnerability to the pipeline.

## Internal Mappings and Their Dependencies

`ibdm mappings list sysdig` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

`vulnerabilities` is the only internal mapping: the sync queries every image vulnerability, and the
webhook handles the failed policy evaluations of Docker images. Its relationships point at the
`dockerimages` of the Nexus integration, and they only resolve when that integration publishes them.
The Catalog accepts such relationships without error.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `sysdig`. |
| `connection.authMethod` | string | | always | `api-token`: an API token, sent as a bearer token. |
| `connection.parameters.url` | URL | | always | The URL of the Sysdig Secure instance for the region of the account: see [Region URLs](#region-urls). The SysQL API is reached under `/api/sysql/v2/query` on it. |
| `connection.parameters.vulnerability-url` | URL | `url` | no | The URL the Vulnerability API is reached on in run mode, under `/secure/vulnerability/v1beta1/results`. |
| `connection.secrets.api-token` | secret | | always | The Sysdig API token sent to the SysQL API. |
| `connection.secrets.vulnerability-token` | secret | `api-token` | no | The token sent to the Vulnerability API in run mode. |
| `httpTimeout` | duration | `30s` | no | The timeout of every request to Sysdig Secure, such as `30s` or `1m`. Must be positive. |
| `pageSize` | integer | `1000` | no | The number of items requested per SysQL query page, from 1 to 1000. |
| `webhook.path` | string | `/sysdig/webhook` | no | The HTTP path on which IBDM listens for incoming Sysdig notifications. Must start with `/`. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

`url` and `api-token` are required in both sync and run modes. The two `vulnerability-` fields only
matter in run mode, and only when the Vulnerability API needs a different URL or token from the
SysQL API.

### Region URLs

`url` must match the region where the Sysdig account is hosted. Write it without a trailing slash:
the API paths are appended to it as they are.

| Region | URL |
| --- | --- |
| US East | `https://app.sysdigcloud.com` |
| US West | `https://us2.app.sysdig.com` |
| EU | `https://eu1.app.sysdig.com` |
| AP (Australia) | `https://app.au1.sysdig.com` |

### Example

A document for an account in the EU region, used by both `ibdm sync` and `ibdm run`:

```json
{
  "version": 1,
  "source": {
    "type": "sysdig",
    "connection": {
      "authMethod": "api-token",
      "parameters": {
        "url": "https://eu1.app.sysdig.com"
      },
      "secrets": {
        "api-token": {"type": "env", "key": "SYSDIG_API_TOKEN"}
      }
    }
  },
  "mappings": {
    "include": ["all"]
  },
  "destination": {
    "type": "catalog",
    "endpoint": "https://catalog.example.com/api/publish",
    "auth": {
      "method": "clientCredentials",
      "clientId": "ibdm-sysdig",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

To use a different token for the Vulnerability API in run mode, add it to `secrets`:

```json
"secrets": {
  "api-token": {"type": "env", "key": "SYSDIG_API_TOKEN"},
  "vulnerability-token": {"type": "file", "path": "/etc/ibdm/secrets/sysdig-vulnerability-token"}
}
```

## Authentication

### Sync

Authenticates with the SysQL API using `connection.secrets.api-token`, sent as
`Authorization: Bearer <token>` on every request.

### Webhook

Authenticates with the Vulnerability API using `connection.secrets.vulnerability-token`, or
`api-token` when it is not set, sent as `Authorization: Bearer <token>` on every enrichment request.

Incoming webhook requests from Sysdig carry no signature — no shared secret is required. The webhook
endpoint is therefore unauthenticated: publish it only where Sysdig can reach it and others cannot, or
behind a gateway that authenticates the requests.

## Supported Data Types

| Type | Sync | Webhook |
| --- | --- | --- |
| `vulnerability` | ✅ | ✅ |

## Webhook Events

IBDM processes Sysdig webhook notifications whose `event.id` **or** `event.eventData.name` equals
`Pipeline Failure Alerts`. All other events are silently ignored.

| Event | Produces |
| --- | --- |
| `Pipeline Failure Alerts` | `vulnerability` upsert (one per vulnerability) |

When a matching notification arrives, IBDM:

1. Extracts the result ID from the `event.url` field (the segment between `results/` and `/overview`).
1. Calls `GET /secure/vulnerability/v1beta1/results/{resultId}` on `vulnerability-url` to retrieve
   the full scan result.
1. Skips the result if `result.type` is not `dockerImage` or `result.policyEvaluationsResult` is
   not `failed`.
1. Emits one `vulnerability` upsert per vulnerability entry, with the following structure:

```json
{
  "vuln": { "<full vulnerability object>" },
  "img": { "imageReference": "<pullString>" }
}
```

The event timestamp is derived from the notification's `timestamp` field (microseconds, converted
to milliseconds).

## Data Structure

Each `vulnerability` item emitted by both sync and webhook modes exposes the same fields in the
mapping context:

- `.vuln` — full vulnerability object (name, severity, CVSS score, dates, exploitability, …)
- `.img.imageReference` — container image pull string (e.g. `registry.example.com/app:v1.0.0`)
