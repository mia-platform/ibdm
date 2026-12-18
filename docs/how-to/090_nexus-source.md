# Sonatype Nexus Repository Manager Integration

The Sonatype Nexus Repository Manager Integration of `ibdm` connects to
[Nexus Repository Manager](https://help.sonatype.com/en/automation.html#rest-api) via its REST API.
It supports both pull-based sync and real-time webhook events.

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

Performs a one-off synchronisation: fetches all configured data from the Nexus REST API and exits.

A failure while reading one repository is logged and does not stop the other repositories; the
failures are reported when the sync ends, and `ibdm sync` exits with a non-zero code. Components are
read page by page, so a failed page ends that repository: the images of the pages read before it
are still written. A failure while listing the repositories, or while reading the one set in
`specificRepository`, stops the sync at once.

### Run (Webhook Listener)

```sh
ibdm run --config config.json
```

Starts a long-running HTTP server that listens for inbound Nexus webhook events and streams
component changes to the Mia-Platform Catalog in real time.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `nexus`. |
| `connection.authMethod` | string | | always | `user-token`: a Nexus [user token](https://help.sonatype.com/en/user-tokens.html), sent as HTTP Basic Auth. |
| `connection.parameters.url` | URL | | always | The root of the Nexus instance, such as `https://nexus.example.com` or `http://nexus.example.com:8081`, with its context path when Nexus is served under one, such as `https://nexus.example.com/nexus`. The REST API is reached under `/service/rest` below it, and the items carry its host, port and context path. A URL that ends in `/service/rest`, or goes below it, is an error. |
| `connection.secrets.token-name` | secret | | always | The name code of the user token, sent as the HTTP Basic Auth username. |
| `connection.secrets.token-passcode` | secret | | always | The passcode of the user token, sent as the HTTP Basic Auth password. |
| `httpTimeout` | duration | `30s` | no | The timeout of every request to the Nexus REST API, such as `30s` or `1m`. Must be positive. |
| `specificRepository` | string | every repository | no | The only repository the sync reads. Cannot be empty. |
| `webhook.path` | string | `/nexus/webhook` | no | The HTTP path on which the webhook listener accepts inbound events. Must start with `/`. |
| `webhook.secret` | secret | | no | The HMAC-SHA1 secret for webhook signature validation: see [Signature Validation](#signature-validation). |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

The connection is used in both sync and run modes.

### Example

A document that syncs the Docker images of every repository and, in run mode, checks the signature
of every webhook delivery:

```json
{
  "version": 1,
  "source": {
    "type": "nexus",
    "connection": {
      "authMethod": "user-token",
      "parameters": {
        "url": "https://nexus.example.com"
      },
      "secrets": {
        "token-name": {"type": "env", "key": "NEXUS_TOKEN_NAME"},
        "token-passcode": {"type": "env", "key": "NEXUS_TOKEN_PASSCODE"}
      }
    },
    "webhook": {
      "secret": {"type": "env", "key": "NEXUS_WEBHOOK_SECRET"}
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
      "clientId": "ibdm-nexus",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

To sync a single repository, add `"specificRepository": "docker-hosted"` to the `source` block.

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
pair via HTTP Basic Auth. `connection.secrets.token-name` is sent as the username and
`connection.secrets.token-passcode` as the password.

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

When `webhook.secret` is set, each inbound request is validated against the
`X-Nexus-Webhook-Signature` header using HMAC-SHA1. Requests with a missing or invalid signature
are rejected with an HTTP error.

When `webhook.secret` is not set, requests without a signature are accepted, and requests
that carry one are rejected, because `ibdm` has no secret to verify them with. Without a secret the
webhook endpoint is unauthenticated: set one whenever the webhook path is reachable from outside a
trusted network.

To enable Nexus to send a signature, configure the **Secret Key** field when creating the webhook
in the Nexus administration UI.

## Internal Mappings

`ibdm` ships one internal mapping for Nexus (`ibdm mappings list nexus`):

- `dockerimages` — maps Docker image assets to Catalog items.

Select it with `mappings.include`:

```json
"mappings": {
  "include": ["dockerimages"]
}
```

For local development and debugging, write the results to the standard output with the `stdout`
destination: see [Standard Output](./020_destinations.md#standard-output).

The sync and the webhook both produce `dockerimages`, and only from Docker format components: the
webhook upserts the images of a created or updated component, and deletes them when the component
is deleted. `dockerimages` creates no relationship itself, but its items are the targets of the
relationships of the Console `services` and of the Sysdig `vulnerabilities`, which only resolve when
this integration publishes them.
