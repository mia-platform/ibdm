# How to Upgrade to v0.21.0

Since v0.21.0, `ibdm run` and `ibdm sync` read their configuration from one JSON document instead of
environment variables and flags. This page lists what to change to move a setup of an earlier
release to v0.21.0.

It describes v0.21.0 and is not updated for later releases: a later change of the configuration
document gets its own page. The current shape of the document is described in the
[Configuration Document](../reference/30_configuration.md) reference.

## Why the Configuration Changed

- **One description of a run.** The document says which integration runs, with which connection,
  mappings, destination, server and log level. Nothing else changes what a run does: no variable
  set for another tool and no forgotten flag.
- **Checked before it runs.** Every field has a type, a default and a JSON Schema. `ibdm` checks the
  whole document before it reads anything, reports every problem at once with the path of the
  field, and rejects misspelled fields instead of ignoring them.
- **Checked anywhere.** `ibdm config validate` checks a document without running it, in a CI job
  or on a laptop, and `ibdm config schema` gives editors the schema to complete it.
- **Secrets out of the process environment.** A secret is a reference to a file, such as a mounted
  Kubernetes Secret, or to a variable. Files are read when the document is loaded, and secrets never
  appear in logs or errors.
- **Explicit credentials.** Each connection names its authentication method. Azure and Google Cloud
  gain explicit methods, such as a service principal or an impersonated service account, next to
  the default credential chains of their SDKs.

## How to Migrate

1. **Write the document.** Start from the example of the how-to page of your integration, and copy
   each variable you set into the field the [variable table](#variables-and-their-fields) gives.
   Read the [behaviour changes](#behaviour-changes) of your integration: some values that were
   accepted are now errors, and some fields take a different form.
1. **Check it.** Run `ibdm config validate --config ./config.json --mode sync`, or `--mode run`, on a
   machine where the secrets it references are available. Elsewhere, add `--schema-only`: the
   secrets are not read and the rules of the integration are not checked. See
   [`ibdm config validate`](../reference/30_configuration.md#ibdm-config-validate).
1. **Give it to `ibdm`.** Mount the document at `/etc/ibdm/config.json`, the path `ibdm run` and
   `ibdm sync` read by default, or pass its path with `--config`. Remove the integration argument
   and every other flag from the command: `ibdm sync` and `ibdm run` take only `--config`.
1. **Move the secrets.** Write each secret as a reference: `{"type": "file", "path": "…"}` for a
   mounted file, or `{"type": "env", "key": "…"}` for a variable, which can keep the name of the
   variable you set today. A secret written as a plain string works, but `ibdm run` logs a warning
   for it. See [Secrets](../reference/30_configuration.md#secrets).

Without `--config` and with no file at the default path, `ibdm run` and `ibdm sync` stop with:

```text
no configuration document at /etc/ibdm/config.json; pass --config <file>; ibdm reads a JSON document since v0.21.0, see https://github.com/mia-platform/ibdm/blob/main/docs/how-to/005_upgrading-to-v0.21.0.md
```

## Before and After

A sync of GitHub, with every internal mapping and a directory of external mappings, sent to the
Catalog with a private key. Before v0.21.0:

```sh
docker run --rm \
  -e MIA_CATALOG_ENDPOINT=https://catalog.example.com/api/publish/my-connector \
  -e MIA_CATALOG_CLIENT_ID=my-connector \
  -e MIA_CATALOG_PRIVATE_KEY_PATH=/keys/private-key.pem \
  -e MIA_CATALOG_ISSUER=https://auth.example.com/realms/my-org \
  -e GITHUB_TOKEN \
  -e GITHUB_ORG=my-org \
  -e GITHUB_HTTP_TIMEOUT=60s \
  -v "$PWD/private-key.pem:/keys/private-key.pem:ro" \
  -v "$PWD/mappings:/mappings:ro" \
  ghcr.io/mia-platform/ibdm:v0.19.0 \
  ibdm sync github --include-internal-mappings=all --mapping-file /mappings --log-level debug
```

Since v0.21.0, the same run is described by `config.json`:

```json
{
  "version": 1,
  "source": {
    "type": "github",
    "connection": {
      "authMethod": "pat",
      "secrets": {
        "token": { "type": "env", "key": "GITHUB_TOKEN" }
      }
    },
    "organization": "my-org",
    "httpTimeout": "60s"
  },
  "mappings": {
    "files": ["/mappings"],
    "include": ["all"]
  },
  "destination": {
    "type": "catalog",
    "endpoint": "https://catalog.example.com/api/publish",
    "auth": {
      "method": "privateKeyJwt",
      "clientId": "my-connector",
      "privateKey": { "type": "file", "path": "/keys/private-key.pem" },
      "issuer": "https://auth.example.com/realms/my-org"
    }
  },
  "log": {
    "level": "debug"
  }
}
```

mounted at the default path:

```sh
docker run --rm \
  -e GITHUB_TOKEN \
  -v "$PWD/config.json:/etc/ibdm/config.json:ro" \
  -v "$PWD/private-key.pem:/keys/private-key.pem:ro" \
  -v "$PWD/mappings:/mappings:ro" \
  ghcr.io/mia-platform/ibdm:v0.21.0 \
  sync
```

`endpoint` is `MIA_CATALOG_ENDPOINT` without its trailing `/my-connector`: `ibdm` appends the
client id from `auth.clientId`, and still posts the items to
`https://catalog.example.com/api/publish/my-connector`.

`GITHUB_URL` was not set, so the document sets no `base-url` either: both default to GitHub.com.
In Kubernetes, the document usually comes from a ConfigMap and the secrets from a Secret, both
mounted as files: see [How to Install `ibdm`](./010_installation.md).

## Removed Flags and Arguments

| Before | Since v0.21.0 |
| --- | --- |
| The integration argument, as in `ibdm sync github` | `source.type` |
| `--mapping-file`, `-f` | `mappings.files`: an array of absolute paths |
| `--include-internal-mappings` | `mappings.include`: an array, such as `["all"]` or `["projects", "services"]` |
| `--exclude-internal-mappings` | `mappings.exclude` |
| `--allow-shared-item-types` | `mappings.allowSharedItemTypes` |
| `--local-output` | `"destination": {"type": "stdout"}` |
| `--log-level`, `-v` | `log.level`. The flag is removed from every command, including `ibdm mappings`, `ibdm version` and `ibdm completion`. |

The arguments of `ibdm mappings list <integration>` and `ibdm mappings show <integration> <mapping>`
are unchanged.

The mapping selection keeps its rules, with these differences:

- an empty list, such as `"include": []`, is an error instead of a warning;
- `"include": ["all", "projects"]` and `"exclude": ["all"]` are reported by the schema, with the path of
  the field;
- mapping names are used as written: spaces around them are not trimmed.

`ibdm run` and `ibdm sync` check the document for their mode before they select the mappings: a
setting the mode needs is now an error even when no mapping is selected, where the command used to
exit with status `0`. An argument given to `ibdm run` or `ibdm sync` is an error, and the command
exits with status `1`.

## Variables and Their Fields

Every environment variable `ibdm` read before v0.21.0, and the field of the document that replaces
it. Fields are written as JSON Pointers, the form `ibdm` uses in its errors: `/source/webhook/secret`
is the `secret` field of the `webhook` object of `source`. The fields marked **secret** take a
[secret](../reference/30_configuration.md#secrets): to keep reading the same variable, write
`{"type": "env", "key": "<variable>"}`.

A few fields have no variable: set them from the value of the variables, as the notes say.

| Field | Value |
| --- | --- |
| `/version` | `1` |
| `/source/type` | The integration argument of the command. |
| `/source/connection/authMethod` | The method the variables you set select; the only one for integrations that have one. |
| `/destination/type` | `catalog`, or `stdout` for `--local-output`. |
| `/destination/auth/method` | `clientCredentials` with `MIA_CATALOG_CLIENT_SECRET`, `privateKeyJwt` with `MIA_CATALOG_PRIVATE_KEY_PATH`, otherwise `none`. |

### Destination

| Variable | Field | Notes |
| --- | --- | --- |
| `MIA_CATALOG_ENDPOINT` | `/destination/endpoint` | **Breaking**: drop the trailing `/<client id>`; with `clientCredentials` and `privateKeyJwt`, `ibdm` appends it from `auth.clientId` |
| `MIA_CATALOG_CLIENT_ID` | `/destination/auth/clientId` | |
| `MIA_CATALOG_CLIENT_SECRET` | `/destination/auth/clientSecret` | **secret**; `auth.method` `clientCredentials` |
| `MIA_CATALOG_AUTH_ENDPOINT` | `/destination/auth/tokenEndpoint` | `auth.method` `clientCredentials` |
| `MIA_CATALOG_PRIVATE_KEY_PATH` | `/destination/auth/privateKey` | **secret**: the key itself, usually `{"type": "file", "path": "<the path of the variable>"}`; `auth.method` `privateKeyJwt` |
| `MIA_CATALOG_TOKEN_ENDPOINT` | `/destination/auth/tokenEndpoint` | `auth.method` `privateKeyJwt` |
| `MIA_CATALOG_ISSUER` | `/destination/auth/issuer` | |
| `MIA_CATALOG_ISSUER_METADATA` | `/destination/auth/issuerMetadata` | |
| `MIA_CATALOG_CUSTOM_SCOPE` | `/destination/auth/scope` | |
| `CUSTOM_KEY_ID` | `/destination/auth/keyId` | |
| `OIDC_DISCOVERY_PATH` | `/destination/auth/discoveryPath` | |

### Server

| Variable | Field | Notes |
| --- | --- | --- |
| `HTTP_HOST` | `/server/host` | |
| `HTTP_PORT` | `/server/port` | |
| `HTTP_MAX_BODY_SIZE` | `/server/maxBodySize` | |
| `DISABLE_STARTUP_MESSAGE` | `/server/disableStartupMessage` | |

### Microsoft Azure (`azure`)

| Variable | Field | Notes |
| --- | --- | --- |
| `AZURE_SUBSCRIPTION_ID` | `/source/subscriptionId` | |
| `AZURE_EVENT_HUB_CONNECTION_STRING` | `/source/connections/eventHub/secrets/connection-string` | **secret**; `authMethod` `connection-string` |
| `AZURE_EVENT_HUB_NAMESPACE` | `/source/connections/eventHub/parameters/namespace` | `authMethod` `azure-identity` |
| `AZURE_EVENT_HUB_NAME` | `/source/connections/eventHub/parameters/name` | |
| `AZURE_EVENT_HUB_CONSUMER_GROUP` | `/source/eventHub/consumerGroup` | |
| `AZURE_STORAGE_BLOB_CONNECTION_STRING` | `/source/connections/checkpointStore/secrets/connection-string` | **secret**; `authMethod` `connection-string` |
| `AZURE_STORAGE_BLOB_ACCOUNT_NAME` | `/source/connections/checkpointStore/parameters/account-name` | `authMethod` `azure-identity` |
| `AZURE_STORAGE_BLOB_CONTAINER_NAME` | `/source/connections/checkpointStore/parameters/container` | |

The Azure credentials were read by the default credential chain of the Azure SDK. Leave
`/source/connections/credentials` out to keep it: see [Variables Still Read](#variables-still-read).

### Microsoft Azure DevOps (`azure-devops`)

| Variable | Field | Notes |
| --- | --- | --- |
| `AZURE_DEVOPS_ORGANIZATION_URL` | `/source/connection/parameters/organization-url` | |
| `AZURE_DEVOPS_PERSONAL_TOKEN` | `/source/connection/secrets/personal-token` | **secret** |
| `AZURE_DEVOPS_WEBHOOK_PATH` | `/source/webhook/path` | |
| `AZURE_DEVOPS_WEBHOOK_USER` | `/source/webhook/user` | |
| `AZURE_DEVOPS_WEBHOOK_PASSWORD` | `/source/webhook/password` | **secret** |

### Bitbucket (`bitbucket`)

| Variable | Field | Notes |
| --- | --- | --- |
| `BITBUCKET_URL` | `/source/connection/parameters/api-url` | |
| `BITBUCKET_ACCESS_TOKEN` | `/source/connection/secrets/access-token` | **secret**; `authMethod` `access-token` |
| `BITBUCKET_API_USERNAME` | `/source/connection/parameters/username` | `authMethod` `api-token` |
| `BITBUCKET_API_TOKEN` | `/source/connection/secrets/api-token` | **secret**; `authMethod` `api-token` |
| `BITBUCKET_HTTP_TIMEOUT` | `/source/httpTimeout` | |
| `BITBUCKET_WORKSPACE` | `/source/workspace` | |
| `BITBUCKET_WEBHOOK_SECRET` | `/source/webhook/secret` | **secret** |
| `BITBUCKET_WEBHOOK_PATH` | `/source/webhook/path` | |

### Mia-Platform Console (`console`)

| Variable | Field | Notes |
| --- | --- | --- |
| `CONSOLE_ENDPOINT` | `/source/connection/parameters/endpoint` | |
| `CONSOLE_AUTH_ENDPOINT` | `/source/connection/parameters/auth-endpoint` | |
| `CONSOLE_CLIENT_ID` | `/source/connection/parameters/client-id` | `authMethod` `client-credentials` |
| `CONSOLE_CLIENT_SECRET` | `/source/connection/secrets/client-secret` | **secret**; `authMethod` `client-credentials` |
| `CONSOLE_WEBHOOK_PATH` | `/source/webhook/path` | |
| `CONSOLE_WEBHOOK_SECRET` | `/source/webhook/secret` | **secret** |

Without `CONSOLE_CLIENT_ID` and `CONSOLE_CLIENT_SECRET`, use `authMethod` `none`.

### Google Cloud Platform (`gcp`)

| Variable | Field | Notes |
| --- | --- | --- |
| `GOOGLE_CLOUD_SYNC_PARENT` | `/source/syncParent` | |
| `GOOGLE_CLOUD_PUBSUB_PROJECT` | `/source/pubsub/project` | |
| `GOOGLE_CLOUD_PUBSUB_SUBSCRIPTION` | `/source/pubsub/subscription` | |

The Google Cloud credentials were Application Default Credentials. Leave `/source/connection` out to
keep them: see [Variables Still Read](#variables-still-read).

### GitHub (`github`)

| Variable | Field | Notes |
| --- | --- | --- |
| `GITHUB_URL` | `/source/connection/parameters/api-url` | Copy it as it is: it is the root of the REST API. Or set `base-url` to the web root instead, see [GitHub](#github) |
| `GITHUB_TOKEN` | `/source/connection/secrets/token` | **secret** |
| `GITHUB_ORG` | `/source/organization` | |
| `GITHUB_HTTP_TIMEOUT` | `/source/httpTimeout` | |
| `GITHUB_PAGE_SIZE` | `/source/pageSize` | |
| `GITHUB_WEBHOOK_PATH` | `/source/webhook/path` | |
| `GITHUB_WEBHOOK_SECRET` | `/source/webhook/secret` | **secret** |

### GitLab (`gitlab`)

| Variable | Field | Notes |
| --- | --- | --- |
| `GITLAB_BASE_URL` | `/source/connection/parameters/base-url` | |
| `GITLAB_TOKEN` | `/source/connection/secrets/token` | **secret** |
| `GITLAB_WEBHOOK_PATH` | `/source/webhook/path` | |
| `GITLAB_WEBHOOK_TOKEN` | `/source/webhook/token` | **secret** |

### Jenkins (`jenkins`)

| Variable | Field | Notes |
| --- | --- | --- |
| `JENKINS_URL` | `/source/connection/parameters/url` | |
| `JENKINS_USERNAME` | `/source/connection/parameters/username` | |
| `JENKINS_API_TOKEN` | `/source/connection/secrets/api-token` | **secret** |
| `JENKINS_HTTP_TIMEOUT` | `/source/httpTimeout` | |

### Jira Cloud (`jira`)

| Variable | Field | Notes |
| --- | --- | --- |
| `JIRA_URL` | `/source/connection/parameters/base-url` | |
| `JIRA_AUTH_METHOD` | `/source/connection/authMethod` | Required: write `api-token`, the default of the variable, when it was not set |
| `JIRA_EMAIL` | `/source/connection/secrets/email` | **secret**; `authMethod` `api-token` |
| `JIRA_CLOUD_ID` | `/source/connection/parameters/cloud-id` | `authMethod` `scoped-token` |
| `JIRA_TOKEN` | `/source/connection/secrets/token` | **secret** |
| `JIRA_PROJECT_KEYS` | `/source/projectKeys` | An array instead of a comma-separated list: `["PROJ", "OPS"]`, or `["*"]` |
| `JIRA_DEFINITIONS` | `/source/definitions` | An object instead of a JSON object written in a string |
| `JIRA_PRIORITIES` | `/source/priorities` | An array instead of a comma-separated list |
| `JIRA_SLA_DAYS` | `/source/slaDays` | An object instead of a JSON object written in a string |
| `JIRA_ISSUES_JQL` | `/source/issues/jql` | |
| `JIRA_ISSUES_FIELDS` | `/source/issues/fields` | An array instead of a comma-separated list |
| `JIRA_HOURS_ENABLED` | `/source/hours/enabled` | |
| `JIRA_HOURS_TIME_ZONE` | `/source/hours/timeZone` | |
| `JIRA_HOURS_CLOSE_DAY` | `/source/hours/closeDay` | |
| `JIRA_HOURS_CATEGORIES` | `/source/hours/categories` | An object instead of a JSON object written in a string |
| `JIRA_WEBHOOK_PATH` | `/source/webhook/path` | |
| `JIRA_WEBHOOK_SECRET` | `/source/webhook/secret` | **secret** |
| `JIRA_WEBHOOK_RECOMPUTE_DELAY` | `/source/webhook/recomputeDelay` | |
| `JIRA_HTTP_TIMEOUT` | `/source/httpTimeout` | |
| `JIRA_PAGE_SIZE` | `/source/pageSize` | |
| `JIRA_MAX_CONCURRENCY` | `/source/maxConcurrency` | |
| `JIRA_RETRY_MAX_ATTEMPTS` | `/source/retry/maxAttempts` | |
| `JIRA_RETRY_MAX_WAIT` | `/source/retry/maxWait` | |

### Kubernetes (`k8s`)

| Variable | Field | Notes |
| --- | --- | --- |
| `K8S_API_SERVER` | `/source/connection/parameters/api-server` | `authMethod` `service-account-token` |
| `K8S_BEARER_TOKEN` | `/source/connection/secrets/bearer-token` | **secret**; `authMethod` `service-account-token` |
| `K8S_CA_CERT` | `/source/connection/secrets/ca-cert` | Written as a secret: usually `{"type": "file", "path": "<path of a mounted ca.crt>"}`, or `{"type": "env", "key": "K8S_CA_CERT", "encoding": "base64"}` to keep the variable |
| `K8S_INSECURE_SKIP_VERIFY` | `/source/connection/parameters/insecure-skip-verify` | |
| `K8S_CLUSTER_NAME` | `/source/connection/parameters/cluster-name` | |
| `K8S_KUBECONFIG_PATH` | `/source/connection/secrets/kubeconfig` | **secret**: the content of the kubeconfig instead of its path, usually `{"type": "file", "path": "<the path of the variable>"}`; `authMethod` `kubeconfig` |
| `K8S_KUBECONFIG_CONTEXT` | `/source/connection/parameters/context` | `authMethod` `kubeconfig` |

### Sonatype Nexus Repository Manager (`nexus`)

| Variable | Field | Notes |
| --- | --- | --- |
| `NEXUS_URL_SCHEMA` | `/source/connection/parameters/url` | The scheme of the URL: `url` is `<NEXUS_URL_SCHEMA>://<NEXUS_URL_HOST>` |
| `NEXUS_URL_HOST` | `/source/connection/parameters/url` | The host, port and context path of the URL |
| `NEXUS_TOKEN_NAME` | `/source/connection/secrets/token-name` | **secret** |
| `NEXUS_TOKEN_PASSCODE` | `/source/connection/secrets/token-passcode` | **secret** |
| `NEXUS_HTTP_TIMEOUT` | `/source/httpTimeout` | |
| `NEXUS_SPECIFIC_REPOSITORY` | `/source/specificRepository` | |
| `NEXUS_WEBHOOK_PATH` | `/source/webhook/path` | |
| `NEXUS_WEBHOOK_SECRET` | `/source/webhook/secret` | **secret** |

### SonarQube (`sonarqube`)

| Variable | Field | Notes |
| --- | --- | --- |
| `SONARQUBE_URL` | `/source/connection/parameters/url` | |
| `SONARQUBE_PUBLIC_URL` | `/source/connection/parameters/public-url` | |
| `SONARQUBE_TOKEN` | `/source/connection/secrets/token` | **secret** |
| `SONARQUBE_HTTP_TIMEOUT` | `/source/httpTimeout` | |
| `SONARQUBE_ISSUE_STATUSES` | `/source/issueStatuses` | An array instead of a comma-separated list: `["OPEN", "CONFIRMED"]` |
| `SONARQUBE_NEW_CODE_ONLY` | `/source/newCodeOnly` | |
| `SONARQUBE_MAX_ISSUES` | `/source/maxIssues` | |
| `SONARQUBE_PROJECT_KEYS` | `/source/projectKeys` | An array instead of a comma-separated list |
| `SONARQUBE_SCM_PROVIDER` | `/source/scm/provider` | |
| `SONARQUBE_SCM_URL_TEMPLATE` | `/source/scm/urlTemplate` | |
| `SONARQUBE_WEBHOOK_PATH` | `/source/webhook/path` | |
| `SONARQUBE_WEBHOOK_SECRET` | `/source/webhook/secret` | **secret** |
| `SONARQUBE_WEBHOOK_ALLOW_UNSIGNED` | `/source/webhook/allowUnsigned` | |

### Sysdig Secure (`sysdig`)

| Variable | Field | Notes |
| --- | --- | --- |
| `SYSDIG_URL` | `/source/connection/parameters/url` | |
| `SYSDIG_BASE_URL` | `/source/connection/parameters/vulnerability-url` | Defaults to `url` |
| `SYSDIG_API_TOKEN` | `/source/connection/secrets/api-token` | **secret** |
| `SYSDIG_BEARER_TOKEN` | `/source/connection/secrets/vulnerability-token` | **secret**; defaults to `api-token` |
| `SYSDIG_HTTP_TIMEOUT` | `/source/httpTimeout` | |
| `SYSDIG_PAGE_SIZE` | `/source/pageSize` | |
| `SYSDIG_WEBHOOK_URL` | `/source/webhook/path` | |

## Behaviour Changes

Copying every variable into its field gives the same run, except for the changes below.

### Container Image

- **`ibdm` is the entrypoint of the image.** The arguments given to the container are the arguments
  of `ibdm`: `docker run <image> sync`, or `args: ["sync"]` in Kubernetes, without naming `ibdm`.
  A `command: ["ibdm"]` that names it explicitly keeps working.

### Every Integration

- **The whole document is checked at start.** Settings that were checked when the sync or the
  stream started, or when the first webhook arrived, are now checked before anything runs, and
  every problem is reported at once with the path of its field.
- **A zero timeout is an error.** `"httpTimeout": "0s"` is rejected; a variable set to `0s` meant
  no timeout. Every `httpTimeout` must be positive.
- **Empty values are errors.** A field written as `""` where a value is expected, such as an
  organization, a workspace, a user name or a webhook user, is rejected instead of being read as
  unset: leave the field out instead.
- **Webhook paths start with `/`.** A `webhook.path` without a leading `/` is rejected.
- **URLs are checked.** The URLs of a connection must use `http` or `https`, and must not carry
  user information, a query or a fragment. Some integrations also reject a URL that points below
  the root of their API, as listed below.
- **Unknown fields are errors.** A misspelled field is reported instead of being ignored.
- **Secrets read from files lose one trailing newline.** A file ending in `\n` or `\r\n` gives the
  value without it.

### Destination

- **Breaking**: `endpoint` is the publish URL without the client id, such as
  `https://catalog.example.com/api/publish`: with `clientCredentials` and `privateKeyJwt`, `ibdm`
  appends `auth.clientId` to it as one path segment. `MIA_CATALOG_ENDPOINT` ended with the client
  id: drop the trailing `/<client id>` when copying it. An `endpoint` whose last path segment is the
  client id is rejected. With `none`, `endpoint` is used as written.
- `auth.method` names the authentication method; it was inferred from the variables set. A field of
  another method is rejected: `clientSecret` with `privateKeyJwt`, or any credential with `none`.
- `auth.privateKey` is the private key itself, read from a file reference, instead of the path of
  the file.
- `auth.discoveryPath` is checked when the document is loaded: a `.` or `..` segment was reported only
  when the first item was sent.
- New optional `aclContext`: it selects the tenant the Catalog publishes the items to, when the
  account of the connector can publish to several; without it, no selector is sent. See
  [Choosing the Tenant](./020_destinations.md#choosing-the-tenant).

### Microsoft Azure

- **New credential methods.** `/source/connections/credentials` is optional: without it, or with
  `authMethod` `default`, the default credential chain of the Azure SDK is used as before. The new
  methods `client-secret`, `client-certificate`, `workload-identity` and `managed-identity` take
  their settings from the document instead.
- The `client-certificate` method takes a PEM certificate followed by its unencrypted RSA private
  key: a PKCS#12 bundle, an EC key or an encrypted key is rejected. Keep the `default` method and the
  variables of the Azure SDK for those.
- `connections.eventHub` and `connections.checkpointStore` are required by `ibdm run`, and checked
  when the document is loaded. The connection strings are parsed then, instead of when the stream
  starts: one that cannot be parsed is rejected.
- The Event Hub `name` is rejected together with a connection string that has an `EntityPath`, and
  required with one that has none.
- The checkpoint store `container` is required by both methods; it was required only with an account
  name.
- `subscriptionId` and `eventHub.consumerGroup` cannot be empty.

### Microsoft Azure DevOps

- **New timeout.** Requests to the REST API time out after `30s` by default (`httpTimeout`); they had
  no timeout.
- `organization-url` and `personal-token` are required by `ibdm sync` only: a document for `ibdm run`
  only needs `"connection": {"authMethod": "pat"}`.
- `organization-url` is rejected when its path contains `_apis`, or when it is `https://dev.azure.com`
  without the organization.

### Bitbucket

- `authMethod` selects the credentials: `access-token`, or `api-token` with `username`; the method was
  inferred from the variables set.
- `api-url` is rejected when its path is, ends in or goes below `/2.0`; trailing slashes are removed.

### Mia-Platform Console

- **New timeout.** Requests to the Console API and to its token endpoint time out after `30s` by
  default (`httpTimeout`); they had no timeout.
- `endpoint` is rejected when it goes below the root of the Console API into one of its paths, such
  as `/api/backend`; trailing slashes are removed.
- `client-id` and `client-secret` are rejected with the `none` method.

### Google Cloud Platform

- **New credential methods.** `/source/connection` is optional: without it, or with `authMethod`
  `default`, Application Default Credentials are used as before. The new methods
  `service-account-key`, `external-account` and `impersonation` take their settings from the
  document instead. The `config-file` of `external-account` is read and checked when the document is
  loaded.
- `syncParent`, `pubsub.project` and `pubsub.subscription` cannot be empty. `syncParent` is required
  by `ibdm sync`, the two `pubsub` fields by `ibdm run`.

### GitHub

- **`base-url` is the web root, `api-url` the API root.** `GITHUB_URL` was the root of the REST API,
  such as `https://github.example.com/api/v3`. Copy it into `api-url` as it is, or set `base-url` to
  the web root, `https://github.example.com`, and the API root is derived from it. An API root in
  `base-url` is rejected with a message pointing to `api-url`.

### GitLab

- **New default.** `base-url` defaults to `https://gitlab.com`; `GITLAB_BASE_URL` was required.
- The token cannot be empty; an empty `GITLAB_TOKEN` was accepted.

### Jenkins

- `ibdm run` with a Jenkins document fails with `jenkins does not support run: it supports sync only`.

### Jira Cloud

- **`authMethod` is required.** `JIRA_AUTH_METHOD` defaulted to `api-token`; the document names the
  method, `api-token` or `scoped-token`.
- **Lists and objects are JSON.** `projectKeys`, `priorities` and `issues.fields` are arrays, and
  `definitions`, `slaDays` and `hours.categories` are objects, instead of strings holding a
  comma-separated list or a JSON object.
- **Values are used as written.** Spaces around the project keys, the priorities, the fields, the
  site URL, the cloud id, the time zone and the method are no longer removed: `"PROJ "` is
  rejected. The email, the token and the webhook secret are no longer trimmed either: a secret read
  from a file loses one trailing newline, as in every integration, and nothing else.
- Errors name the field and, in a list, its position from `0`, such as `/source/projectKeys/1`,
  instead of the variable and an item counted from `1`. A connection check whose credentials Jira
  refuses names `/source/connection/secrets/token` instead of `JIRA_TOKEN`.
- The names of definitions, of `slaDays` priorities and of hour categories that break a rule are
  reported on the whole object, such as `/source/definitions`, so that the error does not quote
  them.

### Kubernetes

- **The CA certificate is a secret.** `ca-cert` is under `secrets`, so it takes every form of a
  secret: usually a reference to a mounted `ca.crt` file. It holds the PEM text of the certificate:
  a reference to `K8S_CA_CERT`, which holds its base64 encoding, needs `"encoding": "base64"`. A
  value holding no certificate, empty included, is rejected, and so is `ca-cert` together with
  `insecure-skip-verify`. Written as a plain string, run mode logs it as a secret written as a value.
- **The kubeconfig is content.** The `kubeconfig` secret holds the kubeconfig itself, usually read
  with a file reference. Relative paths inside the kubeconfig are resolved against the working
  directory of `ibdm`.
- **Kubeconfig users that run a command are refused.** A kubeconfig with an `exec` or
  `auth-provider` user, in any of its users, is rejected: this covers the plugins of EKS, GKE, AKS
  and OIDC logins. Use the `service-account-token` method with the token of a ServiceAccount
  instead.
- **New `in-cluster` method.** It reads the cluster `ibdm` runs in, as the ServiceAccount of its pod,
  with no parameter but `cluster-name` and no secret. Outside a pod it fails with
  `in-cluster configuration not available`.
- `api-server` is checked as the other URLs; `cluster-name` and `context` cannot be empty.
  A `context` missing from the kubeconfig is rejected when the document is loaded.

### Sonatype Nexus Repository Manager

- **One URL.** `url` joins the scheme and the host: `NEXUS_URL_SCHEMA=https` and
  `NEXUS_URL_HOST=nexus.example.com:8443/nexus` become `"url": "https://nexus.example.com:8443/nexus"`.
  The items, and their identifiers, are the same.
- `url` must use `http` or `https`, and is rejected when its path ends in or goes below
  `/service/rest`. An IPv6 address with a zone is rejected.
- `specificRepository` cannot be empty.

### SonarQube

- `issueStatuses` and `projectKeys` are arrays; an empty item is rejected, and `issueStatuses` needs
  at least one. Each `issueStatuses` item is one status in upper case, such as `OPEN` or
  `FALSE_POSITIVE`, listed once: a lower-case status, a repeated status, or several statuses joined
  with commas in one item are rejected.
- `scm.provider` takes only `auto`, `gitlab`, `github`, `bitbucket`, `bitbucket-server`,
  `azure-devops`, `custom` and `none`: other spellings and aliases of these names are rejected.
- `url` and `public-url` are rejected when their path is, ends in or goes below `/api`; trailing
  slashes are removed.
- `maxIssues` must be at least `1`, and `scm.urlTemplate` cannot be empty.

### Sysdig Secure

- `vulnerability-url` and `vulnerability-token` default to `url` and `api-token`. Without
  `SYSDIG_BASE_URL` and `SYSDIG_BEARER_TOKEN`, `ibdm run` failed; a document can leave both out.

## Mapping Fixes

v0.21.0 also fixes internal mappings. These change what the Catalog receives for some items.

**Breaking**: the values marked below change type in the items of the `azure`, `bitbucket` and
`sysdig` integrations, and the compute instances of the `gcp` integration move to another item type.
Check the consumers of those items, such as queries, dashboards and policies, before upgrading.

Values that read as another YAML type, such as a version `2` or `1.10`, a ref `2024-01-01` or a name
`true`, are now kept as the strings the source returns, instead of becoming a number, a timestamp or a
boolean. Only the items holding such values change.

| Integration | Mapping | Change |
| --- | --- | --- |
| `azure` | `apim_services` | **Breaking**: `apiVersionConstraintMinApiVersion` is the date string Azure returns, instead of a timestamp. |
| `azure` | `apim_services` | **Breaking**: an empty `developerPortalUrl`, `gatewayRegionalUrl`, `managementApiUrl` or `scmUrl` is an empty string, instead of `null`. |
| `azure` | `apim_services` | `publisherName` is kept whole when it holds `:`, `#` or a leading bracket, instead of failing or being cut, and stays a string when it reads as a number or a boolean. |
| `azure` | `postgresqldbs` | **Breaking**: `version` and `minorVersion` are strings, instead of numbers. |
| `azure` | `virtualmachines` | A virtual machine without an image reference has an empty `osVersion`, instead of `null`. |
| `azure` | `virtualnetworks` | A subnet with several address prefixes, such as a dual-stack subnet, no longer fails the item of its network: its `addressPrefix` is empty and its prefixes are listed in a new `addressPrefixes` key. |
| `azure-devops` | `gitrepositories` | A `git.repo.deleted` event carrying only the repository ID deletes the item, instead of failing. |
| `azure-devops` | `teams` | The team name, in `name` and in the title, and `projectName` are kept whole when they hold `:`, `#` or a leading bracket, instead of failing or being cut, and stay strings when they read as a number or a boolean. |
| `bitbucket` | `pipelines` | Pipelines of pull requests and commits are rendered, with an empty target ref, instead of failing. |
| `bitbucket` | `pipelines` | `targetRef` stays a string when the ref reads as a number, a date or a boolean. |
| `bitbucket` | `pipelines` | **Breaking**: `durationInSeconds` and `buildSecondsUsed` are the numbers Bitbucket returns, `0` included, or `null` when Bitbucket returns none, such as for a pipeline still running, instead of an empty string. |
| `bitbucket` | `repositories` | A repository taken from a webhook payload, when the API call fails, is rendered with an empty slug and empty dates until the next sync, instead of failing. A description is always a string, `""` when missing, and is kept whole when it looks like YAML. |
| `bitbucket` | `repositories` | `projectName` and `workspaceName` are kept whole when they hold `:`, `#` or a leading bracket, instead of failing or being cut, and stay strings when they read as a number or a boolean. |
| `console` | `custom-resources` | A custom resource without `meta` has an empty `kind` and `apiVersion`, instead of `null`. |
| `console` | `projects` | The project name, in `name` and in the title, is kept whole when it holds `:`, `#` or a leading bracket, instead of failing or being cut, and stays a string when it reads as a number or a boolean. |
| `gcp` | `computeinstances` | **Breaking**: the items have the item family `computeinstances`, the compute instance item type of the Catalog, instead of `virtualmachines`. No Catalog item type matched `virtualmachines` in the `gcp.mia-platform.eu/v1` group, so these items did not reach the Catalog before: they are created by the first sync after the upgrade. |
| `gcp` | `folders` | `displayName` is kept whole when it holds `:`, `#` or a leading bracket, instead of failing or being cut, and stays a string when it reads as a number or a boolean. |
| `github` | `repositories` | A missing description is `""` instead of the text `<no value>`, and a description with `:`, `#` or a leading bracket is kept whole instead of being cut or failing. |
| `github` | `workflowruns` | The workflow name, in `name` and in the title, is kept whole when it holds `:`, `#`, a double quote or a leading bracket, instead of failing or being cut, and `name` stays a string when it reads as a number or a boolean. A null `name` or `headBranch` is `""`, instead of the text `<no value>`. `headBranch` and `headSha` stay strings when they read as a number, a date or a boolean. |
| `gitlab` | `accesstokens` | The token name, in `name` and in the title, and its description are kept whole when they hold `:`, `#` or a leading bracket, instead of failing or being cut, and stay strings when they read as a number or a boolean. |
| `gitlab` | `pipelines` | A missing `created_at`, `finished_at`, `ref`, `sha`, `source` or `status` is `""`, instead of `null`, and the null `finished_at` of a pipeline still running is `""`, instead of the text `<no value>`. Dates that are present are unchanged. `ref` and `sha` stay strings when they read as a number, a date or a boolean. |
| `gitlab` | `projects` | A description is kept whole when it holds `:`, `#` or a leading bracket, instead of failing or being cut, and stays a string when it reads as a number or a boolean. |
| `nexus` | `dockerimages` | An image without tags has `tags: []`, instead of `null`. |
| `nexus` | `dockerimages` | `version` stays a string when the tag reads as a number, a date or a boolean, such as `2` or `1.10`. A component read without `repository` or `format` has them `""`, instead of the text `<no value>`. |
| `sysdig` | `vulnerabilities` | The items of the webhook have `hasExploit` `true` or `false`, read from the exploit flag of the scan result, instead of an empty value. |
| `sysdig` | `vulnerabilities` | **Breaking**: the items of the webhook have `hasFix` `true` or `false`, instead of an empty string: `true` when the scan result names a version that fixes the vulnerability. A vulnerability without `hasFix`, or with a null one, gets it the same way; a `hasFix` the vulnerability carries is kept. |
| `sysdig` | `vulnerabilities` | `fixedInVersion`, `suggestedFix`, `packageVersion`, `hash` and `globalId` stay strings when they read as a number, a date or a boolean. A null `packageVersion`, `hash` or `globalId` is `""`, instead of the text `<no value>`. |
| `sysdig` | `vulnerabilities` | **Breaking**: `inUse` and `knownRansomwareCampaignUse` are the values Sysdig returns, or `null` when it returns none or a null, instead of an empty string or the text `<no value>`. The items of the webhook have both `null`. |

## Variables Still Read

`ibdm` reads no environment variable of its own. Some libraries it uses still read their standard
variables by themselves:

- **Azure**, with the `default` method or without `connections.credentials`: the default credential
  chain of the Azure SDK reads its `AZURE_*` variables, such as `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`,
  `AZURE_CLIENT_SECRET`, `AZURE_CLIENT_CERTIFICATE_PATH` and `AZURE_FEDERATED_TOKEN_FILE`. With every
  method, the Azure SDK reads `AZURE_AUTHORITY_HOST`, used for sovereign clouds, and
  `AZURE_REGIONAL_AUTHORITY_NAME`; the managed identity reads the variables its host sets.
- **Google Cloud**, with the `default` method or without `connection`: Application Default Credentials
  read `GOOGLE_APPLICATION_CREDENTIALS`.
- **Kubernetes**, with the `in-cluster` method: the address of the API server comes from
  `KUBERNETES_SERVICE_HOST` and `KUBERNETES_SERVICE_PORT`, which Kubernetes sets in every pod.
- **HTTP proxies**: `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`.

A variable referenced by a secret, as in `{"type": "env", "key": "GITHUB_TOKEN"}`, is read because
the document names it.
