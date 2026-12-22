# `ibdm` Destinations

`ibdm` writes the items it renders to one of two destinations, chosen by the `destination` block of
the [configuration document](../reference/30_configuration.md):

- `catalog`: the Mia-Platform Catalog;
- `stdout`: the standard output, to check mappings and integrations without writing anything.

The `destination` block is required: every document has one.

## Mia-Platform Catalog

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `destination.type` | string | | yes | `catalog`. |
| `destination.endpoint` | URL | | yes | The publish URL of the Mia-Platform Catalog API, such as `https://catalog.example.com/api/publish`, without the client id. With `clientCredentials` and `privateKeyJwt`, `ibdm` appends `auth.clientId` to it; with `none` it is used as written. |
| `destination.aclContext.organization` | string | | no | The name of the organization of the tenant to publish to. See [Choosing the Tenant](#choosing-the-tenant). |
| `destination.aclContext.tenant` | string | | no | The identifier of the tenant to publish to, or its name together with `organization`. See [Choosing the Tenant](#choosing-the-tenant). |
| `destination.auth.method` | string | `none` | no | How `ibdm` authenticates to the Catalog: `none`, `clientCredentials` or `privateKeyJwt`. |
| `destination.auth.clientId` | string | | with `clientCredentials` and `privateKeyJwt` | The OAuth2 client identifier, available during the integration setup. |
| `destination.auth.clientSecret` | secret | | with `clientCredentials` | The OAuth2 client secret, available during the integration setup. |
| `destination.auth.tokenEndpoint` | URL | see below | no | The token endpoint. |
| `destination.auth.privateKey` | secret | | with `privateKeyJwt` | The PEM private key that signs the client assertion. |
| `destination.auth.keyId` | string | derived from the key | no | The key ID (`kid`) of the private key. `privateKeyJwt` only. |
| `destination.auth.issuer` | URL | | see below | The OIDC issuer, used to discover the token endpoint and as the expected issuer. `privateKeyJwt` only. |
| `destination.auth.issuerMetadata` | URL | | see below | The URL of the OIDC discovery document, fetched instead of the one under `issuer`. `privateKeyJwt` only. |
| `destination.auth.scope` | string | no scope | no | The scope requested with the token. `privateKeyJwt` only. |
| `destination.auth.discoveryPath` | string | `.well-known/openid-configuration` | no | The path of the OIDC discovery document under `issuer`. `privateKeyJwt` only. |

A secret is either a reference to an environment variable, `{"type": "env", "key": "<variable>"}`,
a reference to a file, `{"type": "file", "path": "<absolute path>"}`, or the value itself as a
string. Prefer references: in run mode, a value written in the document is logged as a warning. See
the [Configuration Document reference](../reference/30_configuration.md) for every option of a
secret.

A field that the selected `auth.method` does not use is an error: for example a `clientSecret` with
`privateKeyJwt`, or any credential with `none`.

With `clientCredentials` and `privateKeyJwt`, `ibdm` posts the items to `endpoint` followed by
`clientId` as one path segment, with any reserved character escaped: with the examples below, to
`https://catalog.example.com/api/publish/ibdm-github`. Write `endpoint` without the client id: an
`endpoint` whose last path segment is the client id is an error. A client id of `.` or `..` is an
error too.

### No Authentication

Without `auth`, or with `"method": "none"`, `ibdm` sends no credentials and posts the items to
`endpoint` as written:

```json
"destination": {
  "type": "catalog",
  "endpoint": "https://catalog.example.com/api/publish"
}
```

### Client Credentials

`ibdm` requests its token with the OAuth2 client credentials flow, from `tokenEndpoint`, or when it
is not set from the `/oauth/token` path on the host of `endpoint`:

```json
"destination": {
  "type": "catalog",
  "endpoint": "https://catalog.example.com/api/publish",
  "auth": {
    "method": "clientCredentials",
    "clientId": "ibdm-github",
    "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
  }
}
```

### Private Key JWT

`ibdm` authenticates its client with a JWT signed by its private key (RFC 7523 section 2.2) instead
of a client secret. It needs at least one of `issuer`, `issuerMetadata` or `tokenEndpoint`:

- with `tokenEndpoint`, `ibdm` requests the token there and skips the OIDC discovery;
- otherwise it fetches the OIDC discovery document from `issuerMetadata`, or from `discoveryPath`
  under `issuer`, and requests the token from the endpoint it lists.

Change `discoveryPath` only when the issuer serves its discovery document at a non-standard path.
Each `/` separated segment is sent as written, with any reserved character escaped, and a `.` or `..`
segment is an error.

```json
"destination": {
  "type": "catalog",
  "endpoint": "https://catalog.example.com/api/publish",
  "auth": {
    "method": "privateKeyJwt",
    "clientId": "ibdm-github",
    "privateKey": {"type": "file", "path": "/etc/ibdm/secrets/catalog-private-key.pem"},
    "issuer": "https://auth.example.com/realms/my-org",
    "scope": "catalog"
  }
}
```

### Choosing the Tenant

The Catalog publishes the items to the tenant the account of the connector can publish to. When the
account can publish to several tenants, `aclContext` selects one of them: it narrows the choice and
never adds a tenant the account cannot publish to. Without `aclContext`, `ibdm` sends no selector.

- `organization`: the name of the organization;
- `tenant`: the identifier of the tenant, a lowercase UUID; or, together with `organization`, the
  name of the tenant.

Set at least one of them: an empty `aclContext`, or an empty value, is an error. `tenant` alone must
be the identifier; `organization` alone selects the tenants of that organization, which is useful
only when that leaves one. The values are matched exactly, case included. `ibdm` does not check them
otherwise: the Catalog answers `403` to every item when the selector names no tenant the account
can publish to, and `ibdm` logs the error.

`ibdm` sends the selector with every item, in the `x-mia-acl-context` header: the base64url
encoding, without padding, of the JSON object of the fields set, such as
`{"organization":"my-org","tenant":"my-tenant"}`. `aclContext` works with every `auth.method`:

```json
"destination": {
  "type": "catalog",
  "endpoint": "https://catalog.example.com/api/publish",
  "aclContext": {
    "organization": "my-org",
    "tenant": "my-tenant"
  },
  "auth": {
    "method": "clientCredentials",
    "clientId": "ibdm-github",
    "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
  }
}
```

### A Complete Document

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
    "organization": "my-org"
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
      "clientSecret": {"type": "file", "path": "/etc/ibdm/secrets/catalog-client-secret"}
    }
  }
}
```

## Standard Output

The `stdout` destination writes every item to the standard output instead of sending it. Use it to
check external mappings or a new integration. It takes no other field, `aclContext` included:

```json
"destination": {
  "type": "stdout"
}
```

To try a document that writes to the Catalog without changing it, replace its destination on the
fly and read it from the standard input:

```sh
jq '.destination = {"type": "stdout"}' config.json | ibdm sync --config -
```

For every upsert and delete, `ibdm` prints a summary of the action, taken from the event of the
source, and the values the mapping rendered:

```txt
Send data:
	APIVersion: <API Version of the item to generate>
	ItemFamily: <Item family of the item to generate>
	Item Name: <Result of the Identifier map>
	Timestamp: <Timestamp of the event>
	Metadata: {
		<Result as key and values of the Metadata map>
	}
	Spec: {
		<Result as key and values of the Spec map>
	}

Delete data:
	APIVersion: <API Version of the item to generate>
	ItemFamily: <Item family of the item to generate>
	Item Name: <Result of the Identifier map>
	Timestamp: <Timestamp of the event>

```
