# Microsoft Azure Devops Integration

The Microsoft Azure Devops Integration of `ibdm` can work in two modes:

- receiving webhooks events
- getting resources via REST APIs

## Running the Integration

Write a [configuration document](../reference/30_configuration.md) with the `source` block described
in [Configurations](#configurations). The [example](#example) selects every internal mapping shipped
for the integration; to choose which of them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md). To run `ibdm` in a
container, see [Container Image](./010_installation.md#container-image).

If you want to start a new integration with the webhook listener you can run the following
command:

```sh
ibdm run --config config.json
```

if you want to start a REST API sync process run this instead:

```sh
ibdm sync --config config.json
```

### Failures During a Sync

The sync reads every selected type, repositories and teams, with its own paged request.
A failure while reading a type is logged and does not stop the other type; the failures are
reported when the sync ends, and `ibdm sync` exits with a non-zero code.

An error answer of the API, for example the `401` of an expired personal access token, is such a
failure: the log and the error carry its status and the message of the API.
A page that cannot be read ends its type: the items of the earlier pages are kept, and the later
pages are not read.

## Internal Mappings and Their Dependencies

`ibdm mappings list azure-devops` prints the internal mappings of this integration. Select them with
`mappings.include`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) |
| --- | --- | --- |
| `gitrepositories` | yes | yes, on the events listed in its `extra.eventNames`: `git.repo.created`, `git.repo.renamed`, `git.repo.deleted` |
| `teams` | yes | no, it lists no `eventNames` |

The two mappings are independent: the sync reads each selected type on its own, and a webhook event
reaches every selected mapping whose `eventNames` list it. No internal mapping creates relationships
to another one.

## Configurations

The `source` block of the configuration document configures the integration. The fields below are
relative to `source`; the `mappings`, `destination`, `server` and `log` blocks are described in the
[Configuration Document reference](../reference/30_configuration.md). If you configured an earlier
version with environment variables, see [Upgrading to v0.21.0](./005_upgrading-to-v0.21.0.md).

| Field | Type | Default | Required | Description |
| --- | --- | --- | --- | --- |
| `type` | string | | always | `azure-devops`. |
| `connection.authMethod` | string | | always | `pat`: a personal access token. |
| `connection.parameters.organization-url` | URL | | in sync mode | The URL of the organization, such as `https://dev.azure.com/my-org` or `https://my-org.visualstudio.com`, or of a collection of Azure DevOps Server, such as `https://devops.example.com/tfs/DefaultCollection`. Request paths starting at `/_apis` are appended to it, so a URL that already includes `_apis` is an error, and so is `https://dev.azure.com` without the organization. |
| `connection.secrets.personal-token` | secret | | in sync mode | A personal access token of a user in the organization: see [Authentication](#authentication). |
| `httpTimeout` | duration | `30s` | no | The timeout of every request to the REST API, such as `30s` or `1m`. Must be positive. |
| `webhook.path` | string | `/azure-devops/webhook` | no | The path where the webhook handler is exposed. Must start with `/`. |
| `webhook.user` | string | | no | The user name of the basic authentication of the deliveries. Cannot be empty. |
| `webhook.password` | secret | | in run mode, when `user` is set | The password of the basic authentication of the deliveries. |

A secret is a reference to an environment variable, `{"type": "env", "key": "<variable>"}`, or to a
file, `{"type": "file", "path": "<absolute path>"}`. It can also be the value itself, which run mode
logs as a warning. The `connection` block also accepts `id`, `name`, `title`, `description` and
`template`, which `ibdm` ignores.

The connection is only used in sync mode: a document used only by `ibdm run` needs no more than
`"connection": {"authMethod": "pat"}`. The `webhook` block is only used in run mode.

When neither `webhook.user` nor `webhook.password` is set, the webhook accepts requests without
authentication. Set both, and configure the same basic authentication credentials in the Azure
DevOps service hook during the webhook registration. A `password` set without `user` must be sent
with an empty user name.

### Example

A document that syncs the repositories and teams of the `my-org` organization and, in run mode,
receives the service hooks with basic authentication:

```json
{
  "version": 1,
  "source": {
    "type": "azure-devops",
    "connection": {
      "authMethod": "pat",
      "parameters": {
        "organization-url": "https://dev.azure.com/my-org"
      },
      "secrets": {
        "personal-token": {"type": "env", "key": "AZURE_DEVOPS_PERSONAL_TOKEN"}
      }
    },
    "webhook": {
      "user": "ibdm",
      "password": {"type": "env", "key": "AZURE_DEVOPS_WEBHOOK_PASSWORD"}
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
      "clientId": "ibdm-azure-devops",
      "clientSecret": {"type": "env", "key": "CATALOG_CLIENT_SECRET"}
    }
  }
}
```

### Resources

For now the source can access the following resources with the eventual webhook that can be registered for them:

- [repositories](https://learn.microsoft.com/en-us/rest/api/azure/devops/git/repositories/list?view=azure-devops-rest-7.1&tabs=HTTP#gitrepository)  
	webhook supported
	- [`git.repo.created`](https://learn.microsoft.com/en-us/azure/devops/service-hooks/events?view=azure-devops#repository-created)
	- [`git.repo.renamed`](https://learn.microsoft.com/en-us/azure/devops/service-hooks/events?view=azure-devops#repository-renamed)
	- [`git.repo.deleted`](https://learn.microsoft.com/en-us/azure/devops/service-hooks/events?view=azure-devops#repository-deleted)
- [teams](https://learn.microsoft.com/en-us/rest/api/azure/devops/core/teams/get-all-teams?view=azure-devops-rest-7.1&tabs=HTTP#webapiteam)

## Authentication

The source is using a personal access token for sending all the request to the Microsoft Azure
Devops REST API. The permission that the PAT must have is to read the resources that you intend
to access.
