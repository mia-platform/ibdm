# Jira Integration

The Jira Integration of `ibdm` records the projects of a [Jira Cloud] site in the Mia-Platform
Catalog, with their components, a selection of their work items, quality and security signals
computed on the work items, and, on request, the hours logged on them per month. It reads the
[Jira Cloud REST API version 2] with an API token, and supports two modes:

- **Sync** — pull-based: reads the configured projects, or every project the account may browse,
  and everything requested for them, and exits.
- **Run (Webhook)** — push-based: starts an HTTP server that receives the webhook Jira sends on
  every change, keeps projects and work items current, deletes them when they go away, and
  recomputes the signals and hours of the projects that changed.

Only Jira Cloud is supported: a site that does not report itself as Jira Cloud, such as Jira
Data Center or Jira Server, is refused at start.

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

Performs a one-off synchronisation: checks the connection, validates every query, reads the
projects in scope and exits: those listed in `projectKeys`, or, with `"projectKeys": ["*"]`, every
project the account may browse.

### Run (Webhook Listener)

```sh
ibdm run --config config.json
```

Checks the connection and validates every query as a sync does, then serves the webhook on
`webhook.path` and handles every delivery in the background. The webhook does not start when its
queries cannot be validated: see [Error Handling](#error-handling). The server listens on the
address of the [`server`](../reference/30_configuration.md#server) block of the document.

## Internal Mappings and Their Dependencies

`ibdm mappings list jira` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) | Its relationships point at |
| --- | --- | --- | --- |
| `projects` | one item per project in scope: configured, or visible with `"projectKeys": ["*"]` | read again and written with its status on `project_created`, `project_updated`, `project_archived`, `project_restored_archived`, `project_soft_deleted` and `project_restored_deleted`; deleted on `project_deleted` | — |
| `components` | one item per component of a live project | not kept current: Jira sends no component events | `projects` |
| `issues` | one item per work item the work item query selects | read again on every work item event, written while the query selects it and deleted otherwise; deleted on `jira:issue_deleted` | `projects` |
| `qualitysignals` | one item per live project | recomputed after the work item events of the project; deleted on `project_deleted` | `projects` |
| `securitysignals` | one item per live project | recomputed after the work item events of the project; deleted on `project_deleted` | `projects` |
| `worklogtotals` | one item per live project and open month, only with `hours.enabled` | recomputed after the work item and worklog events of the project; the open months deleted on `project_deleted` | `projects` |

Select `projects` with any other mapping. Each mapping works alone, with these limits:

- **Relationships are written anyway.** Every item but a project is related to its project with a
  `part-of.mia-platform.eu` relationship, written even when `projects` is not selected: the
  relationships then point at project items the run does not write.
- **Only the requested data are read.** `projects` alone reads the configured projects, 50 keys
  per request, or every visible project, 50 per page, with `"projectKeys": ["*"]`, and runs no query. The work items are listed only for `issues`, the components only for
  `components` and for signals computed per component, and the worklogs only for `worklogtotals`
  with hours enabled.
- **`worklogtotals` needs `"hours": {"enabled": true}`.** Otherwise it is selected but never read, and
  the start logs `hours are disabled, the worklogTotal data type is not read` at Info level.

Some values change with the passing of time alone, and `run` keeps them current only as of their
`computedAt`: the age of the oldest open critical bug (`oldestOpenCriticalBug.ageDays`) and the
bugs out of their service level (`openBugsOutOfSla`). At start, `run` logs at Info level, with the
message `webhook events do not keep these mappings current, schedule a sync to refresh them`, every
selected mapping it does not keep current: `components`, and every signals mapping with such a
metric, `qualitysignals` among the internal ones. See [Using Both Modes](#using-both-modes).

## Requirements

- **A Jira Cloud site**, reached at its site URL `https://<site>.atlassian.net`. The connection
  check reads `/rest/api/2/serverInfo` and refuses a site whose deployment type is not Cloud. When
  the server information cannot be read, which may happen with a scoped token, the check goes on
  with a warning, and the hours need `hours.timeZone`.
- **An account that can browse every configured project**: preferably a service account, or else
  a user account set aside for the integration. Atlassian advises against handing an
  integration the API token of a person. With `"projectKeys": ["*"]` the scope is whatever the
  account may browse: the projects where the account has the _Browse projects_ permission are the
  projects written to the Catalog, so grant that permission only on the projects to record.
- **An API token of that account**, with the scope `read:jira-work` when the token is scoped: see
  [Authentication](#authentication). An API token expires, after one year at most: when it does,
  or when Jira refuses it, the connection check fails at start with an error naming
  `/source/connection/secrets/token`. Renew the token before its expiry date.
- **The time zone of the account.** Jira evaluates the dates of a JQL query in the time zone of
  the account that runs it. Set the time zone of the account, where its profile allows it, to the
  time zone of the hours: see [Hours](#hours).
- **For hours**, the account must see every worklog: a worklog restricted to a group or a project
  role the account does not belong to is left out of the totals without any error.
- **For `run`**, a Jira administrator registers the webhook, and the webhook route of `ibdm` must be
  reachable from Jira: see [Setting Up the Jira Webhook](#setting-up-the-jira-webhook).

Set the token, the email and the webhook secret as
[secret references](../reference/30_configuration.md#secrets), such as a file mounted from a
Kubernetes Secret, never as values written in the document, a manifest or an image.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

A configuration error stops the start and names the field, never its value: a query or a token is
never printed.

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `jira`. |
| `connection.authMethod` | string | | always | `api-token` or `scoped-token`: see [Authentication](#authentication). |
| `connection.parameters.base-url` | URL | | always | The site URL, such as `https://my-site.atlassian.net`, with both authentication methods. It must use `https`, and must not include user information, a query or a fragment; plain `http` is accepted only for a loopback IP address, such as `http://127.0.0.1:8080` for a local test server. It builds the links to the site, and identifies the site in the Catalog: see [Items Are Identified by the Site URL](#items-are-identified-by-the-site-url). |
| `connection.parameters.cloud-id` | string | | with `scoped-token` | The cloud id of the site, a UUID: see [Finding the Cloud Id](#finding-the-cloud-id). Not allowed with `api-token`. |
| `connection.secrets.email` | secret | | with `api-token` | The email of the account the API token belongs to. Not allowed with `scoped-token`. Never logged. |
| `connection.secrets.token` | secret | | always | The API token of the account, never logged. |
| `projectKeys` | array of strings | | always | Keys of the projects to read, such as `["PROJ", "OPS"]`: uppercase letters, digits and underscores, starting with a letter, each listed once. Or `["*"]`, to read every project the account may browse: the scope is then decided by the _Browse projects_ permission of the account in Jira. `*` cannot be listed with keys. |
| `definitions` | object | | no | Named JQL fragments, merged over the defaults: see [Definitions](#definitions). |
| `priorities` | array of strings | `["Highest", "High", "Medium", "Low", "Lowest"]` | no | The priorities of the site. A metric grouped by priority reports each of them, zero included. |
| `slaDays` | object | | no | The days a work item may stay open, at least `1`, by priority, such as `{"Highest": 2, "High": 7}`. Used by `openBugsOutOfSla`. |
| `issues.jql` | string | `issuetype = Story` | no | The work item query of the `issue` data type. |
| `issues.fields` | array of strings | | no | Fields read for every work item besides the fixed ones, by id or by name, for every `issue` mapping, internal or external, together with the fields it declares: see [Fields of a Work Item](#fields-of-a-work-item). |
| `hours.enabled` | boolean | `false` | no | Read the `worklogTotal` data type. |
| `hours.timeZone` | string | the time zone of the site | no | IANA time zone the months of the hours are cut in, such as `Europe/Rome`. Required with hours when the server information cannot be read, which may happen with `scoped-token`. |
| `hours.closeDay` | integer | `5` | no | Day of the next month, from `1` to `28`, after which the hours of a month are frozen. |
| `hours.categories` | object | | no | Hour categories: a name mapped to the JQL selecting its work items. See [Hours](#hours). |
| `httpTimeout` | duration | `30s` | no | Timeout of every HTTP request, such as `30s` or `1m`. Must be positive. |
| `pageSize` | integer | `100` | no | Work items asked for per page of a listing with fields, from `1` to `5000`. Jira may serve fewer, depending on the fields read. Counts and other reads of ids alone always ask for 5,000. |
| `maxConcurrency` | integer | `4` | no | Requests in flight at once, from `1` to `16`. It also bounds the projects read at once. |
| `retry.maxAttempts` | integer | `5` | no | Attempts of a request Jira refuses for a burst rate limit, the first included, from `1` to `10`. |
| `retry.maxWait` | duration | `60s` | no | Longest `Retry-After` the source waits for. A longer one stops the sync. `0s` stops it at the first `Retry-After`. |
| `webhook.path` | string | `/jira/webhook` | no | HTTP path on which the webhook listener accepts deliveries. Must start with `/`. |
| `webhook.secret` | secret | | in run mode | The secret configured on the Jira webhook, with which Jira signs every delivery. A sync runs without it. |
| `webhook.recomputeDelay` | duration | `60s` | no | How long `run` waits after the first change of a project before recomputing its signals and hours, from `5s` to `15m`. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

The names of definitions start with a letter and hold only letters and digits. The names of
metrics and hour categories start with a lowercase letter and hold only letters and digits, since
they become keys of the items, such as `metrics.openBugs` and `categories.training`.

### Example

A document for a site with a `Critical` priority, service levels for the two highest priorities and
two hour categories, read with the scoped token of a service account:

```json
{
  "version": 1,
  "source": {
    "type": "jira",
    "connection": {
      "authMethod": "scoped-token",
      "parameters": {
        "base-url": "https://my-site.atlassian.net",
        "cloud-id": "019f1cb8-0000-7000-8000-000000000001"
      },
      "secrets": {
        "token": {"type": "file", "path": "/etc/ibdm/secrets/jira-token"}
      }
    },
    "projectKeys": ["PROJ", "OPS"],
    "definitions": {
      "critical": "priority in (Highest, Critical)"
    },
    "priorities": ["Highest", "Critical", "High", "Medium", "Low"],
    "slaDays": {"Highest": 2, "Critical": 3, "High": 7},
    "issues": {
      "jql": "issuetype in (Story, Epic)",
      "fields": ["Story Points"]
    },
    "hours": {
      "enabled": true,
      "timeZone": "Europe/Rome",
      "categories": {
        "training": "labels = training",
        "support": "issuetype = Support"
      }
    },
    "webhook": {
      "secret": {"type": "file", "path": "/etc/ibdm/secrets/jira-webhook-secret"}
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
      "clientId": "ibdm-jira",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

With the `api-token` method, the `connection` block holds the email instead of the cloud id:

```json
{
  "authMethod": "api-token",
  "parameters": {"base-url": "https://my-site.atlassian.net"},
  "secrets": {
    "email": {"type": "file", "path": "/etc/ibdm/secrets/jira-email"},
    "token": {"type": "file", "path": "/etc/ibdm/secrets/jira-token"}
  }
}
```

### Definitions

Every query, in the configuration or in a mapping, may refer to a named fragment with
`${name}`. The fragment is put in parentheses, so it keeps its meaning inside the query. The
defaults describe a site with the default Jira schemes:

| Name | Default |
| --- | --- |
| `bug` | `issuetype = Bug` |
| `open` | `statusCategory != Done` |
| `critical` | `priority = Highest` |
| `security` | `labels = security OR level is not EMPTY` |

`definitions` replaces a default or adds a definition, such as `{"critical": "priority in
(Highest, Critical)"}` on a site with a `Critical` priority. A definition cannot itself use a
placeholder. The quality and security signals of the internal mappings are written with these
four names, so check them against the schemes of the site before the first sync: wrong
definitions give metrics that look right and are not.

A query must not hold an `ORDER BY` clause: the source orders the reads that need an order itself.
Every query is restricted to one project by its id, as Jira Cloud requires a bounded query.

## Authentication

The integration supports two authentication methods, chosen with `connection.authMethod`:

| Method | Token | Sent as | Requests go to |
| --- | --- | --- | --- |
| `api-token` | an API token without scopes of a user account, with `connection.secrets.email` | HTTP basic authentication, the email and the token | the site URL, `base-url` + `/rest/api/2` |
| `scoped-token` | a scoped API token, typically of a service account, with `connection.parameters.cloud-id` | `Authorization: Bearer <token>` | the Atlassian API gateway, `https://api.atlassian.com/ex/jira/<cloud id>/rest/api/2` |

With both methods `base-url` stays the site URL: it identifies the site in the Catalog and builds
the links to the work items, so switching method keeps the same items.

- **`scoped-token`**, the recommended one: in Atlassian Administration, an organization
  administrator creates a service account, gives it access to Jira on the site and the permission
  to browse the configured projects, or the projects to record with `"projectKeys": ["*"]`, and creates an API token with scopes for it, choosing Jira
  and the scope `read:jira-work`. A service account accepts only scoped tokens, which work only
  through the API gateway.
- **`api-token`**: signed in as the account, open the security settings of the Atlassian account
  and create an API token. Set `connection.secrets.email` to the email of that account.

`read:jira-work` covers every request below; no other scope is needed. A token is valid for up to
one year, as chosen when it is created.

The integration only reads, and sends these requests, relative to the API root of the method:

| Request | Used for |
| --- | --- |
| `GET /serverInfo` | the connection check: deployment type and time zone of the site |
| `GET /field` | the connection check, and the ids and names of the fields a mapping asks for |
| `GET /project/search` | the configured projects, 50 keys per request, with every status, expanded with their description, lead and URL; with `"projectKeys": ["*"]`, every visible project, 50 per page, with every status, or without the status filter when Jira refuses it; in `run`, the project of an event |
| `GET /project/{key}` | the configured projects one by one, when Jira refuses the status filter of the project search |
| `GET /project/{key}/component` | the components, page by page |
| `POST /jql/parse` | the validation of the queries, up to 50 per request |
| `GET /search/jql` | the work items, the metrics, the work items holding hours, and the query match of a webhook event |
| `GET /issue/{id}` | a work item read again on a webhook event |
| `GET /issue/{id}/worklog` | the worklogs of a work item started in the open months, for hours, page by page |

Every request is built from the API root: the URLs in the Jira responses are never called.

### Finding the Cloud Id

The cloud id identifies the site on the API gateway. It is the UUID that
`https://<site>.atlassian.net/_edge/tenant_info` returns as `cloudId`, and it also appears in the
addresses of Atlassian Administration for the site. `ibdm` does not look it up: set it in
`connection.parameters.cloud-id`.

### Rate Limiting

At most `maxConcurrency` requests are in flight at once. A request refused for rate limiting,
a `429`, or a `503` with a `Retry-After` header, is retried up to `retry.maxAttempts`
attempts, waiting for the `Retry-After` Jira asks for, or else for a backoff of 2 seconds doubling
up to 30 seconds. Every `429` is logged at Info level with its `RateLimit-Reason`.

Jira Cloud limits bursts of requests, and may also limit a quota of requests over a longer
window: a `429` whose `RateLimit-Reason` names an exhausted quota, `jira-quota-global-based` or
`jira-quota-tenant-based`, is not retried and stops the sync at once, since a quota resets only at
the end of its window. Every other reason is retried. A `Retry-After` longer than
`retry.maxWait` stops the sync too: see [Error Handling](#error-handling). See the
[rate limiting of Jira Cloud] for the limits of the site.

## Setting Up the Jira Webhook

In Jira, an administrator with the _Administer Jira_ permission opens
_Settings → System → Advanced → WebHooks_ and creates a webhook with:

- **URL** — where `ibdm` is published, plus `webhook.path`.
- **Secret** — the same value as `webhook.secret`. Jira does not show the secret again
  once saved: keep it in the secret store.
- **Events** — project created, updated, archived, restored from the archive, moved to the
  recycle bin, restored from the recycle bin and deleted; issue created, updated and deleted;
  worklog created, updated and deleted.
- **JQL** — optionally a filter on the configured projects, such as `project in (PROJ, OPS)` for
  `"projectKeys": ["PROJ", "OPS"]`, so that Jira sends fewer deliveries. `ibdm` does not rely on it:
  it ignores every event of a project outside `projectKeys`. With `"projectKeys": ["*"]`,
  leave it empty, or set it to the projects you want deliveries for: `ibdm` handles the events of
  every project, and reads again each project or work item they name, which succeeds only for
  what the account may browse.

Jira Cloud signs every delivery of a webhook with a secret: the `X-Hub-Signature` header carries
`sha256=` and the hex HMAC-SHA256 of the body keyed with the secret. `ibdm` refuses a delivery
whose signature is missing or does not match, and has no option to accept unsigned deliveries:
the signature is the only authentication of the route. If a gateway in front of `ibdm` requires
authentication, let this path through without it.

A delivery is answered `200` as soon as its signature is checked and the event read, and handled
afterwards; an event `ibdm` does not act on is answered `200` too. Jira Cloud counts only a `200`
as a success. It retries a delivery a few times, minutes apart, when the answer is `408`, `409`,
`425`, `429` or a server error, or when no answer comes, and it may send a delivery twice. A
refused delivery is answered with a server error, so Jira retries it as well: a wrong secret shows
up as repeated Error lines in the logs of `ibdm`. A retried or repeated delivery does no harm,
since every event makes the source read the current state. A change whose deliveries all fail,
for instance while `ibdm` is down for longer than the retries last, waits for the next sync, which
repairs everything but deletes.

## Supported Data Types

| Type | Sync | Webhook | Internal mapping |
| --- | --- | --- | --- |
| `project` | ✅ | ✅ | `projects` |
| `component` | ✅ | ❌ | `components` |
| `issue` | ✅ | ✅ | `issues` |
| `qualitySignals` | ✅ | ✅ | `qualitysignals` |
| `securitySignals` | ✅ | ✅ | `securitysignals` |
| `issueAggregate` | ✅ | ✅ | none: see [Work Item Aggregations](#work-item-aggregations) |
| `worklogTotal` | ✅, with hours enabled | ✅, with hours enabled | `worklogtotals` |

Every data type carries a `site` key shaped as `{key, url}`: `url` is `base-url` without its
trailing slash, and `key` is `base-url` normalised as described in
[Items Are Identified by the Site URL](#items-are-identified-by-the-site-url). Every data type
but `project` carries the project reference `project` as `{id, key}`. Ids are strings, and times
are RFC 3339 strings in UTC.

The keys a mapping reads are always present: an absent value is `null`, an absent list is empty.

A mapping of a data type may declare, in its root `extra`, the keys listed below. A key it does not
declare takes the value of the configuration; the `fields` of an `issue` mapping add to it.
Mappings of a data type that declare the same
`extra` share one read, and every item read is sent to each of them: see
[Fan-out](../explanation/10_mappings.md#fan-out).

### `project`

`project`: `id`, `key`, `name`, `projectTypeKey`, `category` as `{id, name}` or `null`, `url` (the
project in Jira) and `status`: `live`, `archived`, or `deleted` when the project is in the recycle
bin of the site. A project that is not live is written with its status, and nothing else is read
for it: its other items keep their last values.

Next to `project`, `raw` holds the project as Jira returns it, with every key of the response of
the project search: its description, its lead and its URL among them, since the search asks for
them (`expand=description,lead,url`). When Jira refuses the status filter of the search and the
projects are read one by one, `raw` is the response of `GET /project/{key}`, which holds more keys,
such as the components and the versions of the project. The internal mapping `projects` does not
read `raw`.

### `component`

`component`: `id`, `name`. Only the Jira components of a project are read, not those of Compass.
The components of a project that is not live are not read.

Next to `component`, `raw` holds the component as Jira returns it, such as its description, its
lead and its assignee. The internal mapping `components` does not read `raw`.

### `issue`

`issue`: `id`, `key`, `url`, `summary`, `issueType` as `{id, name}`, `status` as `{name, category}`, where
`category` is the key of the status category (`new`, `indeterminate` or `done`), `priority` and
`resolution` as `{name}`, `created`, `updated`, `resolved`, `due`, `labels`, `components`,
`fixVersions` and `versions` as lists of `{id, name}`, `securityLevel` as `{name}`, `parent` as
`{id, key}` and `epic` as `{key}`. `parent` is the work item Jira gives as parent: the epic of a
work item, or the parent of a sub-task. `epic` is the parent when the parent is an epic, and
`null` otherwise: the epic of a sub-task, the parent of its parent, is not read. `summary` is the
summary as Jira returns it, and `null` when Jira returns none or a blank one. These values are
read from a fixed list of system fields, for every work item. Next to `issue`, `fields` holds the
fields the mapping asks for by id, and `fieldsByName` the same fields by name.

| `extra` key | Value |
| --- | --- |
| `jql` | the work item query, instead of `issues.jql` |
| `fields` | the fields to read, in addition to `issues.fields` |

#### Fields of a Work Item

The fields of an `issue` mapping are those of `issues.fields` together with those it
declares in `fields`, each read once: `issues.fields` adds fields to every `issue` mapping, the
internal `issues` included, without writing a mapping. A mapping may ask for any field the field
list of the site describes, system or custom: the description, the assignee, a user
picker, a text field, a Jira Service Management field. A field is named by its id, such as
`customfield_10010`, or by its name, such as `Story Points`. A field the site does not describe
makes the mapping invalid, and so does a name that two fields of the site share: name the field
by its id. An invalid entry of `issues.fields` makes every `issue` mapping invalid. `fieldsByName` leaves out the fields
whose name another field of the site also carries.

The value of a field is passed on as Jira returns it, without any change: a person is the whole
user object, a date is the string Jira returns, a select list is the whole option, and an empty
text is `""`. A field Jira returns no value for is `null`. Jira is asked only for the fixed system
fields and for the fields the mappings of a read ask for, never for every field of a work item.
A mapping receives only the fields it asked for, even when another mapping of the same type asks
for more and the work item is read once for both.

The summary is one of the fixed fields: a mapping reads it as `issue.summary`, with
`{{ .issue.summary | toJSON }}`, without declaring it. A mapping that also lists `summary` in
`fields` receives it in `fields` and `fieldsByName` as well, as Jira returns it, like any other
field.

#### What a Mapping Sends to the Catalog

The source does not decide which data reach the Catalog: the mappings do. The internal mappings
read a minimal set of values, enough for their item types: they send no person, and no free text
but the summary of a work item. A mapping of your own can read anything the account can see, the
`fields` of a work item and the `raw` projects and components, and its author is responsible for
what it sends to the Catalog: people, descriptions, comments and other free text can name people
or customers. Write the items that carry such values to a tenant whose readers may see them: see
[Restricted Data](#restricted-data). Whatever the mappings read, no value read from Jira appears in
the logs or in an error.

An external mapping that reads the description and the assignee of the work items, on an Item Type
Definition of your own domain:

```yaml
apiVersion: example.com/v1
itemFamily: describedworkitems
type: issue
syncable: true
extra:
  fields:
    - Description
    - assignee
mappings:
  identifier: |-
    {{ toJSON (list "jira-described-work-item" .site.key .issue.id) | sha256sum }}
  metadata:
    title: '{{ .issue.key | toJSON }}'
  spec:
    key: '{{ .issue.key | toJSON }}'
    description: '{{ index .fields "description" | toJSON }}'
    assignee: '{{ index .fields "assignee" | toJSON }}'
```

### `qualitySignals`, `securitySignals` and `issueAggregate`

`computedAt`, the time the item was computed, and `metrics`, every metric by name. With
`scope: component`, also `component` as `{id, name}`. The three data types behave alike: each lets
a mapping target its own items.

| `extra` key | Value |
| --- | --- |
| `metrics` | the list of the metrics, required |
| `scope` | `project` (default): one item per project; `component`: one item per component |
| `maxGroups` | the most groups a grouped metric reports, `100` by default |

Each metric is an object with:

- `name`, unique within the mapping;
- `jql`, the query selecting its work items, restricted to the project, or to the component;
- `aggregation`, one of those below;
- `groupBy`, for `count`, `countInWindow` and `countOlderThan`: `priority`, `status`,
  `statusCategory`, `issuetype`, `component`, `label`, `parent` or `epic`;
- `days` and `field`, as the aggregation needs them.

| Aggregation | Parameters | Value |
| --- | --- | --- |
| `count` | — | the number of work items |
| `countInWindow` | `field` (`created` or `resolved`) and `days` | the number of work items created, or resolved, in the last `days` days |
| `countOlderThan` | `days`, or, grouped by priority, none: the service level of each priority in `slaDays` | the number of work items created more than the threshold ago |
| `oldest` | — | `{key, created, ageDays}` of the work item created first, or `null` when none matches |
| `averageResolutionDays` | `days` | the average days from creation to resolution of the work items resolved in the last `days` days, one decimal, or `null` when none |
| `lastUpdated` | — | the time of the last update, or `null` when none matches |

A grouped metric is `{total, groups}`. Grouped by priority, every priority of `priorities` is
reported, zero included. Groups use the names of priorities, statuses, issue types and
components, the key of the status category, the label, and the key of the parent or of the epic.
A work item without a value is counted under `(none)`, and the groups beyond `maxGroups` together
under `(other)`, with a warning. A work item with several components or labels counts once in
each of their groups, and once in `total`.

A `countOlderThan` by service level is `null` when `slaDays` is empty; the priorities
without a service level are `null` in `groups`, and `total` sums the others. Ages are counted from
`computedAt`, in whole days.

The internal mappings declare these metrics:

| Mapping | Metric | Definition |
| --- | --- | --- |
| `qualitysignals` | `openBugs` | `count` of `${bug} AND ${open}`, by priority |
| `qualitysignals` | `openBugsOutOfSla` | `countOlderThan` of `${bug} AND ${open}`, by priority, against `slaDays` |
| `qualitysignals` | `oldestOpenCriticalBug` | `oldest` of `${bug} AND ${open} AND ${critical}` |
| `securitysignals` | `openSecurityIssues` | `count` of `${security} AND ${open}`, by priority |

Counts are exact: the source lists the ids of the matching work items, 5,000 per request, and
counts them. The metrics of an item that share a query share its reads.

### `worklogTotal`

`month` as `YYYY-MM`, `timeZone`, `freezeDate` as `YYYY-MM-DD`, `computedAt`, `totalSeconds`,
`totalHours`, rounded to two decimals, and `categories`, every category by name as
`{seconds, hours}`, `{}` when there is none.

| `extra` key | Value |
| --- | --- |
| `categories` | the hour categories, instead of `hours.categories`, as a map of names to JQL |

## Hours

Hours are read only with `"hours": {"enabled": true}`. For every live project and every open month,
the item holds the time logged on the work items of the project by worklogs started in that month.

- **Months.** The months are cut in `hours.timeZone`, or in the time zone of the site. The
  open months are the current month and, up to day `hours.closeDay` of the current month,
  the previous one. After that day the previous month is frozen: it is never read again, and its
  item keeps its last value. `freezeDate` is that day.
- **Work items.** The work items of a month are those with a worklog dated in the month, a day
  wider on both sides, together with those updated since the month started with time spent on
  them. Jira Cloud's search looks only at the latest 1,000 worklogs of a work item: the second
  search catches the work items whose worklog history is longer.
- **Time zones.** Jira evaluates the dates of these searches in the time zone of the account the
  integration reads with, which may differ from the time zone of the hours: the searches are a
  day wider on both sides to cover the difference. Setting the time zone of the account to the
  time zone of the hours keeps them aligned.
- **Worklogs.** The worklogs of each such work item are read once per project, page by page,
  asking Jira for those started within the wider days of the open months, and those started
  within each month, cut exactly in the time zone of the hours, are summed.
- **Categories.** A category selects work items with a JQL query, which may use the
  [definitions](#definitions). Its total is the time logged in the month on the work items it
  selects. Categories may overlap: a work item counts in every category that selects it, so the
  categories do not add up to the total.

An hours item is written only when every read it needs succeeded.

The hours are totals: they need only the start time and the duration of each worklog, and no data
type carries single worklogs, so nothing else of them is read. Hours are often restricted
information: see [Restricted Data](#restricted-data).

## Webhook Events

| Jira event | What `run` does |
| --- | --- |
| `project_created`, `project_updated`, `project_archived`, `project_restored_archived`, `project_soft_deleted`, `project_restored_deleted` | reads the project again and writes it with its status: `live`, `archived`, or `deleted` while it is in the recycle bin. Nothing is deleted: the other items of a project that is not live keep their last values, and its pending recompute is dropped |
| `project_deleted` | sent when a project is deleted for good, from the recycle bin: deletes the project item, its `qualitySignals`, `securitySignals` and `issueAggregate` items of project scope, and its `worklogTotal` items of the open months. Its components, work items, items of component scope and hours of frozen months stay |
| `jira:issue_created`, `jira:issue_updated` | reads the work item again and, for every group of `issue` mappings sharing a query, writes it when the query still selects it and deletes it otherwise; then asks for a recompute of the project |
| `jira:issue_deleted` | deletes the work item from every `issue` mapping; then asks for a recompute of the project |
| `worklog_created`, `worklog_updated`, `worklog_deleted` | asks for a recompute of the hours of the month the worklog started in; a worklog of a frozen month changes nothing |

Every other event is ignored, and so is every event of a project outside `projectKeys`.
With `"projectKeys": ["*"]` no project is outside: the events of every project are handled as
those of a configured project, `project_created` included, which writes the new project.

- **The query match.** Whether the query of a mapping still selects a work item is asked of the
  Jira search right after the event, naming the work item for reconciliation, so that the search
  sees the work item as it is now even before the search index of the site catches up.
- **Work items that go away.** A work item Jira no longer finds, deleted or no longer visible to
  the account, is deleted from every `issue` mapping. So is a work item whose change log shows it
  moved to a project outside the configured ones; nothing is recomputed for that project.
- **Moves between configured projects.** A work item moved from one configured project to another
  is written with its new project, and its relationship moves with it. Only the new project is
  recomputed: the signals and hours of the old one are corrected by its next change or by a sync.
- **Recomputes.** The recomputes are gathered per project: the first change starts
  `webhook.recomputeDelay`, the changes of the same project that arrive before it ends join
  it, and the signals and hours of the project are then recomputed once, with the same
  computation as a sync. The delay also gives the search index of the site time to catch up. When
  `ibdm` stops, the recomputes still waiting are dropped: see [Stopping](#stopping).

### Stopping

When `ibdm run` receives `SIGTERM` or `SIGINT`, the deliveries already received, and those received
before the server stops listening, are handled in full: their work items and projects are read and
written within the grace period. A recompute already running finishes within the grace period too.

The recomputes still waiting for `webhook.recomputeDelay` are dropped, and so is a recompute
asked for by a delivery handled after the signal: the signals and hours of those projects keep
their values until the next change in the project or the next sync. Projects and work items are not
affected. The number of projects whose recompute was dropped is logged at Warn level with the
message `the webhook is stopping, the recomputes waiting for their delay are dropped`.

See [Stopping `ibdm`](../explanation/30_stopping-ibdm.md) for the grace period and the exit statuses.

## Sync

Sync first reads the configured projects with the project search, asking for every status. With
`"projectKeys": ["*"]`, it reads every project the account may browse instead: the project search
runs without keys, asking for every status, 50 projects per page, and follows the pages until
Jira reports the last one or serves an empty one; the start logs
`the scope is every visible project: every project the account may browse is read` at Info level.
A project listed in no page, because the account cannot see it, is not read and is not an error.
Then,
for each live project, it reads the requested data types in a fixed order: components, work items,
signals, hours. At most `maxConcurrency` projects are read
at once.

Before reading any project, every distinct query of the mappings and of the configuration is
validated by Jira once, with as few requests as possible. A mapping with an invalid `extra` or query is logged at Error level and
skipped, and the other mappings are written.

A sync never deletes: an item whose work item, component or project is gone stays in the Catalog.
See [Using Both Modes](#using-both-modes).

## Error Handling

A failure while reading a part of Jira is logged and does not stop the other parts; the failures
are reported when the sync ends, and `ibdm sync` exits with a non-zero code. What a failure skips
depends on the read:

- a configured project the project search does not return, deleted for good or not visible to
  the account, is skipped and reported;
- with `"projectKeys": ["*"]`, a page of the project search that cannot be read ends the listing
  and is reported: the projects of the earlier pages are read;
- a failing part of a project, such as its components, its work items or one signals item, skips
  that part only, and the next part runs;
- a page of work items that cannot be read ends that listing: the work items of the earlier pages
  are written;
- a work item that cannot be decoded is skipped with a warning; in a signals read it fails the
  read instead, and withholds the item.

A signals or hours item is written whole or not at all: when a read it needs fails, the item is
withheld and keeps its previous value in the Catalog, rather than being overwritten with partial
or zero values. A `null` metric always has a meaning: no matching work item, or no threshold
configured. The sync ends with the Info line `sync completed`, with the items written per data
type, the withheld items, the invalid mappings and the failed parts.

Three failures stop the work at once:

- the connection check, when the site is not Jira Cloud, the credentials are refused, or the field
  list cannot be read: nothing is read without it;
- the hours without a time zone, when the server information cannot be read and
  `hours.timeZone` is not set;
- a `Retry-After` longer than `retry.maxWait`, or a `429` naming an exhausted quota: the
  sync stops, the items already written stay, and the failures collected so far are reported with
  it.

A request that exceeds `httpTimeout` counts as a failure.

In `run`, the queries are validated once, when the webhook starts, and the same three failures
keep it from starting. So does a validation request that fails without Jira judging the queries:
no answer within `httpTimeout`, an error status other than `400` once the retries are spent,
or an answer that cannot be decoded or misses a query. `ibdm run` exits with an error naming the
cause, never a query, and validates the queries again when it is started again.
A query Jira reports as invalid, or a validation request Jira refuses with a `400`, skips the
mappings using it, as in a sync, and the webhook starts with the other mappings.

In `run`, a failure while handling an event is logged at Error level, and nothing is written for
it. A work item that cannot be read again is neither written nor deleted.

Errors and log lines carry project keys, ids, counts, event, mapping and metric names, request
paths and statuses. They never carry the token, the email, the webhook secret, request headers, queries,
webhook bodies or Jira responses: an error response contributes at most the error messages of Jira,
and only their number for a `400`, whose messages repeat the query. The same holds for the errors
and warnings Jira reports about a query: only their number is logged.

## Items Are Identified by the Site URL

The Jira ids are unique only within one site. The internal mappings combine them with the site
key, derived from `base-url` whatever the authentication method:

- the scheme is dropped;
- the host is lowercased;
- the default port of the scheme, `:80` for `http` and `:443` for `https`, is dropped, any other
  port is kept;
- the path is kept as is;
- the trailing slash is removed.

For example, `HTTPS://Example.atlassian.net:443/` and `https://example.atlassian.net` both give the
key `example.atlassian.net`.

| Item | Name: the SHA-256 of the JSON list |
| --- | --- |
| project | `["jira-project", site key, project id]` |
| component | `["jira-component", site key, component id]` |
| work item | `["jira-issue", site key, work item id]` |
| quality signals | `["jira-quality-signals", site key, project id]` |
| security signals | `["jira-security-signals", site key, project id]` |
| hours | `["jira-worklog-total", site key, project id, month]` |

Ids never change, so renaming a project key, a component or a work item key updates the same item.
The `part-of.mia-platform.eu` relationship of an item is named after the SHA-256 of its source and
relationship type URNs: every item has one project, so a work item moved to another project keeps
its relationship, which then points at the new project, and a delete removes it even when the event
does not name the project.

Changing `base-url` to an address with a different key, such as the new URL of a renamed site,
creates a new set of items, and the old ones stay in the Catalog. Switching between `api-token` and
`scoped-token` with the same `base-url` keeps the same items.

## Internal Mappings

`ibdm` ships these internal mappings for Jira (`ibdm mappings list jira`), each writing the Item
Type Definition of the same name in the `jira.mia-platform.eu` group:

- `projects` — maps each project to an item of `projects.jira.mia-platform.eu`, titled with the
  project name.
- `components` — maps each component to an item of `components.jira.mia-platform.eu`, titled with
  the component name.
- `issues` — maps each work item to an item of `issues.jira.mia-platform.eu`, titled with the key
  of the work item. It reads `issue.summary` into `summary`, `null` when Jira returns none: the
  summary is free text written by people, and is the only one the internal mappings read. It
  declares no `fields`: its items hold in `fields` and `fieldsByName` only those of
  `issues.fields`.
- `qualitysignals` — maps the quality signals of each project to an item of
  `qualitysignals.jira.mia-platform.eu`, titled `<project key> quality signals`.
- `securitysignals` — maps the security signals of each project to an item of
  `securitysignals.jira.mia-platform.eu`, titled `<project key> security signals`.
- `worklogtotals` — maps the hours of each project and month to an item of
  `worklogtotals.jira.mia-platform.eu`, titled `<project key> hours <month>`.

Every item but a project _is part of_ its project, through a `part-of.mia-platform.eu`
relationship. The internal mappings relate Jira items only to Jira items.

The `spec` of every item holds `site` and the values of its data type as described in
[Supported Data Types](#supported-data-types), but `raw`; the items other than projects also hold
`project`.

For local development and debugging, write the items to the standard output instead of the
Catalog, by replacing the destination of the document:

```sh
jq '.destination = {"type": "stdout"}' ./config.json | ibdm sync --config -
```

### Work Item Aggregations

The `issueAggregate` data type computes metrics as the signals do, and has no internal mapping: it
is for the breakdowns a team wants beyond the built-in signals, such as the open work items per
epic, per component or per label, or the average resolution time of the last month. Write an
external mapping of type `issueAggregate` on an Item Type Definition of your own domain, declare
its metrics in the root `extra`, and relate it to the project item with the same `part-of`
relationship the internal mappings use:

```yaml
apiVersion: example.com/v1
itemFamily: breakdowns
type: issueAggregate
syncable: true
extra:
  metrics:
    - { name: openByEpic, jql: "${open}", aggregation: count, groupBy: epic }
    - { name: openByComponent, jql: "${open}", aggregation: count, groupBy: component }
    - { name: resolutionDays, jql: "issuetype = Story", aggregation: averageResolutionDays, days: 30 }
mappings:
  identifier: |-
    {{ toJSON (list "jira-breakdowns" .site.key .project.id) | sha256sum }}
  metadata:
    title: '{{ printf "%s breakdowns" .project.key | toJSON }}'
  spec:
    project: '{{ .project | toJSON }}'
    computedAt: '{{ .computedAt | toJSON }}'
    metrics: '{{ .metrics | toJSON }}'
  extra:
    - apiVersion: mia-platform.eu/v1
      itemFamily: relationships
      deletePolicy: "cascade"
      identifier: |-
        {{ $src := printf "urn:mia-platform-catalog:example.com:v1:Breakdown:%s" (toJSON (list "jira-breakdowns" .site.key .project.id) | sha256sum) -}}
        {{- printf "%s-%s" $src "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu" | sha256sum }}
      sourceRef: |-
        urn:mia-platform-catalog:example.com:v1:Breakdown:{{ toJSON (list "jira-breakdowns" .site.key .project.id) | sha256sum }}
      targetRef: |-
        urn:mia-platform-catalog:jira.mia-platform.eu:v1:Project:{{ toJSON (list "jira-project" .site.key .project.id) | sha256sum }}
      typeRef: "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
```

Add it to `mappings.files`, next to the internal mappings:

```json
{
  "files": ["/etc/ibdm/mappings/jira-breakdowns.yaml"],
  "include": ["all"]
}
```

`groupBy: epic` groups the work items by the epic their parent is, as `epic` is described in
[`issue`](#issue): sub-tasks and work items without an epic count under `(none)`. With
`scope: component`, add `.component.id` to the identifier.

## Restricted Data

The Catalog restricts read access per item type, so information that only some people may see,
such as the hours, or the security signals where they are sensitive, is written to a separate
tenant with restricted access, by a second `ibdm` instance:

- the main instance runs with `hours.enabled` `false` and leaves out the restricted mappings,
  for example with `"mappings": {"include": ["all"], "exclude": ["worklogtotals"]}`;
- the second instance writes to the restricted tenant, enables the hours and selects only the
  mappings it needs plus `projects`, so that the `part-of` relationships resolve in that tenant:
  `"mappings": {"include": ["projects", "worklogtotals"]}`;
- in `run`, each instance has its own webhook registered in Jira, with its own secret.

## Relationships to Other Integrations

The internal mappings relate Jira items only to Jira items. To relate a Jira project to an item of
another integration, such as the repository a team works in, write an external mapping of type
`project` on an Item Type Definition of your own domain, with a relationship extra that looks the
target up in a table. Items without an entry in the table get no relationship:

```yaml
apiVersion: example.com/v1
itemFamily: projectlinks
type: project
syncable: true
mappings:
  identifier: |-
    {{ toJSON (list "jira-project-link" .site.key .project.id) | sha256sum }}
  metadata:
    title: '{{ .project.key | toJSON }}'
  spec:
    key: '{{ .project.key | toJSON }}'
  extra:
    - apiVersion: mia-platform.eu/v1
      itemFamily: relationships
      deletePolicy: "cascade"
      createIf: |-
        {{ $repositories := object "PROJ" "urn:mia-platform-catalog:example.com:v1:Repository:my-repo" -}}
        {{- if get .project.key $repositories "" }}true{{ else }}false{{ end }}
      identifier: |-
        {{ toJSON (list "jira-project-repository" .site.key .project.id) | sha256sum }}
      sourceRef: |-
        urn:mia-platform-catalog:jira.mia-platform.eu:v1:Project:{{ toJSON (list "jira-project" .site.key .project.id) | sha256sum }}
      targetRef: |-
        {{ $repositories := object "PROJ" "urn:mia-platform-catalog:example.com:v1:Repository:my-repo" -}}
        {{- get .project.key $repositories "" }}
      typeRef: "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:depends-on.mia-platform.eu"
```

Copy the URNs of the targets from the Catalog, and use a relationship type defined in your
Catalog.

## Example Rules

The values of the items are meant for Catalog rules. These conditions are CEL expressions over
the `spec` of the items:

| Item type | Condition | Holds when |
| --- | --- | --- |
| `qualitysignals` | `spec.metrics.openBugs.groups.Highest == 0` | no open bug has the highest priority |
| `qualitysignals` | `spec.metrics.openBugsOutOfSla == null \|\| spec.metrics.openBugsOutOfSla.total == 0` | no open bug is past its service level, or no service level is configured |
| `qualitysignals` | `spec.metrics.oldestOpenCriticalBug == null \|\| spec.metrics.oldestOpenCriticalBug.ageDays <= 14` | no open critical bug is older than two weeks, as of `computedAt` |
| `securitysignals` | `spec.metrics.openSecurityIssues.total == 0` | no open security work item |
| `projects` | `spec.key.matches('^[A-Z]{2,6}$') && spec.name.matches('^[A-Z][A-Za-z0-9 -]+$')` | the project follows the naming convention |
| `worklogtotals` | `!has(spec.categories.training) \|\| spec.categories.training.hours <= 40.0` | at most 40 hours of training in the month |

Restrict a rule on projects to some of them with the same kind of condition on the key, such as
`spec.project.key.matches('^(PROJ|OPS)$')` on the items that carry a project reference.

## Using Both Modes

`run` keeps projects and work items current and deletes them, but it does not see components, the
passing of time, nor the deliveries Jira could not make. A scheduled `sync` repairs them, but
never deletes. Run both:

- `run`, for freshness and deletes;
- a scheduled `sync`, daily for example, for the components, the time-dependent metrics
  (`oldestOpenCriticalBug.ageDays`, `openBugsOutOfSla`) and the changes whose delivery was lost.

How `sync` is scheduled, such as a Kubernetes CronJob next to the `run` Deployment, is a choice of
the deployment.

Combining the modes has one race: a sync that read a work item just before it was deleted, and
writes it just after the delete event, writes it again, and since a sync never deletes, the work
item stays in the Catalog until it is removed by hand.

## Sizing

The number of requests grows with the projects, the work items selected and, above all, the hours.
An estimate, assuming for every project 1,000 work items selected by the work item query, read 100
per page, and 150 work items with time logged in the month:

- **Without hours**, a project costs about 20 requests: its components, 10 pages of work items,
  and a few searches for the signals, since a count reads only ids, 5,000 per request. The
  projects themselves cost one request per 50 projects. 100 projects cost about 2,000 requests.
- **With hours**, two open months and two categories, the same project costs about 180 requests,
  most of them for the hours: two searches per open month for the total and for each category,
  and one worklog read for each of the 150 work items, whatever the number of months and
  categories. 100 projects cost about 18,000 requests, about 15 minutes at 4 requests in flight
  answered in a fifth of a second each.

A worklog read asks Jira only for the worklogs started in the open months, so a long-lived work
item that collects time for years, such as a catch-all for meetings or training, does not make
the response grow with its history.

With `"projectKeys": ["*"]`, the cost grows with every project the account may browse, archived
projects and those in the recycle bin included in the listing, although nothing else is read for
them. A new project in Jira adds its requests to the next sync without any change to the
configuration: keep the _Browse projects_ permission of the account to the projects to record.

Jira Cloud limits the bursts of requests of a site, with lower limits on free plans than on paid
ones: see the [rate limiting of Jira Cloud]. `maxConcurrency` keeps the integration well
below them by default; raise it only as far as the limits of the site allow, keeping in mind the
other integrations of the site. A daily sync fits most sites, while an hourly sync with hours
enabled usually does not: keep the hours on a separate, less frequent schedule when they are the
bulk of the requests.

## Limitations

- **A sync never deletes.** Items of deleted projects, components and work items stay in the
  Catalog; `run` deletes projects and work items as their events arrive.
- **No deprecation.** The source writes the state of a project, `live`, `archived` or `deleted`,
  and never deprecates an item.
- **Components and time-dependent metrics need a sync.** Jira sends no component events, and the
  age of a work item changes without one.
- **Webhook retries are bounded.** Jira Cloud retries a failed delivery only a few times: a change
  missed while `ibdm` is down for longer waits for the next sync, and a missed delete is never
  applied.
- **The project status filter is experimental.** Jira documents the status filter of the project
  search as experimental. If Jira refuses it, the source logs a warning and reads the configured
  projects one by one, one request per project. With `"projectKeys": ["*"]`, it runs the search again
  without the filter, which returns the live projects only: archived projects and those in the
  recycle bin are not seen in that run, and the warning says so.
- **A project the account stops seeing keeps its items.** With `"projectKeys": ["*"]`, a project
  that leaves the scope, because the account loses the _Browse projects_ permission on it, is no
  longer read, and since a sync never deletes, its items stay in the Catalog with their last
  values.
- **A project in the recycle bin is not deleted.** It is written with `status: deleted` and its
  other items keep their last values, until Jira deletes it for good and sends `project_deleted`.
- **The combined-modes race** described in [Using Both Modes](#using-both-modes).
- **Rejections are not in the exit code.** A template error or an item the Catalog rejects is
  logged, but does not change the exit code of the sync.
- **Hours can come out low without an error.** A worklog the account cannot see is left out; and
  a work item neither updated in the month nor found by its worklog date, which Jira's search
  looks for only among the latest 1,000 worklogs of a work item, can be missed.
- **Frozen months ignore late corrections.** A worklog added to or changed in a frozen month does
  not change its item.
- **Identity follows `base-url`**, as described in
  [Items Are Identified by the Site URL](#items-are-identified-by-the-site-url).

[Jira Cloud]: https://www.atlassian.com/software/jira
[Jira Cloud REST API version 2]: https://developer.atlassian.com/cloud/jira/platform/rest/v2/intro/
[rate limiting of Jira Cloud]: https://developer.atlassian.com/cloud/jira/platform/rate-limiting/
