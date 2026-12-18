# Internal and External Mappings

`ibdm` renders the data of an integration into Mia-Platform Catalog items through **mappings**. A
run can use two kinds of them:

- **Internal mappings** are shipped inside the `ibdm` binary, one set per integration. They write the
  system item types of the Mia-Platform Catalog, and they need no file to deploy.
- **External mappings** are files you write and list in `mappings.files`. They write item types of
  your own.

Both are chosen in the `mappings` block of the
[configuration document](../reference/30_configuration.md):

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `mappings.include` | array of strings | no internal mapping | The internal mappings to use, by name, or `["all"]` for every one of the integration. |
| `mappings.exclude` | array of strings | nothing excluded | Internal mappings removed from the ones `include` selects, by name. |
| `mappings.files` | array of absolute paths | no external mapping | External mapping files, or directories of mapping files. |
| `mappings.allowSharedItemTypes` | boolean | `false` | Start even when several mappings write the same item type: see [Mappings Sharing an Item Type](#mappings-sharing-an-item-type). |

The `mappings` block and each of its fields are optional, but a field that is present cannot be
empty: `include`, `exclude` and `files` hold at least one element, with no duplicates.

## Internal Mappings

List the internal mappings of an integration with:

```sh
ibdm mappings list console
```

Each name can be used in the two selection fields:

- `include` chooses the internal mappings to use: a list of names, or `["all"]` for every one of
  them. Without `include`, no internal mapping is used.
- `exclude` removes names from the ones included.

| `mappings` block | Internal mappings used |
| --- | --- |
| absent, or without `include` | none |
| `{"include": ["all"]}` | every internal mapping of `console` |
| `{"include": ["projects", "services"]}` | `projects` and `services` |
| `{"include": ["all"], "exclude": ["revisions"]}` | every one except `revisions` |
| `{"include": ["projects", "services"], "exclude": ["projects"]}` | `services` |
| `{"exclude": ["revisions"]}` | none, and a warning: exclusion alone selects nothing |

`run` and `sync` follow the same rules. When no mapping is selected at all, the command logs
`<integration>: no mappings selected, nothing to do` and exits without starting anything.

The following are errors:

- `"all"` together with other names, as in `["all", "projects"]`;
- `"all"` in `exclude`;
- a name that is not an internal mapping of the integration: the error lists the valid names;
- an empty name, or an empty list.

`ibdm config validate` reports the first two and the last one; the names are checked when `run` or
`sync` starts. Before any work begins, `ibdm` logs the internal and external mappings the run uses.

### Selections Depend on Each Other

Some internal mappings only produce items while another type is being fetched. For example,
GitLab pipelines are only fetched while the projects are walked, so
`"include": ["pipelines"]` alone produces nothing. Relationships between items can
also point at items of a mapping you did not select. The how-to page of each integration describes
its dependencies.

Excluding a mapping does not delete the items it already published: they stop being updated and
have to be removed by hand.

### Selection and `syncable`

`syncable` and the selection fields answer two different questions:

- `syncable: false` states a capability of the integration: a full sync cannot produce that mapping's
  items, so `sync` always skips it.
- The selection fields state what you want for this run.

Under `sync`, a non-syncable mapping reached through `all` is skipped and reported, while one named
explicitly in `include` is an error.

## External Mappings

External mappings are loaded from the files and directories listed in `mappings.files`, as absolute
paths. They are **always loaded in full** and **added** to the selected internal mappings:
`include` and `exclude` never narrow them.

External mappings only:

```json
"mappings": {
  "files": ["/etc/ibdm/mappings"]
}
```

Every internal mapping, plus the external ones:

```json
"mappings": {
  "include": ["all"],
  "files": ["/etc/ibdm/mappings", "/etc/ibdm/extra/teams.yaml"]
}
```

`include` and `exclude` only know internal names. Listing the name of an external mapping in them
is an error that says so.

In a container, mount the mapping files, for example from a ConfigMap, at the paths `files` lists:
see [Container Image](./010_installation.md#container-image).

### Reserved Domains

An external mapping cannot write a system item type. It is refused when the group of its root
`apiVersion`, the part before the first `/`, is one of these domains, or a subdomain of one:

- `mia-platform.eu`
- `mia-care.io`
- `mia-fintech.io`

For example, `console.mia-platform.eu/v1` and `mia-platform.eu/v1` are refused. The error names the
file and, when an internal mapping of the same name exists, tells you to add its name to
`mappings.include` instead. `mia-platform-experimental.eu` is **not** reserved, and external mappings may write to it.

Only the root `apiVersion` is checked. An entry of `mappings.extra` may still create
`mia-platform.eu/v1` `relationships` items, because relationships are how items are linked.

### Names

Every mapping of a run, internal or external, needs a unique [`name`](../reference/10_mappings.md#name).
An external file named like a selected internal mapping, such as a copy of `projects.yaml`, stops the
start. Set a different `name:` in the file, rename the file, or leave the internal mapping out of the
selection.

### Mappings Sharing an Item Type

When two or more mappings of a run write the same item type, meaning the same `apiVersion` and
`itemFamily`, their items may overwrite each other whenever their identifiers overlap. `ibdm`
refuses to start in that case, and lists every shared item type with the mappings writing it.
Set `mappings.allowSharedItemTypes` to `true` to start anyway: every shared item type is then logged as a
warning. One mapping type writing several item types is always allowed, and so is the generic
relationship item type, `mia-platform.eu/v1` `relationships`, which several internal mappings write:
relationship identifiers cannot overlap across mappings relating different kinds of items.

### External Mappings on an Internal Type

An external mapping can render the same data as an internal mapping by declaring the same `type`.
Both mappings then render every payload of that type, each into its own item: see
[Fan-out](../explanation/10_mappings.md#fan-out).

The root `extra` of a mapping tells the integration how to fetch its data, such as the Azure or
GitHub `apiVersion`, or the Azure DevOps `eventNames`. When your mapping declares a different
`extra` from the internal mapping of its type, the integration fetches the data a second time, the
way your mapping asks, and logs a warning when it starts. Reuse the internal mapping's `extra`
unless you need data fetched differently: see it with `ibdm mappings list` and the
[list of internal mappings](../reference/20_internal-mappings.md).

## Migrating From Mapping Files

Earlier versions of `ibdm` shipped their mappings as files under `docs/mappings/`. Those files are
now internal mappings, and loading a copy of one is refused because of its reserved domain.

| Before | Now |
| --- | --- |
| every shipped mapping file of an integration | `"mappings": {"include": ["all"]}` |
| one shipped mapping file, such as `projects.yaml` of GitLab | `"mappings": {"include": ["projects"]}` |
| a modified copy of a shipped file | move it to your own domain and list it in `mappings.files`, or use the internal mapping |
| a mounted or baked-in mapping directory | not needed for the internal mappings: remove the mount |

The shipped mapping files are still published with every release as `default-itds-mappings.tar.gz`,
as a starting point for your own mappings.
