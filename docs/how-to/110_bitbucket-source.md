# Bitbucket Source

The Bitbucket source connects IBDM to [Bitbucket Cloud](https://bitbucket.org/) to synchronise repository and
pipeline data into the Mia-Platform Catalog. It supports both pull-based sync (REST API) and real-time webhook events.

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configuration](#configuration). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

### Sync

```bash
ibdm sync --config config.json
```

Performs a one-off synchronisation: fetches all configured data from the Bitbucket REST API and exits.

#### Failures During a Sync

A failure while reading a part of Bitbucket is logged and does not stop the other parts; the
failures are reported when the sync ends, and `ibdm sync` exits with a non-zero code. What a failure
skips depends on the call:

- a page of workspaces that cannot be read ends the workspace discovery: the workspaces of the
  earlier pages are synced, the later ones are not read;
- a page of repositories that cannot be read ends that workspace: the repositories of the earlier
  pages are kept, the later ones are not read, and the next workspace is read;
- a page of pipelines that cannot be read ends the pipelines of that repository, and the next
  repository is read.

A request that exceeds `httpTimeout` counts as a failure.

### Run (Webhook Listener)

```bash
ibdm run --config config.json
```

Starts a long-running HTTP server that listens for inbound Bitbucket webhook events.

## Internal Mappings and Their Dependencies

`ibdm mappings list bitbucket` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) | Its relationships point at |
| --- | --- | --- | --- |
| `repositories` | yes | yes, on `repo:push`, `repo:updated` and `pullrequest:fulfilled` | — |
| `pipelines` | yes, for every repository | no | `repositories` |

The sync walks the repositories of the workspaces as soon as either mapping is selected, and fetches
the pipelines of each repository while walking them. Selecting `pipelines` alone works: the
repositories are listed without being written. Their pipelines then relate to repository items that
nothing creates, unless `repositories` is selected too.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `bitbucket`. |
| `connection.authMethod` | string | | always | `access-token` or `api-token`: see [Authentication](#authentication). |
| `connection.parameters.api-url` | URL | `https://api.bitbucket.org` | no | The root of the REST API every request path, such as `/2.0/repositories`, is appended to. A path that is, ends in or goes below `/2.0` is an error. |
| `connection.parameters.username` | string | | with `api-token` | The username sent with the `api-token` secret. |
| `connection.secrets.access-token` | secret | | with `access-token` | A repository, project or workspace access token. |
| `connection.secrets.api-token` | secret | | with `api-token` | The token sent with the username, such as an API token or an app password. |
| `workspace` | string | every workspace | no | The slug of the only workspace a sync reads: see [Workspace Filtering](#workspace-filtering). Cannot be empty. |
| `httpTimeout` | duration | `30s` | no | The timeout of every request to the REST API, such as `30s` or `1m`. Must be positive. |
| `webhook.path` | string | `/bitbucket/webhook` | no | The HTTP path for incoming webhook events. Must start with `/`. |
| `webhook.secret` | secret | | in run mode | The secret of the webhook, which signs every delivery. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

### Authentication

The Bitbucket source supports two authentication methods, selected by `connection.authMethod`. A
field of the other method is an error.

#### Access Token

`access-token` sends `connection.secrets.access-token`, a Bitbucket access token (workspace, project
or repository scope), as `Authorization: Bearer <token>`:

```json
"connection": {
  "authMethod": "access-token",
  "secrets": {
    "access-token": {"type": "env", "key": "BITBUCKET_ACCESS_TOKEN"}
  }
}
```

#### API Token

`api-token` sends `connection.parameters.username`, the Bitbucket username, and
`connection.secrets.api-token`, an API token or app password, with HTTP Basic Authentication:

```json
"connection": {
  "authMethod": "api-token",
  "parameters": {
    "username": "ibdm-reader"
  },
  "secrets": {
    "api-token": {"type": "env", "key": "BITBUCKET_API_TOKEN"}
  }
}
```

### Example

A document that syncs the repositories and pipelines of the `my-org` workspace with a workspace
access token and, in run mode, receives the webhook on the default path:

```json
{
  "version": 1,
  "source": {
    "type": "bitbucket",
    "connection": {
      "authMethod": "access-token",
      "secrets": {
        "access-token": {"type": "env", "key": "BITBUCKET_ACCESS_TOKEN"}
      }
    },
    "workspace": "my-org",
    "webhook": {
      "secret": {"type": "env", "key": "BITBUCKET_WEBHOOK_SECRET"}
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
      "clientId": "ibdm-bitbucket",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

## Supported Data Types

| Type | Sync | Webhook |
| --- | --- | --- |
| `repository` | ✅ | ✅ |
| `pipeline` | ✅ | ❌ |

## Webhook Events

| Event Key | Produces |
| --- | --- |
| `repo:push` | `repository` upsert |
| `repo:updated` | `repository` upsert |
| `pullrequest:fulfilled` | `repository` upsert |

## Workspace Filtering

When `workspace` is set, the sync process is restricted to that single workspace.
When it is not set, IBDM calls `GET /2.0/user/workspaces` to enumerate all accessible workspaces
automatically. Setting `workspace` also means the token does not need workspace-listing permissions.
