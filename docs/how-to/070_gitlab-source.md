# GitLab Integration

The GitLab Integration of `ibdm` can work in two modes:

- receiving webhook events (Pipeline Hook, Push Hook)
- getting resources via the GitLab REST API

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configurations](#configurations). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

If you want to start a new integration that exposes a webhook endpoint for receiving GitLab events
you can run the following command:

```sh
ibdm run --config config.json
```

If you want to start a full sync process that fetches resources from the GitLab API run this
instead:

```sh
ibdm sync --config config.json
```

To run `ibdm` in a container, see [Container Image](./010_installation.md#container-image).

## Configurations

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `gitlab`. |
| `connection.authMethod` | string | | always | `pat`: a personal, project or group access token. |
| `connection.parameters.base-url` | URL | `https://gitlab.com` | no | The URL of the GitLab instance, such as `https://gitlab.example.com`. The REST API is reached under `/api/v4` on its scheme and host; any path in the URL is ignored. |
| `connection.secrets.token` | secret | | always | The access token used to authenticate every REST API request: see [Authentication](#authentication). |
| `webhook.path` | string | `/gitlab/webhook` | no | The path where the webhook handler is exposed. Must start with `/`, in every mode. |
| `webhook.token` | secret | | in run mode | The secret token configured in the GitLab webhook settings, used to validate incoming requests through the `X-Gitlab-Token` header. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

The connection is used in both sync and run modes. The `webhook` block is only used in run mode,
where `webhook.token` is required: without it, `ibdm run` fails to start with an error that names
`/source/webhook/token`.

### Example

A document for a self-managed GitLab that syncs every project, pipeline and access token and, in run
mode, receives the webhook on the default path:

```json
{
  "version": 1,
  "source": {
    "type": "gitlab",
    "connection": {
      "authMethod": "pat",
      "parameters": {
        "base-url": "https://gitlab.example.com"
      },
      "secrets": {
        "token": {"type": "env", "key": "GITLAB_TOKEN"}
      }
    },
    "webhook": {
      "token": {"type": "file", "path": "/etc/ibdm/secrets/gitlab-webhook-token"}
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
      "clientId": "ibdm-gitlab",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

For gitlab.com, leave `parameters` out.

## Supported Data Types

The source supports three data types that can be used in mapping files:

- `project` — GitLab projects fetched via the REST API. Each item contains a `project` object with
  the full project payload and a `project_languages` object with the language usage breakdown.
- `pipeline` — Pipelines for each project. Each item contains a `project` object and a `pipeline`
  object with the full pipeline details fetched from the single-pipeline API endpoint.
- `accesstoken` — Access tokens for projects and groups. Each item contains either a `project` or
  `group` object alongside a `token` object with the access token details.

### Sync Mode

In sync mode, `project` is the primary resource. When a mapping of type `project` is loaded,
the source iterates all accessible GitLab projects and, for each project, optionally fetches:

- project access tokens (if `accesstoken` is also mapped)
- project pipelines (if `pipeline` is also mapped)

When `accesstoken` is mapped, the source also independently iterates all accessible groups and
fetches their group-level access tokens.

A failure while reading a part of GitLab is logged and does not stop the other parts; the failures
are reported when the sync ends, and `ibdm sync` exits with a non-zero code. What a failure skips
depends on the call:

- a page of a listing (projects, groups, pipelines, access tokens) that cannot be read is skipped,
  and the listing goes on with the next page; a failure on the first page ends that listing;
- a project whose languages cannot be read is still written, without languages, and its access
  tokens and pipelines are still fetched; until the next successful sync the Catalog shows no
  languages for that project;
- a pipeline whose details cannot be read is skipped, and the next pipeline is read;
- access tokens that answer `401` or `403` are skipped with an error log, and do not count as a
  failure.

A request that exceeds the 30-second HTTP timeout counts as a failure.

### Webhook Mode

In webhook mode, the source currently handles two GitLab event types:

- **Pipeline Hook** — triggers on pipeline events. Emits both a `project` and a `pipeline` data
  item when both types are loaded.
- **Push Hook** — triggers on push events. Emits a `project` data item with the updated project
  information.

## Authentication

The source authenticates to the GitLab REST API using the token of `connection.secrets.token`. The
token is attached to every HTTP request as a `PRIVATE-TOKEN` header.

The token must have read permissions on the projects, pipelines, and access tokens you intend to
synchronize.

## Internal Mappings

`ibdm` ships these internal mappings for GitLab (`ibdm mappings list gitlab`):

- `projects` — maps GitLab projects to Catalog items.
- `pipelines` — maps pipelines to Catalog items.
- `accesstokens` — maps access tokens to Catalog items.

Select them with `mappings.include`, for example the projects and their pipelines only:

```json
"mappings": {
  "include": ["projects", "pipelines"]
}
```

For local development and debugging, write the results to the standard output with the `stdout`
destination: see [Standard Output](./020_destinations.md#standard-output).

Pipelines are only fetched while the projects are walked, so `"include": ["pipelines"]` alone
produces nothing: see the dependencies described above.
