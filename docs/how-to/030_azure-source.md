# Microsoft Azure Integration

The Microsoft Azure Integration of `ibdm` can work in two modes:

- subscribing to Microsoft Azure subscription events through EventHub
- getting resources via the resource graph APIs

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configurations](#configurations). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

If you want to start a new integration with the EventHub subscription you can run the following
command:

```sh
ibdm run --config config.json
```

if you want to start a resource graph sync process run this instead:

```sh
ibdm sync --config config.json
```

### Failures During a Sync

The sync reads every resource type with its own resource graph query, one page after the other.
A failure while reading a resource type is logged and does not stop the other resource types; the
failures are reported when the sync ends, and `ibdm sync` exits with a non-zero code.

A page that cannot be read ends its resource type: the resources of the earlier pages are kept,
the later pages are not read, and the next resource type is read. A query that times out counts as
a failure.

## Configurations

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

The `connections` block holds three connections:

- `credentials`: the identity the source reads Azure as, for the resource graph and resource APIs, in
  both modes. Both modes read the full resource from the APIs, so they always need it. When omitted,
  the source uses the default credential chain of the Azure SDK. See [Authentication](#authentication).
- `eventHub`: the EventHub that relays the subscription system events, from an Event Grid system topic
  of the subscription. Required in run mode only.
- `checkpointStore`: the blob container of a StorageAccount where run mode keeps the EventHub
  checkpoints. Required in run mode only.

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `azure`. |
| `subscriptionId` | string | | always | The Microsoft Azure subscription ID the source connects to, used for all the calls to the REST APIs of Microsoft Azure. |
| `connections.credentials` | object | `{"authMethod": "default"}` | no | The identity of the source: see [Authentication](#authentication) for its fields. |
| `connections.eventHub.authMethod` | string | | when `eventHub` is present | `connection-string` or `azure-identity`. |
| `connections.eventHub.secrets.connection-string` | secret | | with `connection-string` | The connection string of the EventHub namespace or of the EventHub. |
| `connections.eventHub.parameters.name` | string | | see description | The name of the EventHub. Required with `azure-identity`. With `connection-string`, required when the connection string has no `EntityPath`, and an error when it has one. |
| `connections.eventHub.parameters.namespace` | string | | with `azure-identity` | The EventHub namespace, as its name or as its fully qualified host name. |
| `connections.checkpointStore.authMethod` | string | | when `checkpointStore` is present | `connection-string` or `azure-identity`. |
| `connections.checkpointStore.secrets.connection-string` | secret | | with `connection-string` | The connection string of the StorageAccount. |
| `connections.checkpointStore.parameters.account-name` | string | | with `azure-identity` | The StorageAccount, as its name or as the URL of its blob service. |
| `connections.checkpointStore.parameters.container` | string | | when `checkpointStore` is present | The name of the blob container inside the StorageAccount, for both methods. |
| `eventHub.consumerGroup` | string | `$Default` | no | The consumer group the event stream reads the EventHub as. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. Each of the three connections also accepts `id`, `name`, `title`, `description`
and `template`, which `ibdm` ignores. A field of another method is an error, in every connection.

`ibdm config validate` checks the connection strings without connecting to Azure, and reports a
missing `eventHub` or `checkpointStore` as a warning naming run mode; a document used only by
`ibdm sync` can leave both out.

### EventHub and Checkpoint Store

With `connection-string`, the EventHub and the StorageAccount are reached with their own connection
strings. This is the preferred method: the identity of `credentials` then only needs to read the
resources, and you can set up the least privileges for it.

```json
"connections": {
  "eventHub": {
    "authMethod": "connection-string",
    "parameters": {
      "name": "ibdm-events"
    },
    "secrets": {
      "connection-string": {"type": "env", "key": "AZURE_EVENT_HUB_CONNECTION_STRING"}
    }
  },
  "checkpointStore": {
    "authMethod": "connection-string",
    "parameters": {
      "container": "ibdm-checkpoints"
    },
    "secrets": {
      "connection-string": {"type": "env", "key": "AZURE_STORAGE_BLOB_CONNECTION_STRING"}
    }
  }
}
```

Leave `name` out when the connection string of the EventHub carries an `EntityPath`.

With `azure-identity`, the EventHub and the StorageAccount are reached as the identity of
`credentials`, which then also needs to receive from the EventHub and to manage the objects inside
the blob container, for example with the Azure Event Hubs Data Receiver and Storage Blob Data
Contributor roles:

```json
"connections": {
  "eventHub": {
    "authMethod": "azure-identity",
    "parameters": {
      "namespace": "my-org-events",
      "name": "ibdm-events"
    }
  },
  "checkpointStore": {
    "authMethod": "azure-identity",
    "parameters": {
      "account-name": "contosocheckpoints",
      "container": "ibdm-checkpoints"
    }
  }
}
```

The two connections choose their method independently.

### Example

A document that syncs the resources of a subscription and, in run mode, reads its events from an
EventHub, as a service principal authenticated with a client secret:

```json
{
  "version": 1,
  "source": {
    "type": "azure",
    "subscriptionId": "00000000-0000-0000-0000-000000000000",
    "connections": {
      "credentials": {
        "authMethod": "client-secret",
        "parameters": {
          "tenant-id": "11111111-1111-1111-1111-111111111111",
          "client-id": "22222222-2222-2222-2222-222222222222"
        },
        "secrets": {
          "client-secret": {"type": "env", "key": "AZURE_CLIENT_SECRET"}
        }
      },
      "eventHub": {
        "authMethod": "connection-string",
        "parameters": {
          "name": "ibdm-events"
        },
        "secrets": {
          "connection-string": {"type": "file", "path": "/etc/ibdm/secrets/event-hub-connection-string"}
        }
      },
      "checkpointStore": {
        "authMethod": "connection-string",
        "parameters": {
          "container": "ibdm-checkpoints"
        },
        "secrets": {
          "connection-string": {"type": "file", "path": "/etc/ibdm/secrets/storage-connection-string"}
        }
      }
    },
    "eventHub": {
      "consumerGroup": "ibdm"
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
      "clientId": "ibdm-azure",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

## Resource identifiers

Microsoft Azure does not guarantee the letter case of the resource IDs it returns: the same
resource can arrive with `resourceGroups` from the resource graph APIs and with `resourcegroups`
from the resource provider that answers the EventHub driven read, and the provider and type
segments vary in the same way. Because the mappings hash the ID to build the Catalog identifier,
every casing difference would create a duplicate item instead of updating the existing one.

To prevent that the source normalises every resource before handing it to the mapper:

- `id` is lowercased in full
- `type` is set to the resource type exactly as the mapping file declares it

The two values are therefore identical for `ibdm sync` and `ibdm run`, which makes
`{{ .id | sha256sum }}` a stable identifier and lets a delete event target the item a previous
import created.

This is also in part suggested by Azure, since it is stated that various APIs can return names with different casing,
therefore in order to perform meaningful matches a case-insensitive comparison is recommended.
For a more in-depth explanation refer to [Naming rules and restrictions for Azure resources].

### Consequences for the mappings and items

`id` is lowercase and could no longer match the casing shown in the Azure portal.
Use `.name` wherever available to display casing matters, its availability is dependant on the specific resource APIs.
The spelling Azure reported, if needed, is written to the source logs at the `Debug` level whenever it differs from the normalised value.

## Resource sub-types

Some Azure resource types describe more than one thing: a `Microsoft.Web/sites` resource is an App
Service site, but when its `kind` carries the `functionapp` token it is also a Function App.

For these types the Azure source produces, out of one Azure resource, both the item of the resource
itself and one or more **sub-type** items, each described by its own mapping file and related to the
item of the resource it was derived from.
A sub-type is always additive: the item of the Azure resource is produced as it is without the sub-type,
and the sub-type item is created next to it together with a relationship pointing at it.

### How a sub-type mapping is dispatched

The `type` of a sub-type mapping file is an **internal dispatch key**, not an Azure provider type:

- it is never sent to Azure and never used to build a resource graph query
- it is never matched against the resource type of an event, because only the source can decide to
	emit it
- its `extra.apiVersion` is never read, since the resource is always retrieved with the `apiVersion`
	of its parent type. It is kept in the file only for symmetry with every other Azure mapping
- when the mappings of its parent type declare several `apiVersion`s, the resource is retrieved once
	per `apiVersion` and the sub-type item is produced once, from the first retrieval that succeeds in
	lexical order of `apiVersion`

Which Azure type produces which sub-type is hardcoded in the source, together with the check deciding
whether a retrieved resource must produce it. Declaring a sub-type therefore takes both a new mapping
file and a change to that hardcoded dictionary: a sub-type can never be introduced by configuration
alone.

### The sub-types shipped with ibdm

| Azure type | Sub-type mapping | Produced when |
| --- | --- | --- |
| `Microsoft.Web/sites` | internal mapping `websites_functionapps`, `type: functionapps` | the `kind` of the site carries the `functionapp` token |

`kind` is a comma separated list of tokens, such as `app`, `app,linux` or `functionapp,linux`, and
the tokens are compared one by one: a site whose kind is `myfunctionapp` is not a Function App.
A site without a usable `kind` produces no sub-type and nothing fails.

The mapping creates an `functionapps` item and, through its `extra` section, a `dependency`
relationship from that item to the `websites` item of the same site.

Both internal mappings must be selected for the sub-type to be produced. Selecting `websites` alone
produces the `websites` items only, deletion included, with no sub-type.
Selecting `websites_functionapps` alone can instead never produce anything, so the source logs a
warning when it starts and carries on.

`ibdm sync` and `ibdm run` behave identically, because the check runs on the payload the
Azure APIs returned and is indifferent to which of them retrieved it. To adopt a sub-type on an
already imported subscription select both internal mappings and run `ibdm sync` once: every site that
already exists gets its sub-type item and its relationship.

### Deleting a resource that has sub-types

`Microsoft.Resources.ResourceDeleteSuccess` carries only the id of the deleted resource. Its `kind`
is gone and no API can return it any more, so at deletion time the check cannot run: the source
deletes the item of the resource **and the item of every sub-type its type can produce**, whether or
not that resource ever produced it.

For a `Microsoft.Web/sites` resource with both internal mappings selected, three deletions reach the
catalog:

| deleted | why |
| --- | --- |
| the `websites` item | the resource itself |
| the `functionapps` item | the only sub-type configured for its type |
| the relationship of the `functionapps` item | its `deletePolicy` is `cascade` |

A deletion addressed to a sub-type item the resource never produced is inert: the catalog publish
reports no per item outcome, so nothing fails and nothing is left behind. The identifier of a
sub-type item also lives in its own namespace, `functionapps-<resource id>` for the Function Apps,
so such a deletion can only ever name the sub-type item of that very resource.

Excluding a sub-type mapping from the selection is not the reverse operation: the items it already
published stop being updated and stop being deleted together with their resource, so they have to be
removed by hand.

### Authoring a sub-type mapping

- Declare `syncable: true`. Keeping a sub-type key out of the resource graph queries is the job of
	the hardcoded dictionary, not of `syncable`, and `syncable: false` would only risk confining the
	sub-type to `ibdm run`
- Build the identifier of the item, and the identifier of every `deletePolicy: "cascade"` extra, out
	of `.id` alone. A deletion payload carries only `id` and `type`, so a template reading any other
	field fails to render and that deletion is lost
- Give the sub-type item its own item family, so that its identifiers can never collide with the ones
	of another mapping, and make sure the item type definition for that family exists in the catalog
- A template may write into its payload, for example with `set`: every mapping renders its own copy
	of the payload, so the write is never seen by the other items produced out of the same resource

## Authentication

`connections.credentials` selects the identity the source reads Azure as. This identity is used for
reading data from the REST APIs, so it needs the read permissions on the resources you want to
import. With the `azure-identity` method of `eventHub` or `checkpointStore`, the same identity is used
to receive data from the configured EventHub and to manage objects inside the StorageAccount blob
storage.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `authMethod` | string | when `credentials` is present | `default`, `client-secret`, `client-certificate`, `workload-identity` or `managed-identity`. |
| `parameters.tenant-id` | string | with `client-secret`, `client-certificate` and `workload-identity` | The Microsoft Entra tenant of the service principal or of the workload identity. |
| `parameters.client-id` | string | with `client-secret`, `client-certificate` and `workload-identity` | The client ID of the service principal or of the workload identity; with `managed-identity`, the optional client ID of a user-assigned identity. |
| `parameters.token-file` | absolute path | with `workload-identity` | The file holding the federated token of the workload identity. |
| `parameters.resource-id` | string | no | The resource ID of a user-assigned identity. `managed-identity` only, and not together with `client-id`. |
| `secrets.client-secret` | secret | with `client-secret` | The client secret of the service principal. |
| `secrets.certificate` | secret | with `client-certificate` | The PEM certificate of the service principal followed by its unencrypted RSA private key. |

The fields are relative to `connections.credentials`. A field of another method is an error.

### Default Credential Chain

Without `credentials`, or with `"authMethod": "default"`, the source uses the
[`DefaultAzureCredential` chain of authentication], which reads the `AZURE_*` environment variables of
the Azure SDK, such as `AZURE_TENANT_ID`, `AZURE_CLIENT_ID` and `AZURE_CLIENT_SECRET`, and then tries
workload identity, managed identity and the developer tools in turn.

```json
"credentials": {
  "authMethod": "default"
}
```

### Client Secret

```json
"credentials": {
  "authMethod": "client-secret",
  "parameters": {
    "tenant-id": "11111111-1111-1111-1111-111111111111",
    "client-id": "22222222-2222-2222-2222-222222222222"
  },
  "secrets": {
    "client-secret": {"type": "env", "key": "AZURE_CLIENT_SECRET"}
  }
}
```

### Client Certificate

The secret holds the PEM certificate followed by its unencrypted RSA private key, usually a mounted
file. PKCS#12 files, encrypted keys and EC keys are refused.

```json
"credentials": {
  "authMethod": "client-certificate",
  "parameters": {
    "tenant-id": "11111111-1111-1111-1111-111111111111",
    "client-id": "22222222-2222-2222-2222-222222222222"
  },
  "secrets": {
    "certificate": {"type": "file", "path": "/etc/ibdm/secrets/azure-client.pem"}
  }
}
```

### Workload Identity

On a Kubernetes cluster with Microsoft Entra Workload ID, the federated token is the file the
workload identity webhook mounts into the pod. `ibdm` reads it when it requests a token, so the
platform can rotate it.

```json
"credentials": {
  "authMethod": "workload-identity",
  "parameters": {
    "tenant-id": "11111111-1111-1111-1111-111111111111",
    "client-id": "22222222-2222-2222-2222-222222222222",
    "token-file": "/var/run/secrets/azure/tokens/azure-identity-token"
  }
}
```

### Managed Identity

Without parameters, the system-assigned managed identity of the host is used. Set `client-id` or
`resource-id` to use a user-assigned identity:

```json
"credentials": {
  "authMethod": "managed-identity",
  "parameters": {
    "client-id": "33333333-3333-3333-3333-333333333333"
  }
}
```

The Azure SDK still reads a few environment variables by itself, whatever the method, such as
`AZURE_AUTHORITY_HOST` for a sovereign cloud.

[`DefaultAzureCredential` chain of authentication]: https://learn.microsoft.com/en-gb/azure/developer/go/sdk/authentication/credential-chains#defaultazurecredential-overview
[Naming rules and restrictions for Azure resources]: https://learn.microsoft.com/en-us/azure/azure-resource-manager/management/resource-name-rules
