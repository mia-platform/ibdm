# Google Cloud Platform Integration

The Google Cloud Platform Integration of `ibdm` can work in two modes:

- subscribing to a PubSub that is receiving events from a GCP Cloud Asset Feed
- getting resources via the Cloud Asset REST APIs

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configuration](#configuration). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

If you want to start a new integration with the PubSub subscription you can run the following
command:

```sh
ibdm run --config config.json
```

if you want to start a Cloud Asset sync process run this instead:

```sh
ibdm sync --config config.json
```

## Internal Mappings and Their Dependencies

`ibdm mappings list gcp` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

Every internal mapping is selected on its own. The sync asks the Cloud Asset API for exactly the asset types
of the selected mappings, in one request, and the Pub/Sub stream keeps only the events of those asset
types.

Some mappings also create relationships to the items of other mappings, described in
[Relationships](#relationships). The Catalog accepts a relationship even when the item at its other end does
not exist, so select all the mappings of a relationship to be able to navigate it.

## Relationships

The mappings below create `relationships` items next to their own item. Each relationship is created with the
item it is declared in and is deleted together with it (`deletePolicy: cascade`).

| Mapping | Relationship | Type | Built from |
| --- | --- | --- | --- |
| `clusters` | `Cluster` → `Network` | `dependency` | `networkConfig.network` of the cluster |
| `routers` | `Router` → `Network` | `part-of` | `network` of the router |
| `addresses` | `Router` → `Address` | `dependency` | the router in the `users` of the address |
| `addresses` | `ComputeInstance` → `Address` | `dependency` | the instance in the `users` of the address |
| `disks` | `Disk` → `ComputeInstance` | `dependency` | the instance in the `users` of the disk |
| `snapshots` | `Snapshot` → `Disk` | `dependency` | `sourceDisk` of the snapshot |
| `dnsrecordsets` | `DnsRecordSet` → `DnsZone` | `part-of` | the zone in the asset name of the record set |

### Finding the outbound NAT IPs of a cluster

The outbound IPs of a GKE cluster are the ones of the Cloud NAT gateways of its VPC network, in the region of the
cluster. Select the `clusters`, `routers` and `addresses` mappings together with `networks`, then navigate:

1. from the `Cluster` to its `Network`;
1. from the `Network` to the `Router` items that are part of it, and keep the ones whose `spec.location` is the
   region of the cluster (`spec.location` of the cluster);
1. from each `Router` to the `Address` items it depends on: they are the NAT IPs, whether they were reserved by
   you (`MANUAL_ONLY` NAT) or allocated by Google Cloud (`AUTO_ONLY` NAT, `spec.purpose` is `nat_auto`).

`spec.nats` of the router tells which NAT gateways it hosts, how they allocate IPs and which subnetworks they
translate.

### DNS records

The `dnsrecordsets` mapping brings every record set of every Cloud DNS managed zone, `NS` and `SOA` included, and
relates it to its zone. The mapping writes two items for each record set, the record set and its relationship, and
a zone can hold hundreds of record sets, so expect a large number of items when you select it. A record set is
identified by a hash of its asset name, because DNS names can hold characters an identifier cannot, and shown with
its DNS name.

### Snapshots, disks and virtual machines

Select the `snapshots`, `disks` and `computeinstances` mappings together to go from a snapshot to the virtual
machine that owns the disk it was taken from: a `Snapshot` depends on its `Disk`, which depends on the
`ComputeInstance` using it. A disk that is not attached to any instance has no relationship to a virtual machine,
and neither has a snapshot whose source disk was deleted or is not a disk of a project in scope. Snapshots made by
a snapshot schedule are included, with `spec.autoCreated` set, and can be numerous.

### Limitations

- The path goes through the VPC network, not through the exact cluster: a network with routers in several
  regions returns all of them, and the region of the cluster has to be used to select the right ones. A NAT that
  translates only some subnetworks (`LIST_OF_SUBNETWORKS`) is not related to the clusters of the other subnetworks.
- When the address has several routers or several instances in its `users`, or the disk several instances, only the first of each kind is related.
- A network of a Shared VPC is referenced with the project the network belongs to, which can differ from the one
  of the cluster.
- A relationship is deleted only when the item it is declared in is deleted, which `ibdm run` receives as a
  deletion event. `ibdm sync` never deletes, and a change that detaches an address from a router, without deleting
  the address, leaves the previous relationship in place.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `gcp`. |
| `connection.authMethod` | string | `default` | when `connection` is present | `default`, `service-account-key`, `external-account` or `impersonation`: see [Authentication](#authentication). |
| `connection.parameters.config-file` | absolute path | | with `external-account` | The path of the external account configuration file of workload identity federation, whose `type` is `external_account`. |
| `connection.parameters.target-service-account` | string | | with `impersonation` | The email address of the service account to impersonate. |
| `connection.parameters.delegates` | array of strings | | no | The email addresses of the service accounts of the delegation chain, from the base identity to the target service account. `impersonation` only. |
| `connection.parameters.scopes` | array of strings | `["https://www.googleapis.com/auth/cloud-platform"]` | no | The OAuth 2.0 scopes of the impersonated credentials. `impersonation` only. |
| `connection.secrets.service-account-key` | secret | | with `service-account-key` | The content of the JSON key of a service account, not its path: usually a file reference. Optional base identity of `impersonation`. |
| `syncParent` | string | | in sync mode | The organization, folder or project where the resources to sync are located: `organizations/[organization-number]`, `folders/[folder-number]`, `projects/[project-id]` or `projects/[project-number]`. |
| `pubsub.project` | string | | in run mode | The project where the PubSub subscription is located. |
| `pubsub.subscription` | string | | in run mode | The name of the subscription the source connects to, without its project. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

Only `syncParent` is needed to get data through the Cloud Asset API, and only the `pubsub` block to
get data through PubSub. A document used by both `ibdm sync` and `ibdm run` sets all three:
`ibdm config validate` reports the missing ones as warnings that name the mode needing them.

### Example

A document that syncs the assets of a folder and, in run mode, reads the asset changes from a
subscription, as a service account whose key is mounted as a file:

```json
{
  "version": 1,
  "source": {
    "type": "gcp",
    "connection": {
      "authMethod": "service-account-key",
      "secrets": {
        "service-account-key": {"type": "file", "path": "/etc/ibdm/secrets/gcp-key.json"}
      }
    },
    "syncParent": "folders/123456789012",
    "pubsub": {
      "project": "my-org-inventory",
      "subscription": "ibdm-asset-feed"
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
      "clientId": "ibdm-gcp",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

## Authentication

The `connection` block selects the identity the source reads Google Cloud as, for both the Cloud
Asset API and PubSub. A field of another method is an error.

### Application Default Credentials

Without `connection`, or with `"authMethod": "default"`, the source authenticates through the
[Application Default Credentials]: the attached service account of the machine or the workload
identity of the pod, or the key file at the path set in the `GOOGLE_APPLICATION_CREDENTIALS`
environment variable, which the Google Cloud client libraries read by themselves.

```json
"connection": {
  "authMethod": "default"
}
```

### Service Account Key

`service-account-key` uses the JSON key of a service account. The secret is the content of the key,
so reference the key file with `{"type": "file"}`:

```json
"connection": {
  "authMethod": "service-account-key",
  "secrets": {
    "service-account-key": {"type": "file", "path": "/etc/ibdm/secrets/gcp-key.json"}
  }
}
```

### Workload Identity Federation

`external-account` uses an external account configuration file, generated by Google Cloud for
workload identity federation. `ibdm` reads and checks the file when it loads the document:

```json
"connection": {
  "authMethod": "external-account",
  "parameters": {
    "config-file": "/etc/ibdm/gcp/credential-configuration.json"
  }
}
```

### Impersonation

`impersonation` impersonates `target-service-account`, with the `service-account-key` secret as base
identity when given, or else with the Application Default Credentials. The base identity needs the
Service Account Token Creator role on the target service account, or on each service account of
`delegates`:

```json
"connection": {
  "authMethod": "impersonation",
  "parameters": {
    "target-service-account": "ibdm-reader@my-org-inventory.iam.gserviceaccount.com"
  }
}
```

[Application Default Credentials]: https://docs.cloud.google.com/docs/authentication/application-default-credentials
