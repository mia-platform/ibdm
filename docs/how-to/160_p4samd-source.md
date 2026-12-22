# Mia-Care P4SaMD Integration

The P4SaMD Integration of `ibdm` connects to a Mia-Care P4SaMD installation through its REST API. It
brings the products, their requirements, risks, tests, software items, vulnerabilities, SBOMs and
documents into the Catalog, with the trace links between them.
It supports pull-based sync only.

## Commands

The command below uses every internal mapping shipped for the integration. To choose which of them
run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

### Sync

```sh
ibdm sync p4samd --include-internal-mappings=all
```

Performs a one-off synchronisation: reads the active version of every product and exits.

The integration has no event stream: `ibdm run p4samd` is refused as an invalid integration name.

## Internal Mappings and Their Dependencies

`ibdm mappings list p4samd` prints the internal mappings of this integration. Select them with
`--include-internal-mappings`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Its relationships point at |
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
- **Only the needed data are read.** A mapping can need more than its own items: `test-cases` also
  reads the requirements, the risks and the control measures to apply the scope, and
  `trace-relationships` reads everything that a link can point at.

## Requirements

The integration needs a P4SaMD version that provides both:

- service accounts, with the OAuth 2.0 client credentials grant on `/oauth/token`;
- the export of the trace links, `/api/v1/projects/{id}/traceability-links/export`. Without it the
  sync writes everything but the trace links, and fails at the end.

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
- **No deletion.** What is deleted in P4SaMD stays in the Catalog, and so does a product that is
  archived, with the last status it had.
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

| Type | Sync |
| --- | --- |
| `product` | ✅ |
| `softwareItem` | ✅ |
| `requirement` | ✅ |
| `risk` | ✅ |
| `controlMeasure` | ✅ |
| `testCase` | ✅ |
| `vulnerabilityFinding` | ✅ |
| `sbom` | ✅ |
| `document` | ✅ |
| `requirementParent` | ✅ |
| `traceLink` | ✅ |

Every data type but the last two carries `url`, the page of the item in P4SaMD, and the item itself
under a key of its own. All of them but `product` also carry:

- `product`: `id` and `name`, the display name of the product;
- `version`: `id`, `name` of the active version of the product, for the software items too: their own
  version is `softwareItem.versionId`;
- `container`: `kind` and `id` of the item it is part of, or `null` when it was not read.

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
