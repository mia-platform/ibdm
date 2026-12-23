# Mia-Care P4SaMD Integration

The P4SaMD Integration of `ibdm` connects to a Mia-Care P4SaMD installation through its REST API. It
brings the products, their requirements, risks, tests, software items, vulnerabilities, SBOMs and
documents into the Catalog, with the trace links between them.
It supports two modes:

- **Sync** — pull-based: reads the active version of every product and exits.
- **Run (Webhook)** — push-based: starts an HTTP server that receives the P4SaMD events, reads again
  what changed and updates the Catalog.

Use both: a [regular sync](#what-the-webhook-does-not-see) covers what the events do not report.

## Commands

The commands below use every internal mapping shipped for the integration. To choose which of them
run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

### Sync

```sh
ibdm sync p4samd --include-internal-mappings=all
```

Performs a one-off synchronisation: reads the active version of every product and exits.

### Run (Webhook Listener)

```sh
ibdm run p4samd --include-internal-mappings=all
```

Starts a long-running HTTP server that listens for the P4SaMD events. At start it checks the
credentials of the service account, and stops with an error when they do not work: P4SaMD does not
send again an event that was accepted.

Run one instance. The changes of a product are written in the order they are read, which two
instances cannot guarantee.

## Internal Mappings and Their Dependencies

`ibdm mappings list p4samd` prints the internal mappings of this integration. Select them with
`--include-internal-mappings`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Writes | Its relationships point at |
| --- | --- | --- |
| `control-measures` | one item per control measure | `risks` |
| `documents` | one item per generated document and per design file | `products`, `software-items` |
| `products` | one item per product | — |
| `requirement-parent-relationships` | one relationship per requirement with a parent requirement | `requirements` |
| `requirements` | one item per requirement | `products` |
| `risks` | one item per risk | `products` |
| `sboms` | one item per software item and Git reference with a completed SBOM | `software-items` |
| `software-items` | one item per software item, SOUPs included | `products`, `software-items` |
| `test-cases` | one item per test case in [scope](#test-scope) | `products` |
| `trace-relationships` | one relationship per trace link | every item with trace links |
| `vulnerability-findings` | one item per finding of the [active Git reference](#what-a-sync-reads), in any status | `software-items` |

Select them all. Each mapping works alone, with these limits:

- **Relationships are written anyway.** A mapping writes its relationships even when the mapping of
  their target is not selected: with `requirements` alone, the relationships point at products that
  the sync does not write.
- **Deletions go through the items.** The Catalog deletes the relationships of an item together with
  the item. With a mapping of relationships alone, those of an item deleted in P4SaMD can stay.
- **Only the needed data are read.** A mapping can need more than its own items: `test-cases` also
  reads the requirements, the risks and the control measures to apply the scope, and
  `trace-relationships` reads everything that a link can point at.

## Requirements

The integration needs a P4SaMD version that provides:

- service accounts, with the OAuth 2.0 client credentials grant on `/oauth/token`;
- the export of the trace links, `/api/v1/projects/{id}/traceability-links/export`. Without it the
  sync writes everything but the trace links, and fails at the end;
- the outbound webhooks, for `ibdm run p4samd`.

The Catalog needs the item types of the `p4samd.mia-care.io` group and the relationship types listed
in [Trace Links](#trace-links).

## Configuration

All configuration is read from environment variables.

### Environment Variables

| Env Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `P4SAMD_URL` | Yes | _(empty)_ | URL of P4SaMD, with scheme and an optional path (e.g. `https://p4samd.example.com`). It must not include user information, a query or a fragment. |
| `P4SAMD_CLIENT_ID` | Yes | _(empty)_ | Client ID of the P4SaMD service account. |
| `P4SAMD_CLIENT_SECRET` | Yes | _(empty)_ | Client secret of the service account. Never logged. |
| `P4SAMD_PUBLIC_URL` | No | `P4SAMD_URL` | URL the users open P4SaMD at, for the links in the Catalog. Set it when `P4SAMD_URL` is an internal address. |
| `P4SAMD_PROJECT_IDS` | No | _(empty)_ | Comma-separated ids of the products to sync. Empty means every active product the service account can read. An archived product is synced only when it is listed here. |
| `P4SAMD_TEST_SCOPE` | No | `linked` | Which test cases to sync: `linked`, `all` or `none`. See [Test Scope](#test-scope). |
| `P4SAMD_HTTP_TIMEOUT` | No | `30s` | Timeout for HTTP requests, parsed as a Go `time.Duration`. Must be positive. |
| `P4SAMD_MAX_CONCURRENCY` | No | `4` | How many requests can be in flight at the same time. Must be positive. |
| `P4SAMD_WEBHOOK_SECRET` | **Webhook** | _(empty)_ | Signing secret of the webhook subscription, as P4SaMD shows it: it starts with `whsec_`. Never logged. |
| `P4SAMD_WEBHOOK_PATH` | No | `/p4samd/webhook` | HTTP path on which IBDM listens for the events. |
| `P4SAMD_WEBHOOK_DEBOUNCE` | No | `2s` | How long to wait for more events of a product before reading what changed, parsed as a Go `time.Duration`. `0s` does not wait. |

### Test Scope

A product can have thousands of unit tests that trace to nothing but the software item they belong
to. `P4SAMD_TEST_SCOPE` chooses which test cases reach the Catalog:

- `linked`: those with a trace link to a synced requirement, risk or control measure;
- `all`: every test case;
- `none`: no test case, and no trace link of a test case.

With `linked`, a software item verified only by its unit tests has no test in the Catalog. This does
not mean that it is untested: use `all` to see those tests.

## Authentication

The integration requests a token with the client credentials of a P4SaMD service account, and renews
it when it expires. The service account needs read access to every product to sync, and nothing else.

The credentials and the token are only sent to `P4SAMD_URL`: redirects are refused.

The events are signed as described by [Standard Webhooks](https://www.standardwebhooks.com). A
delivery without a valid signature, or whose timestamp is more than five minutes off, is refused with
the status `500`, which P4SaMD sends again for: a wrong secret corrected in time loses nothing.
During the rotation of the secret P4SaMD signs with both, so set the new one before the old one
expires.

## Regulated Content

The Catalog is not a controlled record: the source of truth stays in P4SaMD, and every item links to
its page there. For this reason the integration never forwards:

- the free text of the regulated content, such as the descriptions, the acceptance criteria, the
  hazards, the harms, the intended use, the test steps, the failure messages and the rationales;
- the names and the ids of the people, such as assignees and authors;
- the content of the documents, of the design files and of the SBOMs;
- the user information, the query and the fragment in the URL of a Git repository, which can hold a
  token.

The titles of the requirements, risks, test cases and software items are forwarded, like the names of
the documents. The titles of the items in the Catalog use the ids shown in P4SaMD, such as
`REQ-0001`, when there is one.

## What a Sync Reads

- **One version per product.** The items are those of the active version. When the active version
  changes, the next sync writes the items of the new one, and those of the old one stay in the
  Catalog. A product without an active version is written alone, with a warning.
- **Every software item.** The software items and their design files belong to the product, not to a
  version: every sync reads them all.
- **No deletion.** A sync deletes nothing: what is deleted in P4SaMD while the
  [webhook](#webhook-events) does not run stays in the Catalog. So does a product that is archived
  meanwhile, with the last status it had.
- **Findings.** For every software item, the findings of its active Git reference and those reported
  by hand. The findings of the other Git references are not synced, nor are their trace links.
- **SBOMs.** For every software item that is not a SOUP, the latest completed SBOM of each Git
  reference.
- **Failures.** What cannot be read is logged and the rest is written; the sync then exits with an
  error. A relationship is written only when both its ends were read, so a failure never leaves a
  relationship that points at nothing. What is deleted while the sync runs is skipped.
- **Rate limits.** The answers 429, 502, 503 and 504 are retried up to four times, waiting as long as
  the `Retry-After` header asks, up to one minute. A request that P4SaMD asks to delay
  longer is not retried and counts as a failure.

## Webhook Setup

In P4SaMD, create a webhook subscription with the public address of IBDM followed by
`P4SAMD_WEBHOOK_PATH`, and copy its signing secret into `P4SAMD_WEBHOOK_SECRET`. Then use the test of
the subscription: IBDM logs `P4SaMD tested the webhook`.

- **Events.** Subscribe to every event, or at least to those of the [table below](#webhook-events)
  for the selected mappings. Always include `project.bulk_changed`: P4SaMD sends it alone, without
  the events of the single items, after an operation on many of them.
- **Products.** Subscribe to the products the service account can read. The events of the others, and
  of those not in `P4SAMD_PROJECT_IDS`, are accepted and ignored.
- **Address.** P4SaMD only calls public HTTPS addresses. For an internal one, its administrator has
  to allow the network with `WEBHOOKS_ALLOWED_PRIVATE_CIDRS`, and with `WEBHOOKS_ALLOW_HTTP` when
  there is no TLS.
- **Proxies.** P4SaMD sends a delivery again after a timeout, a refused connection or the statuses
  `408`, `429` and `5xx`; it gives up on any other failure. What stands in front of IBDM must answer
  `502` or `503` while IBDM restarts, never `404`, and must not redirect or ask for a login.

## Webhook Events

An event only tells what changed. IBDM accepts it at once, waits `P4SAMD_WEBHOOK_DEBOUNCE` for the
others of the same product, then reads the items again, so the order of the events makes no
difference.

| Event | Effect |
| --- | --- |
| `requirement`, `risk`, `control_measure`, `test`, `software_item`, `vulnerability_finding` `created`, `updated` | The item is read and written, or deleted when a sync would not read it any more, such as a finding of another Git reference. For a requirement, so is the relationship with its parent; for a software item, so are its `related_to` links with the findings. |
| `document`, `design_file` `created`, `updated` | As above. With a design file, so is its software item, which counts them. |
| `sbom.created` | The SBOM is read and written, when it is the latest completed one of its Git reference. |
| `deleted`, on any item | The item is deleted. With a risk, so are its control measures and, with the `linked` test scope, the test cases that only traced to them. |
| `traceability_link` `linked`, `unlinked` | The relationship is written, or deleted when no link states it any more. With the `linked` test scope, the test case at one end enters or leaves the Catalog. |
| `project.created`, `project.updated` | The product is written. P4SaMD sends `project.updated` for an archived product too. |
| `project.bulk_changed` | Every item of the types that changed is read and written again. |
| `version` events | The product is written, with the status of its active version. When the active version or its name changed, and at the first of these events after a start, every item is read and written again. |
| `change_request` events | None. |

- **Other versions.** The events on the items of a version that is not the active one are ignored,
  except the deletions.
- **Failures.** What cannot be read is logged and left to the next sync; nothing is deleted because
  of a failed read. When it was a deletion that needed the read, see
  [what is not deleted](#what-the-webhook-does-not-see).
- **Large operations.** Reading many items again can take minutes. The events that arrive meanwhile
  are handled at once, and what they write is not overwritten.
- **Stopping.** At a stop, the changes already accepted are written without waiting, while the
  reading after a `project.bulk_changed` is dropped, with a warning. See
  [Stopping `ibdm`](../explanation/30_stopping-ibdm.md).

### What the Webhook Does Not See

Run `ibdm sync p4samd` regularly, for example every night. P4SaMD changes some data without an event:

- the results of the tests executed by hand, and the links added to a test execution;
- the status of the test cases, when a test report is approved or its approval is withdrawn;
- the quality score of the requirements, which is computed after they are saved;
- the date a finding was last detected, when a new check finds it again.

The sync also covers:

- the creations and the updates that P4SaMD could not deliver in about two days;
- the findings already known of a Git reference that becomes the active one, with their links;
- the count of the design files of a software item after one is deleted, and the name of a software
  item in the title of its SBOMs;
- the links of the requirements moved by an operation on many items.

A sync deletes nothing, so these have to be removed by hand:

- what was deleted by an event that P4SaMD could not deliver. Send it again from the deliveries of the
  subscription instead, when it is still there;
- the control measures of a deleted risk, and the relationship of a deleted link, when P4SaMD could
  not be read: the error is logged;
- the findings of a Git reference that is no longer the active one;
- the findings, SBOMs and design files of a deleted software item;
- an SBOM that is no longer the latest one of its Git reference.

## Trace Links

The sections of the requirement tree are not synced, so a requirement under a section has no parent.
The relationship between a requirement and its parent requirement is of type `satisfaction`.

Every other link of P4SaMD becomes a relationship of the matching type. The inverse form of a link,
such as `verified_by`, is written in the direct direction, so a link stored from both ends is one
relationship.

| P4SaMD link | Relationship type | Example |
| --- | --- | --- |
| `satisfies` | `satisfaction.mia-platform.eu` | requirement → requirement |
| `verifies` | `verification.mia-platform.eu` | test case → requirement |
| `implements` | `implementation.mia-platform.eu` | software item → requirement |
| `specifies` | `specification.mia-platform.eu` | requirement → control measure |
| `mitigates` | `mitigation.mia-platform.eu` | control measure → risk |
| `causes` | `cause.mia-platform.eu` | finding → risk |
| `related_to` | `association.mia-platform.eu` | requirement → risk |
| `related_to`, between a finding and a SOUP | `affect.mia-platform.eu` | finding → software item |

A finding always has an `affect` relationship to the software item it was found in. A `related_to`
link between the two is written as an `association`, even when the software item is a SOUP.

The links to change requests are skipped. A link of any other type is skipped with a warning.

## Supported Data Types

| Type | Sync | Webhook |
| --- | --- | --- |
| `product` | ✅ | ✅ |
| `softwareItem` | ✅ | ✅ |
| `requirement` | ✅ | ✅ |
| `risk` | ✅ | ✅ |
| `controlMeasure` | ✅ | ✅ |
| `testCase` | ✅ | ✅ |
| `vulnerabilityFinding` | ✅ | ✅ |
| `sbom` | ✅ | ✅ |
| `document` | ✅ | ✅ |
| `requirementParent` | ✅ | ✅ |
| `traceLink` | ✅ | ✅ |

Every data type but the last two carries `url`, the page of the item in P4SaMD, and the item itself
under a key of its own. All of them but `product` also carry:

- `product`: `id` and `name`, the display name of the product;
- `version`: `id`, `name` of the active version of the product, for the software items too: their own
  version is `softwareItem.versionId`;
- `container`: `kind` and `id` of the item it is part of, or `null` when it was not read.

A deletion only carries the ids: `{"risk": {"id": "…"}}` for a risk. Build the identifier of an item,
and of a relationship declared in `extra` with `deletePolicy: "cascade"`, out of the ids alone.

The value of a field that P4SaMD leaves empty is `null`; an empty list is `[]`.

### `product`

One entry per product, with its active version.

- `product`: `id`, `name`, `displayName`, `type`, `status`, `classification`, `targetMarketRegion`,
  `regulatoryFrameworks`, `complianceStatus`, `activeVersion` (`id`, `name`, `type`, `status`, or
  `null`), `createdAt`, `updatedAt`.

### `softwareItem`

One entry per software item, at any depth. `itemType` is `soup` for a SOUP. `completeness` holds
`missingFields` and `invalidFields`, the names of the fields to fill in or to fix, or is `null`.

- `softwareItem`: `id`, `parentId`, `name`, `itemType`, `safetyClass`, `securityClassification`,
  `version`, `manufacturer`, `license`, `tags`, `status`, `versionId`, `designFileCount`,
  `gitRepositoryUrl`, `completeness`, `createdAt`, `updatedAt`.

### `requirement`

One entry per requirement. `releaseVersions` holds the names of the releases.

- `requirement`: `id`, `displayId`, `externalKey`, `itemType`, `reqType`, `reqLevel`, `title`,
  `priority`, `status`, `qualityScore`, `labels`, `parentId`, `releaseVersions`, `createdAt`,
  `updatedAt`.

### `risk`

One entry per risk. `releaseVersions` holds the names of the releases.

- `risk`: `id`, `displayId`, `title`, `harmCategory`, `initialSeverity`, `initialProbability`,
  `initialRiskLevel`, `residualSeverity`, `residualProbability`, `residualRiskLevel`, `status`,
  `releaseVersions`, `createdAt`, `updatedAt`.

### `controlMeasure`

One entry per control measure of a synced risk. P4SaMD gives it neither a title nor an id to show.

- `controlMeasure`: `id`, `riskId`, `type`, `status`, `verified`, `createdAt`, `updatedAt`.
- `risk`: `id`, `displayId`.

### `testCase`

One entry per test case in scope. `latestResult` holds the `result` of the latest run, or is `null`.

- `testCase`: `id`, `testKey`, `externalId`, `title`, `testLevel`, `testType`, `executionMode`,
  `status`, `regression`, `removed`, `tags`, `latestResult`, `createdAt`, `updatedAt`.

### `vulnerabilityFinding`

One entry per finding. `softwareItemId` is the software item it was found in.

- `finding`: `id`, `softwareItemId`, `gitRef`, `source`, `advisoryId`, `aliases`, `severity`,
  `cvssScore`, `cvssVector`, `componentCoordinate`, `componentName`, `componentVersion`,
  `packageManager`, `depth`, `fixedVersion`, `status`, `firstDetectedAt`, `lastDetectedAt`,
  `resolvedAt`.

### `sbom`

One entry per completed SBOM that is the latest of its Git reference.

- `sbom`: `id`, `softwareItemId`, `sourceType`, `status`, `format`, `gitRef`, `gitCommit`,
  `componentCount`, `completedAt`, `createdAt`.
- `softwareItem`: `id`, `name`.

### `document`

One entry per generated document of the active version (`kind: generated`) and per design file of a
software item (`kind: design-file`). The template is `null` for a design file, and `softwareItemId`
for a generated document.

- `document`: `id`, `kind`, `name`, `format`, `sizeBytes`, `templateName`, `templateRevision`,
  `softwareItemId`, `createdAt`.

### `requirementParent`

- `requirement`: `id`.
- `parent`: `id`.

### `traceLink`

- `linkType`: the P4SaMD type of the link, in its direct form.
- `relationshipType`: the name of the relationship type, without its domain.
- `source`, `target`: `kind`, `id`.
