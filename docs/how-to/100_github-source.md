# GitHub Integration

The GitHub Integration of `ibdm` supports two modes:

- **Sync mode**: fetches repository data on demand via the [GitHub REST API](https://docs.github.com/en/rest).
- **Webhook mode**: listens for inbound GitHub webhook events and updates the Catalog in real time.

## Commands

The commands below use every internal mapping shipped for the integration. To choose which of
them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

Once you have the `ibdm` binary available the run of the integration is straightforward.

To start a one-off sync that queries the GitHub API:

```sh
ibdm sync github --include-internal-mappings=all
```

To start a long-running webhook listener that receives GitHub events:

```sh
ibdm run github --include-internal-mappings=all
```

## Internal Mappings and Their Dependencies

`ibdm mappings list github` prints the internal mappings of this integration. Select them with
`--include-internal-mappings`, as described in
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
internal mapping. An external mapping for either type can only be produced by `ibdm run github`:
declare it `syncable: false`.

## Configuration

In addition to other environment variables the GitHub source requires or accepts the following:

### Required

| Variable | Description |
| --- | --- |
| `GITHUB_TOKEN` | GitHub personal access token (classic) or fine-grained token with appropriate scopes. |
| `GITHUB_ORG` | The GitHub organization name to synchronize. |

### Optional

| Variable | Default | Description |
| --- | --- | --- |
| `GITHUB_URL` | `https://api.github.com` | Base URL of the GitHub API. Override for GitHub Enterprise Server. |
| `GITHUB_HTTP_TIMEOUT` | `30s` | HTTP request timeout (Go duration format). |
| `GITHUB_PAGE_SIZE` | `100` | Items per API page (1–100). |
| `GITHUB_WEBHOOK_SECRET` | _(empty)_ | HMAC secret for webhook signature verification. Required for webhook mode. |
| `GITHUB_WEBHOOK_PATH` | `/github/webhook` | HTTP path for incoming webhook events. |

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

A request that exceeds `GITHUB_HTTP_TIMEOUT` counts as a failure.

## Setting Up a GitHub Webhook

To use webhook mode, configure a GitHub organization webhook:

1. Go to your GitHub organization's **Settings > Webhooks > Add webhook**.
1. Set the **Payload URL** to your IBDM public URL at the configured webhook path (default: `/github/webhook`).
1. Set **Content type** to `application/json`.
1. Enter a **Secret** matching your `GITHUB_WEBHOOK_SECRET` environment variable.
1. Select the events you want to receive. Supported events and their corresponding `ibdm` types:
   - **Repositories** → `repository`
   - **Workflow runs** → `workflow_run`
   - **Personal access token requests** → `personal_access_token_request`
   - **Workflow dispatches** → `workflow_dispatch`

## GitHub Enterprise Server

Override `GITHUB_URL` to point to your GitHub Enterprise instance:

```sh
export GITHUB_URL=https://github.example.com/api/v3
```

## Example

```sh
export GITHUB_TOKEN="<your-token>"
export GITHUB_ORG="mia-platform"
export GITHUB_WEBHOOK_SECRET="my-webhook-secret"

ibdm sync github --include-internal-mappings=all
```
