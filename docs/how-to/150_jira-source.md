# Jira Integration

The Jira Integration of `ibdm` records the projects of a [Jira Data Center] site in the
Mia-Platform Catalog, with their components, a selection of their work items, quality and
security signals computed on the work items, and, on request, the hours logged on them per month.
It reads the [Jira REST API version 2] with a personal access token, and supports two modes:

- **Sync** — pull-based: reads the configured projects and everything requested for them, and
  exits.
- **Run (Webhook)** — push-based: starts an HTTP server that receives the webhook Jira sends on
  every change, keeps projects and work items current, deletes them when they go away, and
  recomputes the signals and hours of the projects that changed.

Only Jira Data Center 11.0 or later is supported. Jira Cloud is refused at start.

## Commands

The commands below use every internal mapping shipped for the integration. To choose which of
them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

### Sync

```sh
ibdm sync jira --include-internal-mappings=all
```

Performs a one-off synchronisation: checks the connection, validates every query, reads the
configured projects and exits.

### Run (Webhook Listener)

```sh
ibdm run jira --include-internal-mappings=all
```

Checks the connection and validates every query as a sync does, then serves the webhook on
`JIRA_WEBHOOK_PATH` and handles every delivery in the background. The server listens on
`HTTP_HOST` (default `0.0.0.0`) and `HTTP_PORT` (default `3000`).

## Internal Mappings and Their Dependencies

`ibdm mappings list jira` prints the internal mappings of this integration. Select them with
`--include-internal-mappings`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) | Its relationships point at |
| --- | --- | --- | --- |
| `projects` | one item per configured project | read again on `project_created` and `project_updated`, deleted on `project_deleted` | — |
| `components` | one item per component of a live project | not kept current: Jira sends no component events | `projects` |
| `issues` | one item per work item the work item query selects | read again on every work item event, written while the query selects it and deleted otherwise; deleted on `jira:issue_deleted` | `projects` |
| `qualitysignals` | one item per live project | recomputed after the work item events of the project; deleted on `project_deleted` | `projects` |
| `securitysignals` | one item per live project | recomputed after the work item events of the project; deleted on `project_deleted` | `projects` |
| `worklogtotals` | one item per live project and open month, only with `JIRA_HOURS_ENABLED` | recomputed after the work item and worklog events of the project; the open months deleted on `project_deleted` | `projects` |

Select `projects` with any other mapping. Each mapping works alone, with these limits:

- **Relationships are written anyway.** Every item but a project is related to its project with a
  `part-of.mia-platform.eu` relationship, written even when `projects` is not selected: the
  relationships then point at project items the run does not write.
- **Only the requested data are read.** `projects` alone reads one project per configured key and
  runs no query. The work items are listed only for `issues`, the components only for
  `components` and for signals computed per component, and the worklogs only for `worklogtotals`
  with hours enabled.
- **`worklogtotals` needs `JIRA_HOURS_ENABLED=true`.** Otherwise it is selected but never read, and
  the start logs `hours are disabled, the worklogTotal data type is not read` at Info level.

Some values change with the passing of time alone, and `run` keeps them current only as of their
`computedAt`: the age of the oldest open critical bug (`oldestOpenCriticalBug.ageDays`) and the
bugs out of their service level (`openBugsOutOfSla`). At start, `run` logs at Info level, with the
message `webhook events do not keep these mappings current, schedule a sync to refresh them`, every
selected mapping it does not keep current: `components`, and every signals mapping with such a
metric, `qualitysignals` among the internal ones. See [Using Both Modes](#using-both-modes).

## Requirements

- **Jira Data Center 11.0 or later.** The connection check reads `/rest/api/2/serverInfo` and
  refuses Jira Cloud and older versions. A site that does not let the token read the server
  information is accepted with a warning: the version is then not checked, and the hours need
  `JIRA_HOURS_TIME_ZONE`.
- **A personal access token** of an account that can browse every configured project. To create
  one, open the profile of the account in Jira and select **Personal Access Tokens**. A personal
  access token can expire: when it does, or when Jira refuses it, the connection check fails at
  start with an error naming `JIRA_TOKEN`. Renew the token before its expiry date.
- **For hours**, the account must see every worklog: a worklog restricted to a group or a project
  role the account does not belong to is left out of the totals without any error.
- **For `run`**, a Jira administrator registers the webhook, and the webhook route of `ibdm` must be
  reachable from Jira: see [Setting Up the Jira Webhook](#setting-up-the-jira-webhook).

Set the token and the webhook secret from a secret store, never in a manifest or an image. On
Kubernetes, read them from a Secret:

```yaml
env:
  - name: JIRA_TOKEN
    valueFrom:
      secretKeyRef:
        name: ibdm-jira
        key: token
  - name: JIRA_WEBHOOK_SECRET
    valueFrom:
      secretKeyRef:
        name: ibdm-jira
        key: webhook-secret
```

## Configuration

All configuration is read from environment variables. Lists are comma separated. The three
variables whose values are JQL, `JIRA_DEFINITIONS`, `JIRA_SLA_DAYS` and `JIRA_HOURS_CATEGORIES`,
hold a JSON object, because JQL contains commas, colons and quotes.

A configuration error stops the start and names the variable, never its value: a JQL or a token
is never printed.

### Environment Variables

| Env Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `JIRA_URL` | Yes | _(empty)_ | Base URL of the site, `http` or `https`, with an optional path (e.g. `https://jira.example.com` or `https://jira.example.com/jira`). It must not include user information, a query or a fragment. It also identifies the site in the Catalog: see [Items Are Identified by the Site URL](#items-are-identified-by-the-site-url). |
| `JIRA_TOKEN` | Yes | _(empty)_ | Personal access token, sent as `Authorization: Bearer <token>` and never logged. |
| `JIRA_PROJECT_KEYS` | Yes | _(empty)_ | Keys of the projects to read, such as `PROJ,OPS`: uppercase letters, digits and underscores, starting with a letter, each listed once. |
| `JIRA_DEFINITIONS` | No | _(empty)_ | JSON object of named JQL fragments, merged over the defaults: see [Definitions](#definitions). |
| `JIRA_PRIORITIES` | No | `Highest,High,Medium,Low,Lowest` | The priorities of the site. A metric grouped by priority reports each of them, zero included. |
| `JIRA_SLA_DAYS` | No | _(empty)_ | JSON object mapping a priority to the days a work item may stay open, at least `1`, such as `{"Highest": 2, "High": 7}`. Used by `openBugsOutOfSla`. |
| `JIRA_ISSUES_JQL` | No | `issuetype = Story` | The work item query of the `issue` data type. |
| `JIRA_ISSUES_FIELDS` | No | _(empty)_ | Fields read for every work item besides the fixed ones, by id or by name: see [Fields of a Work Item](#fields-of-a-work-item). |
| `JIRA_HOURS_ENABLED` | No | `false` | Read the `worklogTotal` data type. |
| `JIRA_HOURS_TIME_ZONE` | No | the time zone of the server | IANA time zone the months of the hours are cut in, such as `Europe/Rome`. Required with hours when the server information cannot be read. |
| `JIRA_HOURS_CLOSE_DAY` | No | `5` | Day of the next month, from `1` to `28`, after which the hours of a month are frozen. |
| `JIRA_HOURS_CATEGORIES` | No | _(empty)_ | JSON object of hour categories: a name mapped to the JQL selecting its work items. See [Hours](#hours). |
| `JIRA_WEBHOOK_PATH` | No | `/jira/webhook` | HTTP path on which the webhook listener accepts deliveries. Must start with `/`. |
| `JIRA_WEBHOOK_SECRET` | **Webhook** | _(empty)_ | The secret configured on the Jira webhook. Required by `run` only: a sync runs without it. |
| `JIRA_WEBHOOK_RECOMPUTE_DELAY` | No | `60s` | How long `run` waits after the first change of a project before recomputing its signals and hours, from `5s` to `15m`. |
| `JIRA_HTTP_TIMEOUT` | No | `30s` | Timeout of every HTTP request, as a Go `time.Duration`. Must be positive. |
| `JIRA_PAGE_SIZE` | No | `100` | Work items per page of a listing, from `1` to `1000`. Counts read no work item at all. |
| `JIRA_MAX_CONCURRENCY` | No | `4` | Requests in flight at once, from `1` to `16`. It also bounds the projects read at once. |
| `JIRA_RETRY_MAX_ATTEMPTS` | No | `5` | Attempts of a request Jira refuses for rate limiting, the first included, from `1` to `10`. |
| `JIRA_RETRY_MAX_WAIT` | No | `60s` | Longest `Retry-After` the source waits for. A longer one stops the sync. |

The names of definitions start with a letter and hold only letters and digits. The names of
metrics and hour categories start with a lowercase letter and hold only letters and digits, since
they become keys of the items, such as `metrics.openBugs` and `categories.training`.

A configuration of a site with a `Critical` priority, service levels for the two highest
priorities and two hour categories:

```sh
export JIRA_URL="https://jira.example.com"
export JIRA_TOKEN="my-personal-access-token"
export JIRA_PROJECT_KEYS="PROJ,OPS"
export JIRA_DEFINITIONS='{"critical": "priority in (Highest, Critical)"}'
export JIRA_PRIORITIES="Highest,Critical,High,Medium,Low"
export JIRA_SLA_DAYS='{"Highest": 2, "Critical": 3, "High": 7}'
export JIRA_ISSUES_JQL="issuetype in (Story, Epic)"
export JIRA_ISSUES_FIELDS="Story Points"
export JIRA_HOURS_ENABLED="true"
export JIRA_HOURS_TIME_ZONE="Europe/Rome"
export JIRA_HOURS_CATEGORIES='{"training": "labels = training", "support": "issuetype = Support"}'
export JIRA_WEBHOOK_SECRET="my-webhook-secret"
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

`JIRA_DEFINITIONS` replaces a default or adds a definition, such as `{"critical": "priority in
(Highest, Critical)"}` on a site with a `Critical` priority. A definition cannot itself use a
placeholder. The quality and security signals of the internal mappings are written with these
four names, so check them against the schemes of the site before the first sync: wrong
definitions give metrics that look right and are not.

A query must not hold an `ORDER BY` clause: the source lists the work items of a project in id
order, which lets a listing cross the result window of the site.

## Authentication

The integration authenticates with a personal access token sent as a bearer token. It only sends
read requests:

| Request | Used for |
| --- | --- |
| `GET /rest/api/2/serverInfo` | the connection check: deployment type, version and time zone |
| `GET /rest/api/2/field` | the connection check, and the types of the fields a mapping asks for |
| `GET /rest/api/2/project/{key}` | the projects |
| `GET /rest/api/2/project/{key}/components` | the components |
| `GET /rest/api/2/search` | the validation of the queries, the work items, the metrics and the work items holding hours |
| `GET /rest/api/2/issue/{id}` | a work item read again on a webhook event |
| `GET /rest/api/2/issue/{id}/worklog` | the worklogs of a work item, for hours |

Every request is built from `JIRA_URL`: the URLs in the Jira responses are never called.

At most `JIRA_MAX_CONCURRENCY` requests are in flight at once. A request refused for rate limiting,
a `429`, or a `503` with a `Retry-After` header, is retried up to `JIRA_RETRY_MAX_ATTEMPTS`
attempts, waiting for the `Retry-After` Jira asks for, or else for a backoff of 2 seconds doubling
up to 30 seconds. Every `429` is logged at Info level. A `Retry-After` longer than
`JIRA_RETRY_MAX_WAIT` stops the sync: see [Error Handling](#error-handling).

## Setting Up the Jira Webhook

In Jira, a system administrator opens _Administration → System → WebHooks_ and creates a webhook
with:

- **URL** — where `ibdm` is published, plus `JIRA_WEBHOOK_PATH`.
- **Secret** — the same value as `JIRA_WEBHOOK_SECRET`.
- **Events** — under _Project related events_: project created, updated and deleted; under
  _Issue related events_: issue created, updated and deleted, and worklog created, updated and
  deleted.
- **JQL** — optionally a filter on the configured projects, such as `project in (PROJ, OPS)`, so
  that Jira sends fewer deliveries. `ibdm` does not rely on it: it ignores every event of a
  project outside `JIRA_PROJECT_KEYS`.

Jira Data Center signs every delivery: the `X-Hub-Signature` header carries `sha256=` and the hex
HMAC-SHA256 of the body keyed with the secret. `ibdm` refuses a delivery whose signature is
missing or does not match, and has no option to accept unsigned deliveries: the signature is the
only authentication of the route. If a gateway in front of `ibdm` requires authentication, let
this path through without it.

A delivery is answered as soon as its signature is checked and the event read, and handled
afterwards. Jira sends webhooks asynchronously and does not retry them: a delivery lost while
`ibdm` is down or unreachable is lost, and the next sync repairs everything but deletes. A
delivery received twice does no harm, since every event makes the source read the current state.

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

Every data type carries a `site` key shaped as `{key, url}`: `url` is `JIRA_URL` without its
trailing slash, and `key` is `JIRA_URL` normalised as described in
[Items Are Identified by the Site URL](#items-are-identified-by-the-site-url). Every data type
but `project` carries the project reference `project` as `{id, key}`. Ids are strings, and times
are RFC 3339 strings in UTC.

The keys a mapping reads are always present: an absent value is `null`, an absent list is empty.

A mapping of a data type may declare, in its root `extra`, the keys listed below. A key it does not
declare takes the value of the configuration. Mappings of a data type that declare the same
`extra` share one read, and every item read is sent to each of them: see
[Fan-out](../explanation/10_mappings.md#fan-out).

### `project`

`project`: `id`, `key`, `name`, `projectTypeKey`, `category` as `{id, name}` or `null`, `url` (the
project in Jira) and `status`, `live` or `archived`. An archived project is written with its
status, and nothing else is read for it.

### `component`

`component`: `id`, `name`, `archived`. The components of an archived project are not read.

### `issue`

`issue`: `id`, `key`, `url`, `issueType` as `{id, name}`, `status` as `{name, category}`, where
`category` is the key of the status category (`new`, `indeterminate` or `done`), `priority` and
`resolution` as `{name}`, `created`, `updated`, `resolved`, `due`, `labels`, `components`,
`fixVersions` and `versions` as lists of `{id, name}`, `securityLevel` as `{name}`, `parent` as
`{id, key}` and `epic` as `{key}`, the work item the Epic Link field points at. Next to `issue`,
`fields` holds the selected fields by id, and `fieldsByName` the same fields by name.

| `extra` key | Value |
| --- | --- |
| `jql` | the work item query, instead of `JIRA_ISSUES_JQL` |
| `fields` | the fields to read, instead of `JIRA_ISSUES_FIELDS` |

#### Fields of a Work Item

A field is named by its id, such as `customfield_10010`, or by its name, such as `Story Points`.
A name that two fields of the site share is refused: name the field by its id. `fieldsByName`
leaves out the fields whose name another field of the site also carries.

The source passes on no personal data, so only these fields can be read:

- the system fields listed above;
- the custom fields whose type is a number, a date or a date and time, a URL, a select list
  (single, multiple or cascading), a labels field, a version or a list of versions, a list of
  components, a project, or the Epic Link.

Every other field is refused, a mapping asking for it is invalid: summary, description,
environment, comments, attachments, links, sub-tasks, time tracking, worklogs, watchers, votes,
user and group pickers, free text fields, Jira Service Management fields, and every field the
field list of the site does not describe. Projects, components, worklogs and webhook payloads are
read the same way: people, descriptions and comments are dropped as soon as they are read, and
reach neither the Catalog nor the logs.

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
| `countOlderThan` | `days`, or, grouped by priority, none: the service level of each priority in `JIRA_SLA_DAYS` | the number of work items created more than the threshold ago |
| `oldest` | — | `{key, created, ageDays}` of the work item created first, or `null` when none matches |
| `averageResolutionDays` | `days` | the average days from creation to resolution of the work items resolved in the last `days` days, one decimal, or `null` when none |
| `lastUpdated` | — | the time of the last update, or `null` when none matches |

A grouped metric is `{total, groups}`. Grouped by priority, every priority of `JIRA_PRIORITIES` is
reported, zero included. Groups use the names of priorities, statuses, issue types and
components, the key of the status category, the label, and the key of the parent or of the epic.
A work item without a value is counted under `(none)`, and the groups beyond `maxGroups` together
under `(other)`, with a warning. A work item with several components or labels counts once in
each of their groups, and once in `total`.

A `countOlderThan` by service level is `null` when `JIRA_SLA_DAYS` is empty; the priorities
without a service level are `null` in `groups`, and `total` sums the others. Ages are counted from
`computedAt`, in whole days.

The internal mappings declare these metrics:

| Mapping | Metric | Definition |
| --- | --- | --- |
| `qualitysignals` | `openBugs` | `count` of `${bug} AND ${open}`, by priority |
| `qualitysignals` | `openBugsOutOfSla` | `countOlderThan` of `${bug} AND ${open}`, by priority, against `JIRA_SLA_DAYS` |
| `qualitysignals` | `oldestOpenCriticalBug` | `oldest` of `${bug} AND ${open} AND ${critical}` |
| `securitysignals` | `openSecurityIssues` | `count` of `${security} AND ${open}`, by priority |

Counts are exact, read from Jira without listing the work items. The metrics of an item that
share a query share its reads.

### `worklogTotal`

`month` as `YYYY-MM`, `timeZone`, `freezeDate` as `YYYY-MM-DD`, `computedAt`, `totalSeconds`,
`totalHours`, rounded to two decimals, and `categories`, every category by name as
`{seconds, hours}`, `{}` when there is none.

| `extra` key | Value |
| --- | --- |
| `categories` | the hour categories, instead of `JIRA_HOURS_CATEGORIES`, as a map of names to JQL |

## Hours

Hours are read only with `JIRA_HOURS_ENABLED=true`. For every live project and every open month,
the item holds the time logged on the work items of the project by worklogs started in that month.

- **Months.** The months are cut in `JIRA_HOURS_TIME_ZONE`, or in the time zone of the server. The
  open months are the current month and, up to day `JIRA_HOURS_CLOSE_DAY` of the current month,
  the previous one. After that day the previous month is frozen: it is never read again, and its
  item keeps its last value. `freezeDate` is that day.
- **Work items.** The work items of a month are those with a worklog dated in the month, a day
  wider on both sides, together with those updated since the month started with time spent on
  them: the second search catches the work items whose worklog history is longer than what the
  first one looks at.
- **Worklogs.** The worklogs of each such work item are read whole, once per project, and those
  started within the month, cut exactly in the time zone, are summed.
- **Categories.** A category selects work items with a JQL query, which may use the
  [definitions](#definitions). Its total is the time logged in the month on the work items it
  selects. Categories may overlap: a work item counts in every category that selects it, so the
  categories do not add up to the total.

An hours item is written only when every read it needs succeeded.

The worklogs are read with their authors and comments, but only their start time and duration are
kept. Hours are often restricted information: see [Restricted Data](#restricted-data).

## Webhook Events

| Jira event | What `run` does |
| --- | --- |
| `project_created`, `project_updated` | reads the project again and writes it |
| `project_deleted` | deletes the project item, its `qualitySignals`, `securitySignals` and `issueAggregate` items of project scope, and its `worklogTotal` items of the open months. Its components, work items, items of component scope and hours of frozen months stay |
| `jira:issue_created`, `jira:issue_updated` | reads the work item again and, for every group of `issue` mappings sharing a query, writes it when the query still selects it and deletes it otherwise; then asks for a recompute of the project |
| `jira:issue_deleted` | deletes the work item from every `issue` mapping; then asks for a recompute of the project |
| `worklog_created`, `worklog_updated`, `worklog_deleted` | asks for a recompute of the hours of the month the worklog started in; a worklog of a frozen month changes nothing |

Every other event is ignored, and so is every event of a project outside `JIRA_PROJECT_KEYS`.

- **The query match.** Whether the query of a mapping still selects a work item is asked of the
  Jira search right after the event, so it reflects what the search index of the site holds at
  that moment. The index may lag behind the change by a few seconds: a scheduled sync corrects a
  work item matched against a stale index.
- **Work items that go away.** A work item Jira no longer finds, deleted or no longer visible to
  the account, is deleted from every `issue` mapping. So is a work item whose change log shows it
  moved to a project outside the configured ones; nothing is recomputed for that project.
- **Moves between configured projects.** A work item moved from one configured project to another
  is written with its new project, and its relationship moves with it. Only the new project is
  recomputed: the signals and hours of the old one are corrected by its next change or by a sync.
- **Recomputes.** The recomputes are gathered per project: the first change starts
  `JIRA_WEBHOOK_RECOMPUTE_DELAY`, the changes of the same project that arrive before it ends join
  it, and the signals and hours of the project are then recomputed once, with the same
  computation as a sync. The delay also gives the search index of the site time to catch up. When
  `ibdm` stops, the recomputes still waiting are dropped: the next change or the next sync brings
  the items up to date.

## Sync

For each configured project, sync reads the project, then the requested data types in a fixed
order: components, work items, signals, hours. At most `JIRA_MAX_CONCURRENCY` projects are read
at once.

Before reading any project, every distinct query of the mappings and of the configuration is
validated by Jira once. A mapping with an invalid `extra` or query is logged at Error level and
skipped, and the other mappings are written.

A sync never deletes: an item whose work item, component or project is gone stays in the Catalog.
See [Using Both Modes](#using-both-modes).

## Error Handling

A failure while reading a part of Jira is logged and does not stop the other parts; the failures
are reported when the sync ends, and `ibdm sync` exits with a non-zero code. What a failure skips
depends on the read:

- a configured project that cannot be found, deleted or not visible to the account, is skipped
  and reported;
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

- the connection check, when the server is Jira Cloud or older than 11.0, the token is refused, or
  the field list cannot be read: nothing is read without it;
- the hours without a time zone, when the server information cannot be read and
  `JIRA_HOURS_TIME_ZONE` is not set;
- a `Retry-After` longer than `JIRA_RETRY_MAX_WAIT`: the sync stops, the items already written
  stay, and the failures collected so far are reported with it.

A request that exceeds `JIRA_HTTP_TIMEOUT` counts as a failure.

In `run`, a failure while handling an event is logged at Error level, and nothing is written for
it. A work item that cannot be read again is neither written nor deleted.

Errors and log lines carry project keys, ids, counts, event, mapping and metric names, request
paths and statuses. They never carry the token, the webhook secret, request headers, queries,
webhook bodies or Jira responses: an error response contributes at most the error messages of Jira,
and only their number for a `400`, whose messages repeat the query.

## Items Are Identified by the Site URL

The Jira ids are unique only within one site. The internal mappings combine them with the site
key, derived from `JIRA_URL`:

- the scheme is dropped, so moving from `http` to `https` keeps the same items;
- the host is lowercased;
- the default port of the scheme, `:80` for `http` and `:443` for `https`, is dropped, any other
  port is kept;
- the path is kept as is;
- the trailing slash is removed.

For example, `HTTPS://Jira.Example.com:443/jira/` and `https://jira.example.com/jira` both give the
key `jira.example.com/jira`.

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

Changing `JIRA_URL` to an address with a different key, such as a new domain or an internal address
of the same site, creates a new set of items, and the old ones stay in the Catalog. Two sites
reached through the same address get the same key and their items collide: reach each site
through a distinct address.

## Internal Mappings

`ibdm` ships these internal mappings for Jira (`ibdm mappings list jira`), each writing the Item
Type Definition of the same name in the `jira.mia-platform.eu` group:

- `projects` — maps each project to an item of `projects.jira.mia-platform.eu`, titled with the
  project name.
- `components` — maps each component to an item of `components.jira.mia-platform.eu`, titled with
  the component name.
- `issues` — maps each work item to an item of `issues.jira.mia-platform.eu`, titled
  `<key> (<issue type>)`.
- `qualitysignals` — maps the quality signals of each project to an item of
  `qualitysignals.jira.mia-platform.eu`, titled `<project key> quality signals`.
- `securitysignals` — maps the security signals of each project to an item of
  `securitysignals.jira.mia-platform.eu`, titled `<project key> security signals`.
- `worklogtotals` — maps the hours of each project and month to an item of
  `worklogtotals.jira.mia-platform.eu`, titled `<project key> hours <month>`.

Every item but a project _is part of_ its project, through a `part-of.mia-platform.eu`
relationship. The internal mappings relate Jira items only to Jira items.

The `spec` of every item holds `site` and the values of its data type as described in
[Supported Data Types](#supported-data-types); the items other than projects also hold `project`.

For local development and debugging, add the `--local-output` flag to send results to stdout:

```sh
ibdm sync jira --include-internal-mappings=all --local-output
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

Pass it with `--mapping-file`, next to the internal mappings:

```sh
ibdm sync jira --include-internal-mappings=all --mapping-file ./jira-breakdowns.yaml
```

`groupBy: epic` needs the Epic Link field: a site without one, or with more than one, makes the
mapping invalid. With `scope: component`, add `.component.id` to the identifier.

## Restricted Data

The Catalog restricts read access per item type, so information that only some people may see,
such as the hours, or the security signals where they are sensitive, is written to a separate
tenant with restricted access, by a second `ibdm` instance:

- the main instance runs with `JIRA_HOURS_ENABLED=false` and leaves out the restricted mappings,
  for example with `--include-internal-mappings=all --exclude-internal-mappings=worklogtotals`;
- the second instance writes to the restricted tenant, enables the hours and selects only the
  mappings it needs plus `projects`, so that the `part-of` relationships resolve in that tenant:
  `--include-internal-mappings=projects,worklogtotals`;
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

- **Without hours**, a project costs about 30 requests: the project, its components, 10 pages of
  work items, and a few searches for the signals, since counts read no work item. 100 projects
  cost about 3,000 requests.
- **With hours**, the same project costs about 330 requests, nine tenths of them for the hours:
  two searches per open month and per category, and one worklog read for each of the 150 work
  items. 100 projects cost about 33,000 requests, about 30 minutes at 4 requests in flight.

On Jira Data Center a worklog read returns the whole worklog history of the work item, with no
date filter and no paging. The source reads it once per project, for every open month and
category, but a long-lived work item that collects time for years, such as a catch-all for
meetings or training, makes a large response on every sync.

So a daily sync fits most sites, while an hourly sync with hours enabled usually does not. Raise
`JIRA_MAX_CONCURRENCY` only as far as the rate limiting of the site allows, and keep the hours on
a separate, less frequent schedule when they are the bulk of the requests.

## Limitations

- **A sync never deletes.** Items of deleted projects, components and work items stay in the
  Catalog; `run` deletes projects and work items as their events arrive.
- **No deprecation.** The source writes the state of a project, `live` or `archived`, and never
  deprecates an item.
- **Components and time-dependent metrics need a sync.** Jira sends no component events, and the
  age of a work item changes without one.
- **No webhook retries.** Jira Data Center does not retry a failed delivery: a change missed while
  `ibdm` is down waits for the next sync, and a missed delete is never applied.
- **The combined-modes race** described in [Using Both Modes](#using-both-modes).
- **Rejections are not in the exit code.** A template error or an item the Catalog rejects is
  logged, but does not change the exit code of the sync.
- **Hours can come out low without an error.** A worklog the account cannot see is left out; and
  a work item neither updated in the month nor found by its worklog date can be missed.
- **Frozen months ignore late corrections.** A worklog added to or changed in a frozen month does
  not change its item.
- **Identity follows `JIRA_URL`**, as described in
  [Items Are Identified by the Site URL](#items-are-identified-by-the-site-url).

[Jira Data Center]: https://www.atlassian.com/enterprise/data-center/jira
[Jira REST API version 2]: https://docs.atlassian.com/software/jira/docs/api/REST/latest/
