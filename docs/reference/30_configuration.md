# Configuration Document

`ibdm run` and `ibdm sync` are configured by one JSON document. It selects the integration and
configures it, selects the mappings, and configures the destination, the HTTP server of run mode
and the log level.

- `ibdm` reads it from `/etc/ibdm/config.json`, the path a container mounts it at, or from the path
  given with `--config`. `--config -` reads it from the standard input.
- The document is at most 1 MiB.
- The same document can drive both modes: the mode is the command, `run` or `sync`, not a field of
  the document.

This page describes version `1` of the document. Print its JSON Schema with
[`ibdm config schema`](#ibdm-config-schema) and check a document with
[`ibdm config validate`](#ibdm-config-validate).

## Example

A GitHub integration that sends its items to the Mia-Platform Catalog. The secrets are read from
environment variables and from files mounted next to the document:

```json
{
  "version": 1,
  "source": {
    "type": "github",
    "connection": {
      "authMethod": "pat",
      "parameters": {
        "base-url": "https://github.com"
      },
      "secrets": {
        "token": { "type": "env", "key": "GITHUB_TOKEN" }
      }
    },
    "organization": "my-org",
    "webhook": {
      "secret": { "type": "file", "path": "/var/run/secrets/ibdm/github-webhook-secret" }
    }
  },
  "mappings": {
    "include": ["all"]
  },
  "destination": {
    "type": "catalog",
    "endpoint": "https://catalog.example.com/api/publish",
    "auth": {
      "method": "privateKeyJwt",
      "clientId": "my-connector",
      "privateKey": { "type": "file", "path": "/var/run/secrets/ibdm/private-key.pem" },
      "issuer": "https://auth.example.com/realms/my-org"
    }
  },
  "server": {
    "port": 8080
  },
  "log": {
    "level": "info"
  }
}
```

## How `ibdm` Checks the Document

Before it reads the source or writes to the destination, `ibdm` checks the document in this order,
and stops at the first step that fails:

1. The size and the JSON syntax.
1. The JSON Schema: types, required fields, allowed values, and the fields each method allows.
1. The fields: every block is decoded over its defaults, and an unknown field is an error.
1. The mode: an integration that does not support the mode of the command is an error, such as
   `jenkins does not support run: it supports sync only`.
1. The secrets: every secret written as a reference is read. See [Secrets](#secrets).
1. The rules of the destination and of the integration that the schema cannot express, such as a
   positive timeout, or a URL without user information. Some of them belong to one mode only, see
   [Modes](#modes).

Every problem found by a step is reported, on one line, with the JSON Pointer of the field it is
about. Errors never quote a value of the document:

```text
invalid configuration: /destination/endpoint: required; /source/colour: unknown field; /source/pageSize: must be at most 100
```

## Top Level

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `$schema` | string | no | The schema of the document, for editors. `ibdm` ignores it. |
| `version` | integer | yes | The version of the document format: always `1`. |
| `source` | object | yes | The integration `ibdm` reads from, selected by `source.type`, and its settings. See [`source`](#source). |
| `mappings` | object | no | The mappings applied to the data of the source. See [`mappings`](#mappings). |
| `destination` | object | yes | Where the items are written. See [`destination`](#destination). |
| `server` | object | no | The HTTP server of run mode. See [`server`](#server). |
| `log` | object | no | The logging. See [`log`](#log). |

## `log`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `level` | string | `info` | The lowest level of the messages written: `trace`, `debug`, `info`, `warn` or `error`. |

The level applies once the document is loaded: the messages written while it is loaded, and those
of `ibdm mappings`, use the `info` level.

## `server`

The HTTP server receives the webhooks and answers the health checks. It is used by `ibdm run` only:
`ibdm sync` starts no server and ignores the block.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `host` | string | `0.0.0.0` | The address the server listens on. |
| `port` | integer | `3000` | The TCP port the server listens on, from 1 to 65535. |
| `maxBodySize` | integer | `4194304` | The largest request body accepted, in bytes; a larger body is answered with status `413`. |
| `disableStartupMessage` | boolean | `true` | Log the addresses the server listens on at `debug` level instead of `info` level. |

## `destination`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `type` | string | yes | `catalog` sends the items to the Mia-Platform Catalog; `stdout` writes them to the standard output. |

### `catalog`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `endpoint` | URL | yes | The publish URL of the Catalog API, without the client id. With `clientCredentials` and `privateKeyJwt`, `ibdm` posts the items to it with `auth.clientId` appended as one escaped path segment, and an `endpoint` whose last path segment is already the client id is an error; with `none` it posts them to `endpoint` as written. |
| `aclContext` | object | no | Selects the tenant the Catalog publishes the items to, when the account of the connector can publish to several: see below. Without it, `ibdm` sends no selector. |
| `auth` | object | no | How `ibdm` authenticates to the Catalog. Without it, `ibdm` sends no credentials. |

`aclContext` has at least one of these fields, and no other. It narrows the tenants the account can
publish to and never adds one; the values are matched exactly, case included, and the Catalog
answers `403` when they name no tenant the account can publish to. It works with every
`auth.method`. `ibdm` sends it with every item in the `x-mia-acl-context` header, as the base64url
encoding without padding of the JSON object of the fields set.

| Field | Type | Description |
| --- | --- | --- |
| `organization` | non-empty string | The name of the organization. Alone, it selects the tenants of that organization, which is useful only when that leaves one. |
| `tenant` | non-empty string | The identifier of the tenant, a lowercase UUID; or, when `organization` is set too, the name of the tenant. |

`auth.method` decides which other fields of `auth` are used. A field the method does not use is an
error: `none` takes no other field.

| Field | Type | Default | Used by | Description |
| --- | --- | --- | --- | --- |
| `method` | string | `none` | every method | `none` sends no credentials; `clientCredentials` uses the OAuth2 client credentials flow; `privateKeyJwt` authenticates the client with a JWT signed by its private key. |
| `clientId` | string | | `clientCredentials`, `privateKeyJwt` (required by both) | The OAuth2 client identifier, appended to `endpoint` as one path segment. It must not be `.` or `..`. |
| `clientSecret` | secret | | `clientCredentials` (required) | The OAuth2 client secret. |
| `tokenEndpoint` | URL | | `clientCredentials`, `privateKeyJwt` | The token endpoint. For `clientCredentials` it defaults to the `/oauth/token` path on the host of `endpoint`; for `privateKeyJwt` it skips the OIDC discovery. |
| `privateKey` | secret | | `privateKeyJwt` (required) | The PEM private key that signs the client assertion, usually a file reference. |
| `keyId` | string | derived from the key | `privateKeyJwt` | The key ID (`kid`) of the private key. |
| `issuer` | URL | | `privateKeyJwt` | The OIDC issuer, used to discover the token endpoint and as the expected issuer. |
| `issuerMetadata` | URL | | `privateKeyJwt` | The URL of the OIDC discovery document, fetched instead of the one derived from `issuer`. |
| `scope` | string | | `privateKeyJwt` | The scope requested with the token. |
| `discoveryPath` | string | `.well-known/openid-configuration` | `privateKeyJwt` | The path of the OIDC discovery document under `issuer`. It must not contain `.` or `..` segments. |

`privateKeyJwt` needs one of `issuer`, `issuerMetadata` or `tokenEndpoint`.

A destination using the client credentials flow, which posts the items to
`https://catalog.example.com/api/publish/my-connector`:

```json
{
  "type": "catalog",
  "endpoint": "https://catalog.example.com/api/publish",
  "auth": {
    "method": "clientCredentials",
    "clientId": "my-connector",
    "clientSecret": { "type": "env", "key": "CATALOG_CLIENT_SECRET" }
  }
}
```

### `stdout`

`{"type": "stdout"}` takes no other field, `aclContext` included. It writes a summary of every item to the standard output
instead of sending it, to try mappings out: see [How to Configure a Destination](../how-to/020_destinations.md).

To run a document written for the Catalog against the standard output, replace its destination on
the fly:

```sh
jq '.destination = {"type": "stdout"}' ./config.json | ibdm sync --config -
```

## `mappings`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `files` | array of absolute paths | | External mapping files, or directories of mapping files (their subdirectories are not read). They are always loaded in full. |
| `include` | array of strings | absent | The internal mappings to use, by name, or `["all"]` for every one of the integration. |
| `exclude` | array of strings | absent | Internal mappings removed from the ones `include` selects, by name. |
| `allowSharedItemTypes` | boolean | `false` | Start even when several mappings write the same item type, whose items may overwrite each other. |

What is used depends on which fields are present:

| `mappings` | Mappings used |
| --- | --- |
| absent, or no `include` | no internal mapping; the external mappings of `files`, if any |
| `"include": ["all"]` | every internal mapping of the integration |
| `"include": ["projects", "services"]` | `projects` and `services` |
| `"include": ["all"], "exclude": ["revisions"]` | every internal mapping except `revisions` |
| `"exclude": ["revisions"]` without `include` | no internal mapping, and a warning: excluding alone selects nothing |

`files`, `include` and `exclude` are added together: the external mappings are never narrowed by
`include` or `exclude`. With no mapping selected at all, the command logs
`<integration>: no mappings selected, nothing to do` and exits without starting anything.

These are errors:

- an empty `include` or `exclude` list, an empty name, or a name listed twice;
- `"all"` together with other names in `include`, and `"all"` in `exclude`;
- a name that is not an internal mapping of the integration: the error lists the valid names;
- under `ibdm sync`, a mapping named in `include` that a sync cannot produce (`syncable: false`).

List the internal mappings with `ibdm mappings list <integration>`, and see
[Internal and External Mappings](../how-to/015_internal-and-external-mappings.md) for how they
depend on each other.

## `source`

`source.type` selects the integration. The other fields of `source` are the settings of that
integration, described in its how-to page.

| `type` | Modes | Connection slots | Authentication methods | Settings |
| --- | --- | --- | --- | --- |
| `azure` | `sync`, `run` | `connections.credentials` (optional), `connections.eventHub` (run), `connections.checkpointStore` (run) | credentials: `default`, `client-secret`, `client-certificate`, `workload-identity`, `managed-identity`; event hub and checkpoint store: `connection-string`, `azure-identity` | [Microsoft Azure](../how-to/030_azure-source.md) |
| `azure-devops` | `sync`, `run` | `connection` | `pat` | [Microsoft Azure DevOps](../how-to/060_azuredevops-source.md) |
| `bitbucket` | `sync`, `run` | `connection` | `access-token`, `api-token` | [Bitbucket](../how-to/110_bitbucket-source.md) |
| `console` | `sync`, `run` | `connection` | `client-credentials`, `none` | [Mia-Platform Console](../how-to/050_console-source.md) |
| `gcp` | `sync`, `run` | `connection` (optional) | `default`, `service-account-key`, `external-account`, `impersonation` | [Google Cloud Platform](../how-to/040_gcp-source.md) |
| `github` | `sync`, `run` | `connection` | `pat` | [GitHub](../how-to/100_github-source.md) |
| `gitlab` | `sync`, `run` | `connection` | `pat` | [GitLab](../how-to/070_gitlab-source.md) |
| `jenkins` | `sync` | `connection` | `api-token` | [Jenkins](../how-to/140_jenkins-source.md) |
| `jira` | `sync`, `run` | `connection` | `api-token`, `scoped-token` | [Jira Cloud](../how-to/150_jira-source.md) |
| `k8s` | `sync`, `run` | `connection` | `service-account-token`, `kubeconfig`, `in-cluster` | [Kubernetes](../how-to/130_k8s-source.md) |
| `nexus` | `sync`, `run` | `connection` | `user-token` | [Sonatype Nexus Repository Manager](../how-to/090_nexus-source.md) |
| `sonarqube` | `sync`, `run` | `connection` | `token` | [SonarQube](../how-to/120_sonarqube-source.md) |
| `sysdig` | `sync`, `run` | `connection` | `api-token` | [Sysdig Secure](../how-to/080_sysdig-source.md) |

An optional slot that is absent uses its `default` method: the default credential chain of the
Azure SDK for `azure`, Application Default Credentials for `gcp`.

### Connections

A source splits its settings in two:

- **The connection** says where the system is and who `ibdm` reads it as. It has the shape of a
  connection of a connection registry, so a connection stored there can be copied in as it is.
- **The connector settings**, next to the connection, say what to read and how: an organization,
  a timeout, a page size, the webhook.

```json
{
  "type": "gitlab",
  "connection": {
    "authMethod": "pat",
    "parameters": {
      "base-url": "https://gitlab.example.com"
    },
    "secrets": {
      "token": { "type": "file", "path": "/var/run/secrets/ibdm/gitlab-token" }
    }
  },
  "webhook": {
    "path": "/gitlab/webhook",
    "token": { "type": "env", "key": "GITLAB_WEBHOOK_TOKEN" }
  }
}
```

| Field of a connection | Type | Description |
| --- | --- | --- |
| `authMethod` | string | The authentication method. It decides which `parameters` and `secrets` are allowed and which are required. |
| `parameters` | object | The settings of the connection that are not secret, such as URLs and user names. |
| `secrets` | object | The credentials of the connection. Every value is a [secret](#secrets). |
| `id`, `name`, `title`, `description`, `template` | string | The description of the connection in a registry. Accepted and ignored. |

The names inside a connection are in kebab case (`base-url`, `client-id`), the names of the
connector settings in camel case (`httpTimeout`, `pageSize`). A parameter or a secret of another
method is an error, reported as `not allowed`.

### Modes

Some settings are needed by one mode only, such as the webhook secret of `run` or the sync parent of
`gcp`. Each how-to page says which.

- `ibdm run` and `ibdm sync` fail on a setting their mode needs.
- `ibdm config validate --mode run` or `--mode sync` fails on them too.
- `ibdm config validate` without `--mode` reports them as warnings naming the mode, and succeeds.

## Secrets

A secret is written in one of three forms:

| Form | Example | Value |
| --- | --- | --- |
| String | `"value"` | The string itself. In run mode, `ibdm` logs a warning naming the field. |
| Environment variable | `{"type": "env", "key": "GITHUB_TOKEN"}` | The value of the variable. The variable must be set when the document is loaded; it may be set to the empty string. |
| File | `{"type": "file", "path": "/var/run/secrets/ibdm/github-token"}` | The content of the file, without one trailing newline. |

Prefer references to strings: a document holding no secret can be kept with the deployment, and a
reference can point at a file that a secret store or an orchestrator mounts and rotates.

| Field of a reference | Forms | Description |
| --- | --- | --- |
| `type` | both | `env` or `file`. |
| `key` | both | `env`: the name of the variable. `file`: optional, a key to read from the file instead of its whole content. In a file with the `.json` extension it is a path such as `database.credentials.[0].password`; any other file is read as INI and the key is looked up in its default section. The value found must be a string. |
| `path` | `file` | The absolute path of the file. |
| `encoding` | both | Optional, `base64`: the value read is decoded, after the key, if any, is extracted. |

Files are read with these rules:

- the path must be absolute;
- the file must be a regular file of at most 1 MiB;
- when the whole file is read, one trailing newline, `\n` or `\r\n`, is removed, so a file written
  by `echo` or by an editor gives the same value as the variable.

Secrets are read once, when the document is loaded; `ibdm config validate --schema-only` does not
read them. A secret that cannot be read is reported with the path of its field and the kind of
failure, never with its value, the variable or the file:

```text
invalid configuration: /source/connection/secrets/token: variable not set
```

The kinds are `file not found`, `permission denied`, `not a regular file`, `file too large`,
`variable not set`, `key not found`, `cannot decode` and `unreadable`.

## Values

### Durations

A duration is a string in Go syntax: a sequence of numbers, each with a unit among `ns`, `us`
(or `µs`), `ms`, `s`, `m` and `h`, such as `"30s"`, `"1m30s"` or `"250ms"`. A timeout must be
positive: `"0s"` is an error.

### Absolute Paths

Paths in the document are absolute: they start with `/`, or with a drive letter such as `C:\` on
Windows. This holds for `mappings.files`, for the `path` of a file secret, and for the parameters
that name a file, such as `config-file` of `gcp` and `token-file` of `azure`. A relative path is an
error, so a document means the same whatever the working directory.

### URLs

A URL is absolute, with the `http` or `https` scheme. Every integration but `azure` and `gcp`, whose
connections hold no URL, also rejects user information, a query or a fragment in the URLs of its
connection. Several integrations reject a URL that goes below the root of the API they append their
request paths to, such as a GitHub `base-url` ending in `/api/v3`: each how-to page gives the URL
expected.

### Unknown Fields

Every object of the document is closed: a field the schema does not describe is an error, reported
as `unknown field`, also inside a secret reference. A misspelled optional field is therefore
reported instead of being silently ignored. The only fields accepted and ignored are `$schema` at
the top level and the descriptive fields of a connection (`id`, `name`, `title`, `description`,
`template`).

## Commands

### `ibdm run` and `ibdm sync`

| Flag | Default | Description |
| --- | --- | --- |
| `--config` | `/etc/ibdm/config.json` | The path of the document, or `-` to read it from the standard input. |

They take no other flag and no argument: the integration is `source.type`. Without `--config` and
with no file at the default path, they fail with:

```text
no configuration document at /etc/ibdm/config.json; pass --config <file>; ibdm reads a JSON document since v0.21.0, see <link to the upgrade page>
```

### `ibdm config schema`

Prints the JSON Schema (draft 2020-12) of the document, with the schema of every integration in
it. It takes no flag.

```sh
ibdm config schema > ibdm.schema.json
```

Point an editor at the file to complete and check a document while writing it, for example with
`"$schema": "./ibdm.schema.json"` in editors that read that field.

### `ibdm config validate`

Checks a document as `run` and `sync` do before they start, without reading the source or writing
to the destination.

| Flag | Default | Description |
| --- | --- | --- |
| `--config` | `/etc/ibdm/config.json` | The path of the document, or `-` to read it from the standard input. |
| `--mode` | none | `sync` or `run`: the rules of that mode are errors, and an integration that does not support the mode is an error. Without it, the rules of each mode the integration supports are reported as warnings. |
| `--schema-only` | `false` | Check the JSON Schema and the fields only: the secrets are not read and the rules of the integration are not checked. Use it where the variables and files the secrets reference are not available, such as a CI job. |

It writes the warnings and `the configuration document is valid` to the standard output, and the
errors to the standard error. It exits with:

| Exit code | When |
| --- | --- |
| `0` | The document is valid, with or without warnings. |
| `1` | The document is invalid, cannot be read, or a flag is invalid. |

A GitHub document without a webhook secret is valid for sync, but not for run:

```console
$ ibdm config validate --config ./github.json
warning (run): missing setting: /source/webhook/secret: required in run mode
the configuration document is valid
$ ibdm config validate --config ./github.json --mode run
invalid configuration: missing setting: /source/webhook/secret: required in run mode
```

For an integration that supports one mode only, the output says so:

```console
$ ibdm config validate --config ./jenkins.json
jenkins: supports sync only
the configuration document is valid
```
