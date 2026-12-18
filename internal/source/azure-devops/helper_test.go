// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

// testMappingName names the single mapping a test registers for a type, reproducing the
// one-extra-per-type configuration sources received before extras were grouped by mapping.
const testMappingName = "my-mapping"

const (
	repoCreatedPayload = `{
	"subscriptionId": "00000000-0000-0000-0000-000000000004",
	"notificationId": 6,
	"id": "00000000-0000-0000-0000-000000000001",
	"eventType": "git.repo.created",
	"publisherId": "tfs",
	"message": null,
	"detailedMessage": null,
	"resource": {
		"repository": {
			"id": "00000000-0000-0000-0000-000000000002",
			"name": "Fabrikam-Fiber-Git",
			"url": "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/git/repositories/00000000-0000-0000-0000-000000000002",
			"project": {
				"id": "00000000-0000-0000-0000-000000000003",
				"name": "Fabrikam-Fiber-Git",
				"url": "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/projects/00000000-0000-0000-0000-000000000003",
				"state": "wellFormed",
				"revision": 11,
				"visibility": "private",
				"lastUpdateTime": "2024-01-01T11:47:33.561308+00:00"
			},
			"defaultBranch": "refs/heads/master",
			"size": 728,
			"remoteUrl": "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_git/Fabrikam-Fiber-Git",
			"sshUrl": "ssh://git@ssh.fabrikam-fiber-inc.visualstudio.com/v3/DefaultCollection/Fabrikam-Fiber-Git",
			"isDisabled": false
		},
		"initiatedBy": {
			"displayName": "Ivan Yurev",
			"id": "00000000-0000-0000-0000-000000000007",
			"uniqueName": "user@fabrikamfiber.com"
		},
		"utcTimestamp": "2022-12-12T12:34:56.5498459Z"
	},
	"resourceVersion": "1.0-preview.1",
	"resourceContainers": {
		"collection": {
			"id": "00000000-0000-0000-0000-000000000006"
		},
		"account": {
			"id": "00000000-0000-0000-0000-000000000008"
		},
		"project": {
			"id": "00000000-0000-0000-0000-000000000005"
		}
	},
	"createdDate": "2024-01-01T11:47:33.9085576Z"
}`

	repoRenamedPayload = `{
	"subscriptionId": "00000000-0000-0000-0000-000000000004",
	"notificationId": 10,
	"id": "00000000-0000-0000-0000-000000000001",
	"eventType": "git.repo.renamed",
	"publisherId": "tfs",
	"message": null,
	"detailedMessage": null,
	"resource": {
		"oldName": "Diber-Git",
		"newName": "Fabrikam-Fiber-Git",
		"repository": {
			"id": "00000000-0000-0000-0000-000000000002",
			"name": "Fabrikam-Fiber-Git",
			"url": "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/git/repositories/00000000-0000-0000-0000-000000000002",
			"project": {
				"id": "00000000-0000-0000-0000-000000000003",
				"name": "Contoso",
				"url": "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/projects/00000000-0000-0000-0000-000000000003",
				"state": "wellFormed",
				"revision": 11,
				"visibility": "private",
				"lastUpdateTime": "2024-01-01T13:09:14.238036+00:00"
			},
			"defaultBranch": "refs/heads/master",
			"size": 728,
			"remoteUrl": "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_git/Fabrikam-Fiber-Git",
			"sshUrl": "ssh://git@ssh.fabrikam-fiber-inc.visualstudio.com/v3/DefaultCollection/Fabrikam-Fiber-Git",
			"isDisabled": false
		},
		"initiatedBy": {
			"displayName": "John Johnson",
			"id": "00000000-0000-0000-0000-000000000007",
			"uniqueName": "user@fabrikamfiber.com"
		},
		"utcTimestamp": "2022-12-12T12:34:56.5498459Z"
	},
	"resourceVersion": "1.0-preview.1",
	"resourceContainers": {
		"collection": {
			"id": "00000000-0000-0000-0000-000000000006"
		},
		"account": {
			"id": "00000000-0000-0000-0000-000000000008"
		},
		"project": {
			"id": "00000000-0000-0000-0000-000000000005"
		}
	},
	"createdDate": "2024-01-01T13:09:14.6837777Z"
}`

	repoDeletedPayload = `{
	"subscriptionId": "00000000-0000-0000-0000-000000000004",
	"notificationId": 9,
	"id": "00000000-0000-0000-0000-000000000001",
	"eventType": "git.repo.deleted",
	"publisherId": "tfs",
	"message": null,
	"detailedMessage": null,
	"resource": {
		"project": {
			"id": "00000000-0000-0000-0000-000000000003",
			"name": "Contoso",
			"url": "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/projects/00000000-0000-0000-0000-000000000003",
			"state": "wellFormed",
			"revision": 11,
			"visibility": "private",
			"lastUpdateTime": "2024-01-01T11:52:41.2405443+00:00"
		},
		"repositoryId": "00000000-0000-0000-0000-000000000002",
		"repositoryName": "Fabrikam-Fiber-Git",
		"isHardDelete": false,
		"initiatedBy": {
			"displayName": "John Johnson",
			"id": "00000000-0000-0000-0000-000000000007",
			"uniqueName": "user@fabrikamfiber.com"
		},
		"utcTimestamp": "2022-12-12T12:34:56.5498459Z"
	},
	"resourceVersion": "1.0-preview.1",
	"resourceContainers": {
		"collection": {
			"id": "00000000-0000-0000-0000-000000000006"
		},
		"account": {
			"id": "00000000-0000-0000-0000-000000000008"
		},
		"project": {
			"id": "00000000-0000-0000-0000-000000000005"
		}
	},
	"createdDate": "2024-01-01T11:52:41.2982716Z"
}`
)
