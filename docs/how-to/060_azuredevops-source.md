# Microsoft Azure Devops Integration

The Microsoft Azure Devops Integration of `ibdm` can work in two modes:

- receiving webhooks events
- getting resources via REST APIs

## Commands

The commands below use every internal mapping shipped for the integration. To choose which of
them run, or to add your own mappings, see
[Internal and External Mappings](./015_internal-and-external-mappings.md).

Once you have the `ibdm` binary available the run of the integration is straightforward.

If you want to start a new integration with the webhook listener you can run the following
command:

```sh
ibdm run azure-devops --include-internal-mappings=all
```

if you want to start a REST API sync process run this instead:

```sh
ibdm sync azure-devops --include-internal-mappings=all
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
`--include-internal-mappings`, as described in
[Internal and External Mappings](./015_internal-and-external-mappings.md).

| Internal mapping | Sync | Webhook (`run`) |
| --- | --- | --- |
| `gitrepositories` | yes | yes, on the events listed in its `extra.eventNames`: `git.repo.created`, `git.repo.renamed`, `git.repo.deleted` |
| `teams` | yes | no, it lists no `eventNames` |

The two mappings are independent: the sync reads each selected type on its own, and a webhook event
reaches every selected mapping whose `eventNames` list it. No internal mapping creates relationships
to another one.

## Configurations

In addition to other environment variables the Microsoft Azure Devops source require these additional ones:

- `AZURE_DEVOPS_ORGANIZATION_URL`: the Microsoft Azure Devops organization url
- `AZURE_DEVOPS_PERSONAL_TOKEN`: a personal access token of a user in the organization
- `AZURE_DEVOPS_WEBHOOK_PATH`: the path where the webhook handler will be exposed, by default will be `/azure-devops/webhook`
- `AZURE_DEVOPS_WEBHOOK_USER`: the optional user for webhook authorization
- `AZURE_DEVOPS_WEBHOOK_PASSWORD`: the optional password for webhook authorization

The first two variables are used if you start the integration in sync mode using the REST APIs.
The other three are needed if you start the source for exposing a webhook for receiving events from
Microsoft Azure DevOps.

When neither `AZURE_DEVOPS_WEBHOOK_USER` nor `AZURE_DEVOPS_WEBHOOK_PASSWORD` is set, the webhook accepts
requests without authentication. Set both, and configure the same basic authentication credentials in
the Azure DevOps service hook.

If you set `AZURE_DEVOPS_WEBHOOK_USER` you need to also set `AZURE_DEVOPS_WEBHOOK_PASSWORD` and their
values must be the same set in the Azure DevOps dashboard during the webhook registration.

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
