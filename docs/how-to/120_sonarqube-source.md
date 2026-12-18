# SonarQube Integration

The SonarQube Integration of `ibdm` records [SonarQube] analyses in the Mia-Platform Catalog: one
item per analysis run, one item per issue, and a relationship from each issue to the latest run
that reported it. It supports two modes:

- **Run (Webhook)** — push-based: starts an HTTP server that receives the webhook SonarQube sends
  when an analysis finishes, records the run, reads the issues of the analysed branch or pull
  request from the SonarQube Web API, and forwards each of them to the Catalog.
- **Sync** — pull-based: records the latest run and the current issues of the main branch of every
  project, and exits.

The webhook payload announces that an analysis finished and reports the quality gate, but it does
not carry the findings. Every delivery therefore becomes a read of `GET /api/issues/search` with
the token configured here. The `serverUrl` in a payload is never followed: the Web API is always
called on `connection.parameters.url`.

Verified against SonarQube Server 26.5.

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configuration](#configuration). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

### Run (Webhook Listener)

```sh
ibdm run --config config.json
```

### Sync

```sh
ibdm sync --config config.json
```

## Internal Mappings and Their Dependencies

`ibdm mappings list sonarqube` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) | Its relationships point at |
| --- | --- | --- | --- |
| `issues` | yes, for the main branch of every project | yes, for the analysed branch or pull request of a successful analysis | `runs` |
| `runs` | yes, the latest analysis of every project | yes, for every delivery | — |

Select both. Each mapping works alone, with these limits:

- **`runs` alone** writes the run items, but no issue is read: `issuesRead`, `truncated` and
  `issueCounts` are null.
- **`issues` alone** writes the issue items without their `part-of.mia-platform.eu` relationship:
  the run key it points at is only computed when `runs` is selected, and the relationship is not
  created without it.
- With `issues` alone, the webhook ignores a delivery whose analysis did not succeed, because there
  is no run to record and no issue worth reading.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `sonarqube`. |
| `connection.authMethod` | string | | always | `token`: a token sent as `Authorization: Bearer <token>`. |
| `connection.parameters.url` | URL | | always | The root of the SonarQube server every Web API call is made to, such as `https://sonarqube.example.com`, with its context path if any. A path that is, ends in or goes below `/api` is an error. |
| `connection.parameters.public-url` | URL | see description | no | The address a person opens SonarQube at, used for the link on each item. When not set, the payload `serverUrl` is used for webhooks and `url` for sync. Set it when `url` is an in-cluster address. Like `url`, it is the root of the server, not of its Web API. |
| `connection.secrets.token` | secret | | always | A global analysis token, or a user token with _Browse_ on the analysed projects. |
| `httpTimeout` | duration | `30s` | no | The timeout of every request to the SonarQube Web API, such as `30s` or `1m`. Must be positive. |
| `issueStatuses` | array of strings | `["OPEN", "CONFIRMED"]` | no | The `issueStatuses` filter of the issues read: one upper-case status per item, such as `OPEN` or `FALSE_POSITIVE`, each listed once. Add `ACCEPTED` to also record findings somebody has consciously accepted. |
| `newCodeOnly` | boolean | `false` | no | Read only the issues in the project new code period. |
| `maxIssues` | integer | `20000` | no | Ceiling on the issues read for one project ref; at least 1. |
| `projectKeys` | array of strings | every project | no | The keys of the projects a sync reads. When not set, sync reads every project the token can browse. |
| `scm.provider` | string | `auto` | no | Forge the analysed repositories are on: `auto`, `gitlab`, `github`, `bitbucket`, `bitbucket-server`, `azure-devops`, `custom` or `none`. See [Links to the Source Code](#links-to-the-source-code). |
| `scm.urlTemplate` | string | | no | URL template overriding the built-in shape. Placeholders: `{repo}`, `{ref}`, `{path}` and, in the trailing anchor, `{line}`. |
| `webhook.path` | string | `/sonarqube/webhook` | no | HTTP path on which the webhook listener accepts deliveries. Must start with `/`. |
| `webhook.secret` | secret | | in run mode, unless `allowUnsigned` is `true` | The secret configured on the SonarQube webhook. When set, every delivery is verified. |
| `webhook.allowUnsigned` | boolean | `false` | no | Accept deliveries without a signature when no secret is configured. For a local loop only. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

### Example

A document for a SonarQube server reached on an in-cluster address, with links to a self-managed
GitLab:

```json
{
  "version": 1,
  "source": {
    "type": "sonarqube",
    "connection": {
      "authMethod": "token",
      "parameters": {
        "url": "http://sonarqube.sonarqube.svc.cluster.local:9000",
        "public-url": "https://sonarqube.example.com"
      },
      "secrets": {
        "token": {"type": "env", "key": "SONARQUBE_TOKEN"}
      }
    },
    "issueStatuses": ["OPEN", "CONFIRMED", "ACCEPTED"],
    "scm": {
      "provider": "gitlab"
    },
    "webhook": {
      "secret": {"type": "file", "path": "/etc/ibdm/secrets/sonarqube-webhook-secret"}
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
      "clientId": "ibdm-sonarqube",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

To sync some projects only, add `"projectKeys": ["my-org_payments", "my-org_orders"]` to the `source`
block.

## Setting Up the SonarQube Webhook

In SonarQube, go to _Administration → Configuration → Webhooks_ (globally, or per project) and
create a webhook with:

- **URL** — where `ibdm` is published, plus `webhook.path`.
- **Secret** — the same value as `webhook.secret`.

SonarQube signs every delivery with `hex(hmac_sha256(secret, body))` in the
`X-Sonar-Webhook-HMAC-SHA256` header, and `ibdm` refuses a delivery whose signature is missing or
does not match. SonarQube cannot send any other credential, so this signature is the only
authentication of the route: if a gateway in front of `ibdm` requires authentication, let this path
through without it, and keep the secret set in any deployment that is reachable.

The webhook is answered as soon as the signature is verified and the body parsed, and the issues
are read afterwards: SonarQube times a webhook out after ten seconds, and reading a large project
takes longer. The outcome of each delivery is reported in the `ibdm` logs.

## Supported Data Types

| Type | Sync | Webhook |
| --- | --- | --- |
| `issue` | ✅ | ✅ |
| `run` | ✅ | ✅ |

An issue is related to its run only when runs are mapped too: see
[Internal Mappings and Their Dependencies](#internal-mappings-and-their-dependencies).

## Webhook Events

| Delivery | Produces |
| --- | --- |
| `status` is `SUCCESS` | one `run` upsert, then one `issue` upsert per issue of the analysed branch or pull request |
| any other `status` | one `run` upsert, recording the failure. No issue is read: the analysis did not complete, and reading the project would record the previous analysis' findings |

The run is sent before its issues, so the item their relationships point at is written first. When
the issues cannot be read, the run is still recorded, without counts, and the error is logged.

A branch analysis reads the issues of that branch, a pull request analysis those of the pull
request, and a payload naming no branch those of the main branch. The event time is the analysis
`analysedAt`.

## Sync

For each project, sync reads the issues of the main branch and looks its name up with
`/api/project_branches/list`, so that the items carry the same branch as those a webhook delivery
writes. The latest analysis comes from `/api/project_analyses/search`: its date and revision are
those a webhook delivery for it carries, so sync and webhook write the same run, and SCM links point
at the analysed commit. Its quality gate comes from `/api/qualitygates/project_status` and
`/api/qualitygates/get_by_project`, best effort. Other branches and pull requests are only recorded
through webhooks.

The token needs _Browse_ on the projects. Projects are listed with `/api/components/search`, so
only those the token can see are synced.

A failure while reading one project is logged and does not stop the other projects; the failures
are reported when the sync ends, and `ibdm sync` exits with a non-zero code. A project whose issues
cannot be read still has its run written, without counts. A failure while listing the projects stops
the sync at once. A configured project (`projectKeys`) that cannot be looked up is still
synced, without its name, and only logs a warning.

A run written by a webhook and then by a sync keeps the sync's view: the task id, which only a
webhook knows, becomes null, and the analysis key, which only a sync knows, is set.

## Large Projects

`/api/issues/search` refuses to paginate past 10 000 results. Past that, the read is split per
impact severity, worst first, and the results are de-duplicated by issue key.
`maxIssues` caps the whole read. A read that stopped short is logged as a warning.

## Links to the Source Code

Each item links to the finding in SonarQube and, when it can be built, to the offending line in
the repository. SonarQube reports a path and a line but never says which repository they are in,
so the repository URL is resolved once per analysis, from the first of these that answers:

1. **the analysis property** `sonar.analysis.repoUrl`, passed by the CI job that ran the scan:
   `sonar-scanner -Dsonar.analysis.repoUrl="$CI_PROJECT_URL"`. Webhook only;
1. **the project `scm` link** in SonarQube (`sonar.links.scm`), read from
   `/api/project_links/search`. The Maven form `scm:git:https://…` and the SSH form
   `git@host:group/repo.git` are normalised.

`scm.provider` decides the shape of the link. `auto` recognises only the hosted services
(`gitlab.com`, `github.com`, `bitbucket.org`, `dev.azure.com`): a self-hosted forge must be named,
otherwise its items carry no line link.

| Provider | A line of a file |
| --- | --- |
| `gitlab` | `{repo}/-/blob/{ref}/{path}#L{line}` |
| `github` | `{repo}/blob/{ref}/{path}#L{line}` |
| `bitbucket` | `{repo}/src/{ref}/{path}#lines-{line}` |
| `bitbucket-server` | `{repo}/browse/{path}?at={ref}#{line}` |
| `azure-devops` | `{repo}?path=/{path}&version=GC{ref}&line={line}` |
| `custom` | `scm.urlTemplate` |

The reference is the analysed commit (`revision`) whenever the payload carries one, and the branch
only as a fallback: a link to a branch points at whatever is on it now. A pull request analysis
without a revision gets no line link, since its branch name is the pull request key. So does an
Azure DevOps repository, whose `GC` prefix can only address a commit. Sync knows no revision, so
its links point at the main branch.

In `scm.urlTemplate`, the line anchor starts at the last `?`, `&` or `#` before
`{line}`, and is left out for an issue without a line: `{repo}/files/{ref}/{path}?highlight={line}`
links the file alone for a file-level issue.

A repository that cannot be resolved costs the link and nothing else.

## Data Structure

Each `issue` exposes the following values in the mapping context:

- `.issue` — the issue as `/api/issues/search` returns it (`key`, `rule`, `message`, `component`,
  `line`, `textRange`, `impacts`, `tags`, …).
- `.rule` — the rule it cites, from the `rules` block of the same response (`key`, `name`,
  `langName`), or an empty object.
- `.analysis` — the analysis it was reported by: `serverUrl`, `projectKey`, `projectName`,
  `branch`, `pullRequest`, `isMainBranch`, `taskId`, `analysedAt`, `revision`,
  `qualityGateStatus`, `qualityGateName`.
- `.derived` — values computed by `ibdm`:
	- `projectSlug` — the project key reduced to an item name prefix;
	- `title`, `description` — the message (or rule), and `rule — path:line`;
	- `severity` — the worst of the issue impacts, or the legacy severity;
	- `status` — `issueStatus`, or the legacy `status`;
	- `componentPath`, `effort`;
	- `creationDate`, `updateDate`, `closeDate` — normalised to RFC 3339;
	- `sonarqubeUrl`, `repositoryUrl`, `scmUrl` — see above;
	- `labels`, `tags`, `links` — ready for the item metadata, already reduced to what the Catalog
	  accepts.

Every key of `.analysis` and `.derived` is always present, `null` when unknown.
`.analysis.runKey` identifies the run the issue belongs to, and is `null` when runs are not mapped.

Each `run` exposes:

- `.analysis` — the same values as for an issue, `runKey` included: the project, the ref (empty for
  the main branch) and the analysis date. A webhook delivery and a sync of the same analysis have
  the same `runKey`.
- `.run` — `status` (`SUCCESS`, `FAILED` or `CANCELED`), `analysisKey` and `projectVersion` (sync
  only), `qualityGateConditions` (`metric`, `operator`, `status`, `value`, `errorThreshold`, the
  same shape whichever API reported them), and what was read: `issuesRead`, `truncated` and
  `issueCounts` by severity, all `null` when the issues were not read.
- `.derived` — `projectSlug`, `title`, `description`, `sonarqubeUrl` (the dashboard of the analysed
  ref), `repositoryUrl`, and `labels`, `tags` and `links` for the item metadata.

## Metadata Is Written Once

The Catalog stores the `metadata` of an item written by `ibdm` when the item is created, and keeps
it on every update: only the `spec` is replaced. So the example mappings put in labels and tags only
facts that never change. For an issue that means project, branch, pull request and type. For a run
it also means the task status and quality gate, which are final once the run happened. What changes
from one analysis to the next, like the status and severity of an issue, lives in the `spec`, whose
`issueStatus` and `severity` are selectable fields. For the same reason an issue's link to the
repository keeps pointing at the commit of the analysis that first reported it; `spec.scmUrl`
follows the latest one.

## Internal Mappings

`ibdm` ships these internal mappings for SonarQube (`ibdm mappings list sonarqube`):

- `runs` — maps each run to an item of the `runs.sonarqube.mia-platform.eu` Item Type
  Definition.
- `issues` — maps each issue to an item of the `issues.sonarqube.mia-platform.eu` Item Type
  Definition, and relates it to its run with a `part-of.mia-platform.eu` relationship: the issue
  _is part of_ the run, the run _contains_ the issue.

Item names are the project slug plus the first 16 hexadecimal characters of the SHA-256 of the
issue key, or of the run key: stable, so a re-analysis updates an issue rather than adding another,
and a webhook and a sync of the same analysis write the same run.

The relationship identifier depends on the issue alone, so the Catalog keeps one relationship per
issue, pointing at the latest run that reported it: every analysis moves it rather than adding one.
To keep the whole history, one relationship per issue and run, write an external mapping that
hashes the `targetRef` URN into the identifier as well, and expect one relationship per issue per
analysis then. Start from `ibdm mappings show sonarqube issues`, and publish it on an Item Type
Definition of your own domain, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

For local development and debugging, write the results to the standard output with the `stdout`
destination: see [Standard Output](./020_destinations.md#standard-output).

## Not in Scope

- **Security hotspots.** They are not returned by `/api/issues/search`.
- **Removing fixed issues.** Items are upserted; an issue that is fixed or closed is not deleted
  from the Catalog. Neither are its relationship nor old runs.

[SonarQube]: https://docs.sonarsource.com/sonarqube-server/
