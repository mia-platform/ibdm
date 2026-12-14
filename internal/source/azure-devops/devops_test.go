// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// testMappingName names the single mapping a test registers for a type, reproducing the
// one-extra-per-type configuration sources received before extras were grouped by mapping.
const testMappingName = "my-mapping"

func TestNewSource(t *testing.T) {
	testCases := map[string]struct {
		setupEnv       func(t *testing.T)
		expectedConfig config
	}{
		"with all env": {
			setupEnv: func(t *testing.T) {
				t.Helper()
				t.Setenv("AZURE_DEVOPS_ORGANIZATION_URL", "https://dev.azure.com/myorg")
				t.Setenv("AZURE_DEVOPS_PERSONAL_TOKEN", "my-token")
			},
			expectedConfig: config{
				OrganizationURL: "https://dev.azure.com/myorg",
				PersonalToken:   "my-token",
				WebhookPath:     "/azure-devops/webhook",
			},
		},
		"with missing env": {
			setupEnv: func(t *testing.T) {
				t.Helper()
				t.Setenv("AZURE_DEVOPS_PERSONAL_TOKEN", "my-token")
			},
			expectedConfig: config{
				OrganizationURL: "",
				PersonalToken:   "my-token",
				WebhookPath:     "/azure-devops/webhook",
			},
		},
		"webhook configs": {
			setupEnv: func(t *testing.T) {
				t.Helper()
				t.Setenv("AZURE_DEVOPS_WEBHOOK_PATH", "/custom/path")
				t.Setenv("AZURE_DEVOPS_WEBHOOK_USER", "user")
				t.Setenv("AZURE_DEVOPS_WEBHOOK_PASSWORD", "password")
			},
			expectedConfig: config{
				OrganizationURL: "",
				PersonalToken:   "",
				WebhookPath:     "/custom/path",
				WebhookUser:     "user",
				WebhookPassword: "password",
			},
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			test.setupEnv(t)
			source, err := NewSource()
			assert.NoError(t, err)
			assert.NotNil(t, source)
			assert.Equal(t, test.expectedConfig, source.config)
		})
	}
}

func TestStartSyncProcess(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct{}{}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()
			_ = test
		})
	}
}

func TestMultipleSyncStart(t *testing.T) {
	t.Parallel()

	requestReceived := make(chan struct{})
	hangedServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(requestReceived)
		// hold the request until the client drops it, so the sync can only end by cancellation
		<-r.Context().Done()
	}))
	defer hangedServer.Close()

	src := &Source{
		config: config{
			OrganizationURL: hangedServer.URL,
			PersonalToken:   "dummy-token",
		},
	}

	typesToFilter := map[string]source.MappingExtras{
		gitRepositoryType: {},
	}
	syncErr := make(chan error, 1)
	go func() {
		syncErr <- src.StartSyncProcess(t.Context(), typesToFilter, nil)
	}()

	<-requestReceived
	// the first sync holds the lock, so the second one returns at once without doing anything
	require.NoError(t, src.StartSyncProcess(t.Context(), nil, nil))
	require.NoError(t, src.Close(t.Context(), 1*time.Second))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case err := <-syncErr:
		require.NoError(t, err)
	case <-ctx.Done():
		require.FailNow(t, "sync did not stop after Close")
	}
}

func TestEventNamesContain(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		extra    source.Extra
		expected bool
	}{
		"listed event": {
			extra:    source.Extra{extraEventNamesKey: []any{"git.push", "git.repo.created"}},
			expected: true,
		},
		"listed event with different casing": {
			extra:    source.Extra{extraEventNamesKey: []any{"GIT.REPO.CREATED"}},
			expected: true,
		},
		"event not listed": {
			extra: source.Extra{extraEventNamesKey: []any{"git.push"}},
		},
		"non string entries are skipped": {
			extra: source.Extra{extraEventNamesKey: []any{42, nil}},
		},
		"eventNames not a list": {
			extra: source.Extra{extraEventNamesKey: "git.repo.created"},
		},
		"no eventNames": {
			extra: source.Extra{},
		},
		"nil extra": {
			extra: nil,
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, test.expected, eventNamesContain(test.extra, "git.repo.created"))
		})
	}
}

func TestWebhookHandler(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		config        config
		typesToStream map[string]source.MappingExtras
		headers       http.Header
		body          string
		expectedData  source.Data
		expectedError error
	}{
		"git.repository.create": {
			config: config{
				WebhookPath:     "/azure-devops/webhook",
				WebhookUser:     "user",
				WebhookPassword: "password",
			},
			typesToStream: map[string]source.MappingExtras{
				"gitrepository": {testMappingName: {
					"eventNames": []any{"git.repo.created"},
				}},
			},
			body: repoCreatedPayload,
			headers: http.Header{
				"Authorization": []string{"Basic " + base64.StdEncoding.EncodeToString([]byte("user:password"))},
			},
			expectedData: source.Data{
				Type:      "gitrepository",
				Operation: source.DataOperationUpsert,
				Time:      time.Date(2022, 12, 12, 12, 34, 56, 549845900, time.UTC),
				Values: map[string]any{
					"id":   "00000000-0000-0000-0000-000000000002",
					"name": "Fabrikam-Fiber-Git",
					"url":  "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/git/repositories/00000000-0000-0000-0000-000000000002",
					"project": map[string]any{
						"id":             "00000000-0000-0000-0000-000000000003",
						"name":           "Fabrikam-Fiber-Git",
						"url":            "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/projects/00000000-0000-0000-0000-000000000003",
						"state":          "wellFormed",
						"revision":       float64(11),
						"visibility":     "private",
						"lastUpdateTime": "2024-01-01T11:47:33.561308+00:00",
					},
					"defaultBranch": "refs/heads/master",
					"size":          float64(728),
					"remoteUrl":     "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_git/Fabrikam-Fiber-Git",
					"sshUrl":        "ssh://git@ssh.fabrikam-fiber-inc.visualstudio.com/v3/DefaultCollection/Fabrikam-Fiber-Git",
					"isDisabled":    false,
				},
			},
		},
		"git.repository.rename": {
			config: config{
				WebhookPath: "/azure-devops/webhook",
			},
			typesToStream: map[string]source.MappingExtras{
				"gitrepository": {testMappingName: {
					"eventNames": []any{"git.repo.renamed"},
				}},
			},
			body: repoRenamedPayload,
			expectedData: source.Data{
				Type:      "gitrepository",
				Operation: source.DataOperationUpsert,
				Time:      time.Date(2022, 12, 12, 12, 34, 56, 549845900, time.UTC),
				Values: map[string]any{
					"id":   "00000000-0000-0000-0000-000000000002",
					"name": "Fabrikam-Fiber-Git",
					"url":  "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/git/repositories/00000000-0000-0000-0000-000000000002",
					"project": map[string]any{
						"id":             "00000000-0000-0000-0000-000000000003",
						"name":           "Contoso",
						"url":            "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/projects/00000000-0000-0000-0000-000000000003",
						"state":          "wellFormed",
						"revision":       float64(11),
						"visibility":     "private",
						"lastUpdateTime": "2024-01-01T13:09:14.238036+00:00",
					},
					"defaultBranch": "refs/heads/master",
					"size":          float64(728),
					"remoteUrl":     "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_git/Fabrikam-Fiber-Git",
					"sshUrl":        "ssh://git@ssh.fabrikam-fiber-inc.visualstudio.com/v3/DefaultCollection/Fabrikam-Fiber-Git",
					"isDisabled":    false,
				},
			},
		},
		"git.repository.deleted": {
			config: config{
				WebhookPath: "/azure-devops/webhook",
			},
			typesToStream: map[string]source.MappingExtras{
				"gitrepository": {testMappingName: {
					"eventNames": []any{"git.repo.deleted"},
				}},
			},
			body: repoDeletedPayload,
			expectedData: source.Data{
				Type:      "gitrepository",
				Operation: source.DataOperationDelete,
				Time:      time.Date(2022, 12, 12, 12, 34, 56, 549845900, time.UTC),
				Values: map[string]any{
					"project": map[string]any{
						"id":             "00000000-0000-0000-0000-000000000003",
						"name":           "Contoso",
						"url":            "https://fabrikam-fiber-inc.visualstudio.com/DefaultCollection/_apis/projects/00000000-0000-0000-0000-000000000003",
						"state":          "wellFormed",
						"revision":       float64(11),
						"visibility":     "private",
						"lastUpdateTime": "2024-01-01T11:52:41.2405443+00:00",
					},
					"repositoryId":   "00000000-0000-0000-0000-000000000002",
					"repositoryName": "Fabrikam-Fiber-Git",
					"isHardDelete":   false,
					"initiatedBy": map[string]any{
						"displayName": "John Johnson",
						"id":          "00000000-0000-0000-0000-000000000007",
						"uniqueName":  "user@fabrikamfiber.com",
					},
					"utcTimestamp": "2022-12-12T12:34:56.5498459Z",
				},
			},
		},
	}

	for testName, test := range testCases {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
			defer cancel()

			src := &Source{
				config: test.config,
			}
			dataChannel := make(chan source.Data)
			defer close(dataChannel)

			webhook, err := src.GetWebhook(t.Context(), test.typesToStream, dataChannel)
			require.NoError(t, err)

			assert.Equal(t, http.MethodPost, webhook.Method)
			assert.Equal(t, test.config.WebhookPath, webhook.Path)

			err = webhook.Handler(ctx, test.headers, []byte(test.body))
			if test.expectedError != nil {
				assert.ErrorIs(t, err, test.expectedError)
				return
			}

			select {
			case data := <-dataChannel:
				assert.Equal(t, test.expectedData, data)
			case <-ctx.Done():
				assert.Fail(t, "timeout waiting for data")
			}
		})
	}
}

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

// createdResource returns the resource of repoCreatedPayload and the repository object it holds.
func createdResource(t *testing.T) (map[string]any, map[string]any) {
	t.Helper()

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(repoCreatedPayload), &payload))
	resource, ok := payload["resource"].(map[string]any)
	require.True(t, ok)
	repository, ok := resource["repository"].(map[string]any)
	require.True(t, ok)
	return resource, repository
}

func TestDispatchWebhookEventTargeting(t *testing.T) {
	t.Parallel()

	const auditType = "repositoryaudit"
	resource, repository := createdResource(t)
	eventTime := time.Date(2022, 12, 12, 12, 34, 56, 549845900, time.UTC)
	listsCreated := source.Extra{extraEventNamesKey: []any{"git.repo.created"}}
	listsDeleted := source.Extra{extraEventNamesKey: []any{"git.repo.deleted"}}

	testCases := map[string]struct {
		typesToStream map[string]source.MappingExtras
		expectedData  []source.Data
	}{
		"every type with a mapping listing the event receives it in lexical order with its own payload": {
			typesToStream: map[string]source.MappingExtras{
				auditType:         {"my-audits": listsCreated},
				gitRepositoryType: {"my-repos": listsCreated},
				teamType:          {"my-teams": nil},
			},
			expectedData: []source.Data{
				// the repository unwrap applies to the git repository type alone and does not leak
				// into the type handled after it
				{Type: gitRepositoryType, Operation: source.DataOperationUpsert, Time: eventTime, Values: repository},
				{Type: auditType, Operation: source.DataOperationUpsert, Time: eventTime, Values: resource},
			},
		},
		"only the mappings listing the event are targeted": {
			typesToStream: map[string]source.MappingExtras{
				gitRepositoryType: {
					"a-repos": listsCreated,
					"b-repos": listsDeleted,
					"c-repos": nil,
				},
			},
			expectedData: []source.Data{
				{Type: gitRepositoryType, Operation: source.DataOperationUpsert, Time: eventTime, Values: repository, Mappings: []string{"a-repos"}},
			},
		},
		"every mapping listing the event stays untargeted": {
			typesToStream: map[string]source.MappingExtras{
				gitRepositoryType: {
					"a-repos": listsCreated,
					"b-repos": {extraEventNamesKey: []any{"git.repo.deleted", "GIT.REPO.CREATED"}},
				},
			},
			expectedData: []source.Data{
				{Type: gitRepositoryType, Operation: source.DataOperationUpsert, Time: eventTime, Values: repository},
			},
		},
		"no mapping listing the event emits nothing": {
			typesToStream: map[string]source.MappingExtras{
				gitRepositoryType: {"my-repos": listsDeleted},
				teamType:          {"my-teams": nil},
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dataChannel := make(chan source.Data, 10)
			dispatchWebhookEvent(t.Context(), logger.NewLogger(&bytes.Buffer{}), []byte(repoCreatedPayload), test.typesToStream, dataChannel)
			close(dataChannel)

			var receivedData []source.Data
			for data := range dataChannel {
				receivedData = append(receivedData, data)
			}
			require.Equal(t, test.expectedData, receivedData)
		})
	}
}

func TestDispatchWebhookEventPayloadsAreNotShared(t *testing.T) {
	t.Parallel()

	listsCreated := source.Extra{extraEventNamesKey: []any{"git.repo.created"}}
	dataChannel := make(chan source.Data, 10)
	dispatchWebhookEvent(t.Context(), logger.NewLogger(&bytes.Buffer{}), []byte(repoCreatedPayload), map[string]source.MappingExtras{
		"firstaudit":  {"first-audits": listsCreated},
		"secondaudit": {"second-audits": listsCreated},
	}, dataChannel)
	close(dataChannel)

	first, second := <-dataChannel, <-dataChannel
	require.Equal(t, first.Values, second.Values)

	// a mapping function writing into the top level of one payload must not reach the other one
	first.Values["written"] = true
	require.NotContains(t, second.Values, "written")
}
