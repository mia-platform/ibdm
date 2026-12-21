# Kubernetes Source

The Kubernetes source connects IBDM to the API server of a [Kubernetes](https://kubernetes.io/) cluster to
synchronise the cluster, its namespaces, workloads, services, network policies, Helm releases, Traefik ingress
routes and cert-manager certificates into the Mia-Platform Catalog. It supports both a one-off sync and a
long-running watch that streams every change as it happens.

The source only ever **reads** from the cluster: it uses `list`, `get` and `watch` calls and never creates, updates or
deletes any Kubernetes object.

One IBDM instance monitors one cluster. To monitor several clusters, run one instance per cluster, each with its own
connection settings.

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configuration](#configuration). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

### Sync

```bash
ibdm sync --config config.json
```

Performs a one-off synchronisation: lists every resource of the selected types and exits. Use it for an initial
load, for scheduled runs, or for trying a mapping with the [`stdout` destination](./020_destinations.md#standard-output).

### Run (Watch)

```bash
ibdm run --config config.json
```

Starts a long-running process that watches the cluster. It first sends everything that already exists, like a sync, and
then sends every creation, change and deletion as it happens. See [Sync and Watch Behaviour](#sync-and-watch-behaviour).

## Internal Mappings and Their Dependencies

`ibdm mappings list k8s` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Run (watch) | Its relationships point at |
| --- | --- | --- | --- |
| `clusters` | yes | yes | the Console `Cluster` item (see [Cluster Identity and the Console Link](#cluster-identity-and-the-console-link)) |
| `namespaces` | yes | yes | `clusters` |
| `deployments`, `statefulsets`, `daemonsets`, `services`, `networkpolicies`, `helmreleases`, `ingressroutes`, `certificates`, `pods` | yes | yes | `namespaces` |
| `ingressroute-service-relationships` | yes | yes | `ingressroutes`, `services` |
| `workload-helmrelease-relationships` | yes | yes | `deployments`, `statefulsets`, `daemonsets`, `helmreleases` |
| `service-workload-relationships` | yes | yes | `services`, `deployments`, `statefulsets`, `daemonsets` |
| `pod-owner-relationships` | yes | yes | `pods`, `deployments`, `statefulsets`, `daemonsets` |

Every mapping reads the Kubernetes objects it needs on its own, so any selection works: a
relationship mapping selected alone still lists the objects it is derived from, without writing
them. Selecting a resource mapping together with a relationship mapping derived from it lists those
objects twice during a sync.

A relationship points at an item only through its identifier, so it points at nothing when the
mapping of the item at the other end is not selected: for example, `pods` without `namespaces`
creates relationships towards namespace items that do not exist, and `pod-owner-relationships`
without `pods` creates relationships from pod items that do not exist. The Catalog accepts such
relationships without error.

The four `…-relationships` mappings write the generic relationship item type,
`mia-platform.eu/v1` `relationships`, like the relationships of the other mappings: selecting
several of them needs no `mappings.allowSharedItemTypes`.

## Configuration

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

The source connects to the cluster with one of three authentication methods, selected by
`connection.authMethod`. The connection is used in both sync and run modes.

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `k8s`. |
| `connection.authMethod` | string | | always | `service-account-token`, `kubeconfig` or `in-cluster`. |
| `connection.parameters.cluster-name` | string | host of the API server | no | Name given to the `cluster` item. For every method. |
| `connection.parameters.api-server` | URL | | with `service-account-token` | URL of the API server, for example `https://203.0.113.10`. Must be an `http` or `https` URL without user information, query or fragment. It is used as written, and is part of the identifier of every item: see [Cluster Identity](#cluster-identity-and-the-console-link). |
| `connection.parameters.insecure-skip-verify` | boolean | `false` | no | Skips the verification of the API server certificate. For local tests only. `service-account-token` only, and not together with `ca-cert`. |
| `connection.parameters.context` | string | current context | no | Context of the kubeconfig to use. `kubeconfig` only. |
| `connection.secrets.bearer-token` | secret | | with `service-account-token` | ServiceAccount token used to authenticate. |
| `connection.secrets.ca-cert` | secret | system trust store | no | The PEM certificate, or bundle of certificates, of the certificate authority of the API server, as text: not base64. Usually a file reference to a mounted `ca.crt`. `service-account-token` only. |
| `connection.secrets.kubeconfig` | secret | | with `kubeconfig` | The content of a kubeconfig, not its path: usually a file reference. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. `ca-cert` is not secret, but it is written as a secret so that it can be read
from a mounted file. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

A field of another method is an error. Every request to the API server has a timeout of 30 seconds,
and lists are read in pages of 500 objects.

### Service Account Token (Recommended)

IBDM connects to `api-server` with a ServiceAccount bearer token, and preferably verifies the API
server certificate with `ca-cert`. See [Preparing the Cluster](#preparing-the-cluster) for how to
create the ServiceAccount and read its token and certificate authority.

```json
"connection": {
  "authMethod": "service-account-token",
  "parameters": {
    "api-server": "https://k8s.example.com:6443",
    "cluster-name": "production"
  },
  "secrets": {
    "bearer-token": {"type": "env", "key": "K8S_BEARER_TOKEN"},
    "ca-cert": {"type": "file", "path": "/etc/ibdm/secrets/ca.crt"}
  }
}
```

The recommended form of `ca-cert` is a reference to the `ca.crt` file of the cluster, mounted in
the container. `ca-cert` can also be the PEM text itself, written as a JSON string with its line
breaks as `\n`, such as `"ca-cert": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"`;
run mode then logs the warning of a secret written as a value.

### In-Cluster

When IBDM runs in a pod of the cluster it reads, `in-cluster` connects as the ServiceAccount of its
pod: it uses the address of the API server that Kubernetes sets in the environment of the pod, and
the token and certificate authority it mounts into it. It takes no parameter other than
`cluster-name`, and no secret:

```json
"connection": {
  "authMethod": "in-cluster",
  "parameters": {
    "cluster-name": "production"
  }
}
```

Give the pod the ServiceAccount of [Preparing the Cluster](#preparing-the-cluster) with
`serviceAccountName: ibdm-k8s-reader`, and do not disable the mount of its token. Outside a pod,
`ibdm run` and `ibdm sync` fail to start with `in-cluster configuration not available`;
`ibdm config validate` does not check it. The address Kubernetes sets is the in-cluster address of the
API server, which rarely matches the one registered in the Console: see
[Cluster Identity](#cluster-identity-and-the-console-link).

IBDM reads the mounted token again as the kubelet renews it, so `ibdm run` keeps working when it
rotates.

### Kubeconfig

IBDM loads the connection from the content of a kubeconfig, usually a file mounted in the container
and referenced with `{"type": "file"}`. `context` picks a context other than the current one.

```json
"connection": {
  "authMethod": "kubeconfig",
  "parameters": {
    "context": "production"
  },
  "secrets": {
    "kubeconfig": {"type": "file", "path": "/etc/ibdm/secrets/kubeconfig"}
  }
}
```

A kubeconfig whose users run a command (`exec`) or an authentication plugin (`auth-provider`) is
refused, in any of its users and not only the one of the selected context: IBDM never runs a command
to get its credentials. This excludes the kubeconfig files that cloud providers and OIDC logins generate,
such as the ones of EKS, GKE and AKS. Use `service-account-token` for those clusters, with a
ServiceAccount created as described in [Preparing the Cluster](#preparing-the-cluster), or a
kubeconfig whose user holds a token or a client certificate. Relative file paths inside the
kubeconfig, such as a `certificate-authority` file, are resolved against the working directory of
IBDM.

Kubeconfig mode uses the credentials of whoever created the kubeconfig, so it is better suited to trying the source
than to production.

### Example

A document for a cluster reached with a ServiceAccount token. The token and the certificate
authority are files mounted in the container.

```json
{
  "version": 1,
  "source": {
    "type": "k8s",
    "connection": {
      "authMethod": "service-account-token",
      "parameters": {
        "api-server": "https://k8s.example.com:6443",
        "cluster-name": "production"
      },
      "secrets": {
        "bearer-token": {"type": "file", "path": "/etc/ibdm/secrets/k8s-token"},
        "ca-cert": {"type": "file", "path": "/etc/ibdm/secrets/ca.crt"}
      }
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
      "clientId": "ibdm-k8s",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

## Preparing the Cluster

IBDM needs a ServiceAccount with read-only access to the resources you want to synchronise, and a token for it.

### Read-Only Access

Apply the following manifest on the cluster to create the ServiceAccount and a read-only ClusterRole:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ibdm-k8s-reader
  namespace: default
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: ibdm-k8s-reader
rules:
  - apiGroups: [""]
    resources: ["namespaces", "nodes", "services", "pods"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["apps"]
    resources: ["deployments", "statefulsets", "daemonsets"]
    verbs: ["get", "list", "watch"]
  - apiGroups: [""]
    resources: ["secrets"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["networking.k8s.io"]
    resources: ["networkpolicies"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["traefik.io"]
    resources: ["ingressroutes"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["cert-manager.io"]
    resources: ["certificates"]
    verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: ibdm-k8s-reader
subjects:
  - kind: ServiceAccount
    name: ibdm-k8s-reader
    namespace: default
roleRef:
  kind: ClusterRole
  name: ibdm-k8s-reader
  apiGroup: rbac.authorization.k8s.io
```

Grant only what you need: each resource is only used by the data types that read it, so you can drop the rules of the
types you do not synchronise. The `watch` verb is only needed by `ibdm run`.

> [!WARNING]
> The `secrets` rule is needed only by the `helmrelease` type, which reads the Secrets where Helm stores its releases.
> Kubernetes cannot restrict a role to Secrets with a given label, so this rule gives the ServiceAccount read access to
> **every Secret in the cluster**, even though IBDM only requests the ones labelled `owner=helm`. If this is not
> acceptable for the cluster, remove the rule and do not use the `helmrelease` type.

A resource whose definition is not installed on the cluster (Traefik ingress routes or cert-manager certificates) is
skipped without error, so granting the rule for it is harmless.

### Creating a Long-Lived Token

For anything that runs continuously, use a token that does not expire. Create a Secret of type
`kubernetes.io/service-account-token` for the ServiceAccount:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: ibdm-k8s-reader-token
  namespace: default
  annotations:
    kubernetes.io/service-account.name: ibdm-k8s-reader
type: kubernetes.io/service-account-token
```

Kubernetes fills the Secret with the token and the certificate authority of the cluster. Read them, and the API server
address, with:

```bash
# connection.secrets.bearer-token
kubectl -n default get secret ibdm-k8s-reader-token -o jsonpath='{.data.token}' | base64 -d

# connection.secrets.ca-cert, as a PEM file
kubectl -n default get secret ibdm-k8s-reader-token -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt

# connection.parameters.api-server
kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}'
```

Store the token in a secret manager or in a Kubernetes Secret of the cluster where IBDM runs, and give it to IBDM as an
environment variable or a mounted file, referenced from `connection.secrets.bearer-token`. Never keep it in a file of a
repository. Mount `ca.crt` next to it and reference it from `connection.secrets.ca-cert`.

> [!NOTE]
> To write `ca-cert` in the document instead, `jq -Rs . ca.crt` prints the PEM text as a JSON string ready to paste.

The token is read once, when IBDM starts. This is enough for a token that does not expire.

**Rotating the token**: create a second Secret, update the token IBDM reads and restart IBDM, then delete the old Secret.

**Revoking the token**: delete the Secret. The token stops working immediately.

> [!NOTE]
> Short-lived tokens (`kubectl create token ibdm-k8s-reader --duration=1h`) are fine for a one-off `ibdm sync` or for
> trying the source, but `ibdm run` does not reload its token: it starts failing with authentication errors when the
> token expires.

## Supported Data Types

A type is only synchronised when a mapping for it is selected: an internal mapping listed in
`mappings.include`, or your own mapping listed in `mappings.files`. `ibdm mappings show k8s <name>` prints
an internal mapping, as a starting point for your own.

| Internal mapping | Type | Item kind | Sync | Run |
| --- | --- | --- | --- | --- |
| `clusters` | `cluster` | `K8sCluster` | ✅ | ✅ |
| `namespaces` | `namespace` | `K8sNamespace` | ✅ | ✅ |
| `deployments` | `deployment` | `K8sDeployment` | ✅ | ✅ |
| `statefulsets` | `statefulset` | `K8sStatefulSet` | ✅ | ✅ |
| `daemonsets` | `daemonset` | `K8sDaemonSet` | ✅ | ✅ |
| `services` | `service` | `K8sService` | ✅ | ✅ |
| `networkpolicies` | `networkpolicy` | `K8sNetworkPolicy` | ✅ | ✅ |
| `helmreleases` | `helmrelease` | `K8sHelmRelease` | ✅ | ✅ |
| `ingressroutes` | `ingressroute` | `TraefikIngressRoute` | ✅ | ✅ |
| `certificates` | `certificate` | `K8sCertificate` | ✅ | ✅ |
| `pods` | `pod` | `K8sPod` | ✅ | ✅ |

Every item type has to be registered in the Catalog before IBDM sends items of that type.

### What Each Type Carries

| Type | Main fields |
| --- | --- |
| `cluster` | `name`, `nodeCount`, `totalCPUCores`, and `nodes`: the list of nodes with `name`, `kubeletVersion`, `osImage`, `kernelVersion`, `architecture`, `cpuCapacity` and `taints`. |
| `namespace` | `name`, `labels`. |
| `deployment`, `statefulset`, `daemonset` | `name`, `namespace`, `labels`, `replicas` (not for daemonsets), `containers` with `name`, `image` and `resources` (`requests` and `limits` as raw Kubernetes quantities), `initContainers` with `name` and `image`. |
| `service` | `name`, `namespace`, `labels`, `type`, `clusterIPs`, `ports`, `loadBalancer` addresses, `externalIPs`, `externalName`, `selector`. |
| `networkpolicy` | `name`, `namespace`, `labels`, `podSelector`, the effective `policyTypes`, and the full `ingress` and `egress` rules with their peers and ports. |
| `helmrelease` | `name`, `namespace`, `revision`, `status`, `chartName`, `chartVersion`, `appVersion`, `firstDeployed`, `lastDeployed`. The release values are never read. |
| `ingressroute` | `name`, `namespace`, `labels`, `entryPoints`, `routes` with their match rule, services and middlewares, and the `tls` settings. |
| `certificate` | `name`, `namespace`, `labels`, `dnsNames`, `issuer`, `status` and `statusReason` of the `Ready` condition, `renewalTime`, `notAfter`. |
| `pod` | `name`, `namespace`, `labels`, `annotations`, `owner`, `nodeName`, `phase`, `podIP`, `startTime`, `containers` with the running `imageID`, `resources` and `securityContext`, the service account, `volumes` (type and referenced name only), `tolerations`, `nodeSelector`, the host network flags and the pod security context. |

The internal mappings (`ibdm mappings show k8s <name>`) are the reference for the exact fields. Environment variables, Secret and volume contents are never
read into any item.

Pods that completed (phase `Succeeded`) are not synchronised, and fields that change
all the time, such as the readiness, the restart count and the container state, are not part of the item.

### Relationships

Every namespaced item is linked to its namespace with a `part-of` relationship, and every namespace is linked to the
cluster. The relationships that cannot be expressed inside the mapping of a single item have their own types, and
like every type they are synchronised only when their mapping is selected:

| Internal mapping | Type | Relationship |
| --- | --- | --- |
| `ingressroute-service-relationships` | `ingressRouteServiceRelationship` | `TraefikIngressRoute` `dependency` `K8sService`. Only Kubernetes `Service` targets are linked, and a route that points to a Traefik internal service (such as `api@internal`) gets no link. |
| `workload-helmrelease-relationships` | `workloadHelmReleaseRelationship` | Workload (`K8sDeployment`, `K8sStatefulSet` or `K8sDaemonSet`) `part-of` `K8sHelmRelease`, from the `meta.helm.sh/release-name` and `meta.helm.sh/release-namespace` annotations that Helm adds to the objects it creates. |
| `service-workload-relationships` | `serviceWorkloadRelationship` | `K8sService` `dependency` workload (`K8sDeployment`, `K8sStatefulSet` or `K8sDaemonSet`), when the selector of the service matches the pod template labels of the workload in the same namespace. |
| `pod-owner-relationships` | `podOwnerRelationship` | `K8sPod` `part-of` the `K8sDeployment`, `K8sStatefulSet` or `K8sDaemonSet` that owns it. Pods owned by anything else, such as a Job, are not linked. |

These links connect items by identifier, so they only resolve to something when the item types on both ends are
synchronised too.

## Cluster Identity and the Console Link

The items of a cluster get their identifiers from the address of the API server, without the `https://` prefix: the
`api-server` parameter with `service-account-token`, the `server` of the selected cluster with `kubeconfig`, and the
address Kubernetes sets in the pod with `in-cluster`. In particular, the `cluster` item also creates a `dependency` relationship from the Mia-Platform Console
`Cluster` item to the Kubernetes one, computing the identifier of the Console item from the same address.

For that relationship to point to a real item, that address must be **exactly** the connection URL registered for the
cluster in the Console, without `https://`. A different spelling, such as a host name instead of an IP address, or an
address with a port (`…:443`) when the Console has none, produces a different identifier: the synchronisation still
works, but the link points to nothing.

The same address is part of every identifier, so changing it creates new items instead of updating the existing ones.

## Sync and Watch Behaviour

### Sync

A sync lists every requested type in pages. A failure while reading one type is logged and does not stop the other
types, and the failures are reported when the sync ends. A type with no selected mapping is skipped, and a custom resource
that is not installed on the cluster is skipped with an informational log.

A sync only creates and updates items: it never removes the ones of objects that no longer exist. Use `ibdm run` to
keep the Catalog aligned with deletions.

### Run

`ibdm run` keeps one watch open for every requested type, and the first thing it sends is the full set of existing
objects. After that:

- Creating or changing an object sends an update, deleting it sends a deletion of the item and of its relationships.
- A change that does not alter any field of the item (for example a status change of a deployment) sends nothing.
- The `cluster` item is sent once at the start and again whenever the data of the nodes changes. It is never deleted.
- A Helm upgrade or rollback updates the release item, and does not delete it. A release is deleted only when it has
  no deployed revision left and Helm is not writing a new one, as happens when the release is uninstalled.
- A Pod that completes (phase `Succeeded`) is removed from the Catalog together with its relationships.
- Relationships that depend on both ends, such as the one between a service and its workloads, are recomputed when either
  side changes, adding the new links and removing the ones that no longer match.
- Connections that drop are re-established automatically. A watch that cannot start or sync is logged, and the other
  types keep working.

There is no periodic full resync: the watches are the only source of changes.

## Limitations

- Helm releases are read from Secrets (Helm 3 default). Releases stored in ConfigMaps and Helm 2 releases are not found.
- Only the `traefik.io` API group is supported for ingress routes. The legacy `traefik.containo.us` group is not.
- Services are linked to workloads through the pod template labels, not through the running pods, and a service without a
  selector gets no link. Selectors that depend on labels set at runtime on the pods are not matched.
- Nodes are part of the `cluster` item and do not have an item of their own.
- Init containers carry only their name and image, without resources.
- The cluster name is the host of the API server unless `connection.parameters.cluster-name` is set.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| `the server has asked for the client to provide credentials` | The token is wrong, expired, or belongs to another cluster. Check it with `curl -sk -H "Authorization: Bearer $TOKEN" "$API_SERVER/api/v1/namespaces"`, with the token and the `api-server` of the document. |
| `forbidden` errors for some types | The ServiceAccount lacks the rule for that resource. Add it to the ClusterRole. |
| `informer did not sync in time` | The cluster cannot be reached or is slow. It keeps retrying, so check the network between IBDM and the API server. |
| Nothing is printed for a type | No mapping for that type is selected (check the resolved-set log line at start), or its custom resource is not installed. |
| The Console link points to nothing | The address of the API server differs from the URL registered in the Console. See [Cluster Identity](#cluster-identity-and-the-console-link). |
| TLS errors | Set `ca-cert`, or use `"insecure-skip-verify": true` for tests only. |
| The cluster uses OIDC and token mode fails | The address may be an authentication proxy that rejects ServiceAccount tokens. Use the address of the API server itself. |

To see what IBDM would send without needing Catalog credentials, use the
[`stdout` destination](./020_destinations.md#standard-output), and set `"log": {"level": "trace"}` in the document for
detailed logs.
