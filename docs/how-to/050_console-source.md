# Mia-Platform Console Integration

The Mia-Platform Console Integration of `ibdm` can work in two modes:

- receiving webhooks from the Console to react to events (e.g. project creation)
- syncing data via the Console APIs (projects, configurations)

## Commands

The commands below use every internal mapping shipped for the integration. To choose which of
them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

Once you have the `ibdm` binary available, running the integration is straightforward.

If you want to start listening for webhooks:

```sh
ibdm run console --include-internal-mappings=all
```

If you want to start a sync process to fetch data from the Console APIs:

```sh
ibdm sync console --include-internal-mappings=all
```

## Internal Mappings and Their Dependencies

`ibdm mappings list console` prints the internal mappings of this integration. Select them with
`--include-internal-mappings`, as described in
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
`cluster-project-relationships` are only produced by `ibdm sync console`. Configuration events are
only handled when `revisions`, `services` or `custom-resources` is selected.

A relationship can point at an item that nothing creates: selecting `services` without `projects` and
`revisions` creates relationships towards project and revision items that do not exist, and the
relationships towards Docker images only resolve when the Nexus integration publishes them. The
Catalog accepts such relationships without error.

## Configuration

### Server

When running in webhook mode (`ibdm run console`), a server is spawned and these configs are supported:

- `HTTP_HOST`: The host of the underlying server (default: `0.0.0.0`)
- `HTTP_PORT`: The port of the underlying server (default: `3000`)
- `HTTP_MAX_BODY_SIZE`: The largest request body accepted, in bytes (default: `4194304`, 4 MiB).
  Larger requests are answered with `413 Request Entity Too Large`
- `DISABLE_STARTUP_MESSAGE`: When `false`, the server logs the address it listens on at startup
  (default: `true`)

### Webhook Mode

When running in webhook mode (`ibdm run console`), the following environment variables are supported:

- `CONSOLE_WEBHOOK_PATH`: The path where the webhook server will listen (default: `/console/webhook`).
- `CONSOLE_WEBHOOK_SECRET`: The secret shared with the Console to validate the `X-Mia-Signature` header.

### Sync Mode

When running in sync mode (`ibdm sync console`), the integration requires access to the Console APIs.

**General Configuration:**

- `CONSOLE_ENDPOINT`: The base API URL of the Mia-Platform Console (required). This must include the API path prefix, e.g. `https://console.example.com/api`.

**Authentication:**

The source supports Client Credentials (Client ID/Secret) authentication.

#### Client Credentials

To use Client Credentials, set the following environment variables:

- `CONSOLE_CLIENT_ID`: The Client ID.
- `CONSOLE_CLIENT_SECRET`: The Client Secret.
- `CONSOLE_AUTH_ENDPOINT`: (Optional) The token endpoint (default: `<CONSOLE_ENDPOINT>/m2m/oauth/token`).

## Data Types

The Console source can sync the following data types:

- `project`: Information about Console projects.
- `revision`: A named revision of a project.
- `service`: A microservice within a project's default-branch revision (only services of type `custom` and not marked as `advanced` are emitted).
- `custom-resource`: A custom resource within a project's default-branch revision (only services of type `custom-resource` are emitted).
- `cluster`: A cluster registered in the Console. Fetched via the tenant/cluster APIs; the `linkedProjects` field is stripped before mapping.
- `clusterProjectRelationship`: A relationship between a cluster and a linked project. One entry is emitted per project in the cluster's `linkedProjects` list, carrying both the project and the cluster (without `linkedProjects`) as template values.
