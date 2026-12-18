# Mia-Platform Console Integration

The Mia-Platform Console Integration of `ibdm` can work in two modes:

- receiving webhooks from the Console to react to events (e.g. project creation)
- syncing data via the Console APIs (projects, configurations)

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configuration](#configuration). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

If you want to start listening for webhooks:

```sh
ibdm run --config config.json
```

If you want to start a sync process to fetch data from the Console APIs:

```sh
ibdm sync --config config.json
```

## Internal Mappings and Their Dependencies

`ibdm mappings list console` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) | Its relationships point at |
| --- | --- | --- | --- |
| `projects` | yes | yes, on project and configuration events | — |
| `revisions` | yes, every revision of every project | yes, on configuration events | `projects` |
| `services` | yes, from the default branch revision only | yes, on configuration events of the default branch | `projects`, `revisions`, and the `dockerimages` of the Nexus integration |
| `custom-resources` | yes, from the default branch revision only | yes, on configuration events of the default branch | `projects`, `revisions` |
| `clusters` | yes | no | — |
| `cluster-project-relationships` | yes | no | `clusters`, `projects` |

The sync runs two independent walks:

- the **project walk** reads every project. It runs as soon as one of `projects`, `revisions`,
  `services` or `custom-resources` is selected. It reads the revisions of a project only when
  `revisions`, `services` or `custom-resources` is selected, and only the configuration of the
  project's default branch, only when `services` or `custom-resources` is selected. Each type works on
  its own: selecting `services` alone still walks the projects and revisions, without writing them.
- the **cluster walk** reads the clusters of every tenant. It runs when `clusters` or
  `cluster-project-relationships` is selected, and `cluster-project-relationships` alone still works.

A failure while reading the project list, a project's revisions, a configuration, the tenant list or a
tenant's clusters is logged and skips only that part: the other parts are still written, and the
failures are reported when the sync ends, with a non-zero exit code.

The webhook only receives project and configuration events, so `clusters` and
`cluster-project-relationships` are only produced by `ibdm sync`. Configuration events are
only handled when `revisions`, `services` or `custom-resources` is selected.

A relationship can point at an item that nothing creates: selecting `services` without `projects` and
`revisions` creates relationships towards project and revision items that do not exist, and the
relationships towards Docker images only resolve when the Nexus integration publishes them. The
Catalog accepts such relationships without error.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `console`. |
| `connection.authMethod` | string | | always | `client-credentials` or `none`: see [Authentication](#authentication). |
| `connection.parameters.endpoint` | URL | | always | The base API URL of the Mia-Platform Console, including its API path prefix, such as `https://console.example.com/api`. Request paths, such as `/backend/projects/`, are appended to it, so a URL that goes below the root of the API into one of them is an error. |
| `connection.parameters.auth-endpoint` | URL | `<endpoint>/m2m/oauth/token` | no | The token endpoint of the client credentials flow. Used by `client-credentials` only. |
| `connection.parameters.client-id` | string | | with `client-credentials` | The client ID. |
| `connection.secrets.client-secret` | secret | | with `client-credentials` | The client secret. |
| `httpTimeout` | duration | `30s` | no | The timeout of every request to the Console API and to its token endpoint, such as `30s` or `1m`. Must be positive. |
| `webhook.path` | string | `/console/webhook` | no | The path where the webhook server listens. Must start with `/`, in every mode. |
| `webhook.secret` | secret | | in run mode | The secret shared with the Console to validate the `X-Mia-Signature` header. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

The connection is used in both modes: the sync reads the Console APIs, and in run mode the webhook
reads them to complete the configuration events. The `webhook` block is only used in run mode.

In run mode, the `server` block of the document configures the HTTP server that receives the
webhook: `host` (default `0.0.0.0`), `port` (default `3000`), `maxBodySize` (default `4194304`
bytes, 4 MiB: larger requests are answered with `413 Request Entity Too Large`) and
`disableStartupMessage` (default `true`). See the
[Configuration Document reference](../reference/30_configuration.md).

### Authentication

#### Client Credentials

`client-credentials` requests its access tokens from `auth-endpoint` with the client ID and secret:

```json
"connection": {
  "authMethod": "client-credentials",
  "parameters": {
    "endpoint": "https://console.example.com/api",
    "client-id": "ibdm-console"
  },
  "secrets": {
    "client-secret": {"type": "env", "key": "CONSOLE_CLIENT_SECRET"}
  }
}
```

#### No Authentication

`none` sends the requests without authentication. `client-id` and `client-secret` are errors with
this method:

```json
"connection": {
  "authMethod": "none",
  "parameters": {
    "endpoint": "https://console.example.com/api"
  }
}
```

### Example

A document that syncs every project, revision, service, custom resource and cluster and, in run
mode, receives the Console webhook on port `8080`:

```json
{
  "version": 1,
  "source": {
    "type": "console",
    "connection": {
      "authMethod": "client-credentials",
      "parameters": {
        "endpoint": "https://console.example.com/api",
        "client-id": "ibdm-console"
      },
      "secrets": {
        "client-secret": {"type": "env", "key": "CONSOLE_CLIENT_SECRET"}
      }
    },
    "webhook": {
      "secret": {"type": "env", "key": "CONSOLE_WEBHOOK_SECRET"}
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
      "clientId": "ibdm-console",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  },
  "server": {
    "port": 8080
  }
}
```

## Data Types

The Console source can sync the following data types:

- `project`: Information about Console projects.
- `revision`: A named revision of a project.
- `service`: A microservice within a project's default-branch revision (only services of type `custom` and not marked as `advanced` are emitted).
- `custom-resource`: A custom resource within a project's default-branch revision (only services of type `custom-resource` are emitted).
- `cluster`: A cluster registered in the Console. Fetched via the tenant/cluster APIs; the `linkedProjects` field is stripped before mapping.
- `clusterProjectRelationship`: A relationship between a cluster and a linked project. One entry is emitted per project in the cluster's `linkedProjects` list, carrying both the project and the cluster (without `linkedProjects`) as template values.
