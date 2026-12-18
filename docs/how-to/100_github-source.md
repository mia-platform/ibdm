# GitHub Integration

The GitHub Integration of `ibdm` supports two modes:

- **Sync mode**: fetches repository data on demand via the [GitHub REST API](https://docs.github.com/en/rest).
- **Webhook mode**: listens for inbound GitHub webhook events and updates the Catalog in real time.

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configuration](#configuration). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

To start a one-off sync that queries the GitHub API:

```sh
ibdm sync --config config.json
```

To start a long-running webhook listener that receives GitHub events:

```sh
ibdm run --config config.json
```

To run `ibdm` in a container, see [Container Image](./010_installation.md#container-image).

## Internal Mappings and Their Dependencies

`ibdm mappings list github` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) | Its relationships point at |
| --- | --- | --- | --- |
| `repositories` | yes | yes, on `repository` and `push` events | — |
| `workflowruns` | yes, for every repository | yes, on `workflow_run` events | `repositories` |

The sync lists the repositories of the organization as soon as either mapping is selected, and fetches
the workflow runs of each repository while listing them. Selecting `workflowruns` alone works: the
repositories are listed, with the `extra.apiVersion` of the workflow run mapping, without being
written. Their workflow runs then relate to repository items that nothing creates, unless
`repositories` is selected too.

The webhook also accepts `personal_access_token_request` and `workflow_dispatch` events, which have no
internal mapping. An external mapping for either type can only be produced by `ibdm run`:
declare it `syncable: false`.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `github`. |
| `connection.authMethod` | string | | always | `pat`: a personal access token. |
| `connection.parameters.base-url` | URL | `https://github.com` | no | The web root of GitHub: `https://github.com`, or the root URL of a GitHub Enterprise Server such as `https://github.example.com`. See [GitHub Enterprise](#github-enterprise). |
| `connection.parameters.api-url` | URL | derived from `base-url` | no | The root of the REST API. When set, it is used instead of the API root derived from `base-url`. |
| `connection.secrets.token` | secret | | always | The personal access token (classic) or fine-grained token: see [Authentication](#authentication). |
| `organization` | string | | always | The GitHub organization to synchronize. |
| `httpTimeout` | duration | `30s` | no | The timeout of every request to the REST API, such as `30s` or `1m`. Must be positive. |
| `pageSize` | integer | `100` | no | The number of items requested per page, from 1 to 100. |
| `webhook.path` | string | `/github/webhook` | no | The path the webhook is served on. Must start with `/`. |
| `webhook.secret` | secret | | in run mode | The secret of the webhook, which signs every delivery. |

A secret is a reference to an environment variable, `{"type": "env", "key": "GITHUB_TOKEN"}`, or to a
file, `{"type": "file", "path": "/etc/ibdm/secrets/github-token"}`. It can also be the value itself,
which run mode logs as a warning. The `connection` block also accepts `id`, `name`, `title`,
`description` and `template`, which `ibdm` ignores.

### Example

A document that syncs the repositories and workflow runs of `my-org` on github.com and, in run mode,
receives its webhook on the default path:

```json
{
  "version": 1,
  "source": {
    "type": "github",
    "connection": {
      "authMethod": "pat",
      "secrets": {
        "token": {"type": "env", "key": "GITHUB_TOKEN"}
      }
    },
    "organization": "my-org",
    "webhook": {
      "secret": {"type": "env", "key": "GITHUB_WEBHOOK_SECRET"}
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
      "clientId": "ibdm-github",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

`ibdm config validate --config config.json` reports that `webhook.secret` is required in run mode
when it is missing; a document used only by `ibdm sync` can leave the `webhook` block out.

### GitHub Enterprise

For a GitHub Enterprise Server, set `base-url` to its web root: the REST API is reached under
`/api/v3`.

```json
"connection": {
  "authMethod": "pat",
  "parameters": {
    "base-url": "https://github.example.com"
  },
  "secrets": {
    "token": {"type": "env", "key": "GITHUB_TOKEN"}
  }
}
```

When the REST API is somewhere else, set `api-url` to its root instead. This is the case of GitHub
Enterprise Cloud with data residency, on a `ghe.com` subdomain, whose API is at
`https://api.<subdomain>.ghe.com`:

```json
"parameters": {
  "api-url": "https://api.my-org.ghe.com"
}
```

`base-url` is the web root, never the API root: `https://api.github.com`, or a URL whose path ends in
`/api/v3`, is an error that tells you to set `api-url`.

## Authentication

### Personal Access Token (Classic)

Required scopes: `repo` and `read:org`.

### Fine-Grained Personal Access Token

Required permissions at the organization level:

- Repository > Metadata: Read-only
- Organization > Members: Read-only

## Supported Data Types

| Type | Sync | Webhook |
| --- | --- | --- |
| `repository` | ✅ | ✅ |
| `workflow_run` | ✅ | ✅ |
| `personal_access_token_request` | ❌ | ✅ |
| `workflow_dispatch` | ❌ | ✅ |

The same mapping configuration works for both sync and webhook modes.

### Webhook actions per type

| Type | Actions → Upsert | Actions → Delete |
| --- | --- | --- |
| `repository` | `created`, `edited`, `renamed`, `archived`, `unarchived`, `transferred`, `publicized`, `privatized` | `deleted` |
| `workflow_run` | `requested`, `in_progress`, `completed` | — |
| `personal_access_token_request` | `approved`, `created` | `cancelled`, `denied` |
| `workflow_dispatch` | _(all — no action field)_ | — |

### Repository languages enrichment

When `repository` data is synced or received via webhook, `ibdm` automatically calls
`GET /repos/{owner}/{repo}/languages` for each repository and adds a `repositoryLanguages`
field to the Values map. The value is a JSON object mapping each language name to its
percentage of the repository's total code (rounded to two decimal places):

```json
{
  "Go": 97.50,
  "Makefile": 2.43,
  "Dockerfile": 0.07
}
```

If the languages API call fails, the repository entry is still emitted without the
`repositoryLanguages` field, so the internal mapping writes it with empty `languages`, and the
failure is logged at error level. A sync then ends with a non-zero exit code; until the next
successful sync the Catalog shows no languages for that repository. An answer with no languages is
a repository without languages, not a failure. When the languages call meets an exhausted rate
limit, a sync stops instead (see [Failures during a sync](#failures-during-a-sync)); a webhook still
writes the repository without languages, and the error log gives the reset time.

### Failures during a sync

A failure while reading a part of GitHub is logged and does not stop the other parts; the failures
are reported when the sync ends, and `ibdm sync` exits with a non-zero code. What a failure skips
depends on the call:

- a page of repositories that cannot be read ends that listing: the repositories of the earlier
  pages are kept, the later ones are not read, and the listings made for other API versions still
  run;
- a page of workflow runs that cannot be read ends the workflow runs of that repository, and the
  next repository is read;
- a repository whose languages cannot be read is still written, without languages.

When GitHub answers that the rate limit of the token is exhausted (`403` or `429` with
`X-RateLimit-Remaining: 0`), the sync stops at once: no later request could succeed before the
limit resets. This also applies when the limit is met while reading the languages of a
repository: that repository is not written. The items already written stay, the error log and the
reported error give the reset time, and `ibdm sync` exits with a non-zero code. A secondary rate
limit (an answer with `Retry-After` while requests remain) is an ordinary failure of that call;
`ibdm` does not wait or retry.

A request that exceeds `httpTimeout` counts as a failure.

## Setting Up a GitHub Webhook

To use webhook mode, configure a GitHub organization webhook:

1. Go to your GitHub organization's **Settings > Webhooks > Add webhook**.
1. Set the **Payload URL** to your IBDM public URL at the configured webhook path (default: `/github/webhook`).
1. Set **Content type** to `application/json`.
1. Enter a **Secret** matching the value of `webhook.secret`.
1. Select the events you want to receive. Supported events and their corresponding `ibdm` types:
   - **Repositories** → `repository`
   - **Workflow runs** → `workflow_run`
   - **Personal access token requests** → `personal_access_token_request`
   - **Workflow dispatches** → `workflow_dispatch`
