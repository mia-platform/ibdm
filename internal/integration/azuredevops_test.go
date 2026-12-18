// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	azuredevopsUpstreamDir = "testdata/upstream/azuredevops"
	azuredevopsMappingsDir = "testdata/mappings/azuredevops"
	azuredevopsWebhookPath = "/azure-devops/webhook"

	azuredevopsAPIVersion = "azuredevops.mia-platform.eu/v1"

	azuredevopsRepositoriesPath = "/acme-widgets/_apis/git/repositories"
	azuredevopsTeamsPath        = "/acme-widgets/_apis/teams"

	azuredevopsWebhookUser     = "ibdm-hook"
	azuredevopsWebhookPassword = "test-hook-password"
)

// azuredevopsConfig points the Azure DevOps source at the organization acme-widgets of upstream,
// and the Catalog destination at catalog.
func azuredevopsConfig(upstream *fakeUpstream, catalog *fakeCatalog) *configDocument {
	doc := newDocument("azure-devops", catalog)
	doc.Source["connection"] = map[string]any{
		"authMethod": "pat",
		"parameters": map[string]any{"organization-url": upstream.baseURL() + "/acme-widgets"},
		"secrets":    map[string]any{"personal-token": doc.envSecret("AZURE_DEVOPS_PERSONAL_TOKEN", "test-token")},
	}
	return doc
}

// azuredevopsWebhookAuth makes the webhook require the test user and password.
func azuredevopsWebhookAuth(doc *configDocument) {
	doc.Source["webhook"] = map[string]any{
		"user":     azuredevopsWebhookUser,
		"password": doc.envSecret("AZURE_DEVOPS_WEBHOOK_PASSWORD", azuredevopsWebhookPassword),
	}
}

// azuredevopsBasicAuth returns the Authorization header value Azure DevOps sends for a webhook
// registered with user and password.
func azuredevopsBasicAuth(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

// azuredevopsNames returns the sorted spec names of items.
func azuredevopsNames(t *testing.T, items []map[string]any) []string {
	t.Helper()
	return sortedSpecValues(t, items, "name")
}

// TestAzureDevOpsSync covers ibdm sync azure-devops, and the claims of the dependency section of
// docs/how-to/060_azuredevops-source.md.
func TestAzureDevOpsSync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		mappings mappingsBlock
		golden   string
		check    func(t *testing.T, items []map[string]any, upstream *fakeUpstream)
	}{
		"all internal mappings, over two continuation pages": {
			mappings: includeAll(),
			golden:   "azuredevops/all",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{
					azuredevopsAPIVersion + " gitrepositories": 3,
					azuredevopsAPIVersion + " teams":           2,
				}, countItems(items), "no internal mapping creates relationships")
				assert.Equal(t, []string{"storefront-api", "storefront-archive", "storefront-web"},
					azuredevopsNames(t, itemsOf(items, azuredevopsAPIVersion, "gitrepositories")),
					"the repository of page 2 is there: the continuation token was followed")
				assert.Equal(t, 2, upstream.calls(http.MethodGet, azuredevopsRepositoriesPath))
				assert.Equal(t, 1, upstream.calls(http.MethodGet, azuredevopsTeamsPath))
				assertRelationshipsResolve(t, items)
			},
		},
		"teams alone read only the teams": {
			mappings: include("teams"),
			golden:   "azuredevops/teams-only",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{azuredevopsAPIVersion + " teams": 2}, countItems(items))
				assert.Zero(t, upstream.calls(http.MethodGet, azuredevopsRepositoriesPath), "each selected type is read on its own")
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, loadRoutes(t, azuredevopsUpstreamDir), "Accept")
			catalog := newFakeCatalog(t)

			result := runIBDM(t, azuredevopsConfig(upstream, catalog).withMappings(test.mappings), "sync")
			require.Equal(t, 0, result.exitCode, "stderr:\n%s", result.stderr)
			assert.Zero(t, countLogsAtLevel(result.logs, levelError), "stderr:\n%s", result.stderr)

			test.check(t, catalog.received(), upstream)
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}

// TestAzureDevOpsSyncErrorStatus covers an error answer of the upstream API, here the 401 of an
// expired token on the teams: the teams are skipped and the failure is logged, the other type is
// still read, and the sync exits with a non-zero code.
func TestAzureDevOpsSyncErrorStatus(t *testing.T) {
	t.Parallel()

	errorBody, err := os.ReadFile(filepath.Join(azuredevopsUpstreamDir, "error.json"))
	require.NoError(t, err)
	teamsUnauthorized := route{
		Method: http.MethodGet,
		Path:   azuredevopsTeamsPath,
		Status: http.StatusUnauthorized,
		body:   errorBody,
	}

	testCases := map[string]struct {
		mappings mappingsBlock
		golden   string
		check    func(t *testing.T, items []map[string]any, upstream *fakeUpstream)
	}{
		"teams alone write nothing": {
			mappings: include("teams"),
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Empty(t, items)
				assert.Zero(t, upstream.calls(http.MethodGet, azuredevopsRepositoriesPath))
			},
		},
		"all internal mappings still write the repositories": {
			mappings: includeAll(),
			golden:   "azuredevops/teams-failure",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{azuredevopsAPIVersion + " gitrepositories": 3}, countItems(items),
					"the repositories are read after the failed teams")
				assert.Equal(t, 2, upstream.calls(http.MethodGet, azuredevopsRepositoriesPath))
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, append([]route{teamsUnauthorized}, loadRoutes(t, azuredevopsUpstreamDir)...), "Accept")
			catalog := newFakeCatalog(t)

			result := runIBDM(t, azuredevopsConfig(upstream, catalog).withMappings(test.mappings), "sync")

			require.Equal(t, 1, result.exitCode, "the 401 fails the sync; stderr:\n%s", result.stderr)
			require.Equal(t, 1, countLogsAtLevel(result.logs, levelError), "stderr:\n%s", result.stderr)
			for _, record := range result.logs {
				if record[logLevelKey] != levelError {
					continue
				}
				assert.Equal(t, "error listing type, skipping its remaining items", record[logMessageKey])
				assert.Equal(t, "team", record["type"])
				assert.Contains(t, record["error"], "unexpected status 401: TF400813: The user is not authorized to access this resource.")
			}
			assert.Equal(t, 1, upstream.calls(http.MethodGet, azuredevopsTeamsPath))

			test.check(t, catalog.received(), upstream)
			if test.golden != "" {
				assertGolden(t, test.golden, catalog, upstream)
			}
		})
	}
}

// TestAzureDevOpsWebhook covers ibdm run azure-devops: authentication, upsert and delete events,
// and the dispatch of one event to every type whose mappings list it (Layer C targeting).
func TestAzureDevOpsWebhook(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		mappings      mappingsBlock
		configure     func(*configDocument)
		authorization string
		payload       string
		expectedCode  int
		expectedItems int
		golden        string
		check         func(t *testing.T, items []map[string]any)
	}{
		"an authenticated git.repo.created event is written, and teams do not receive it": {
			mappings:      includeAll(),
			configure:     azuredevopsWebhookAuth,
			authorization: azuredevopsBasicAuth(azuredevopsWebhookUser, azuredevopsWebhookPassword),
			payload:       "git-repo-created.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "azuredevops/webhook-repo-created",
			check: func(t *testing.T, items []map[string]any) {
				t.Helper()
				assert.Equal(t, map[string]int{azuredevopsAPIVersion + " gitrepositories": 1}, countItems(items),
					"teams list no eventNames, so the event never reaches them")
				assert.Equal(t, "upsert", items[0]["operation"])
				assert.Equal(t, []string{"storefront-mobile"}, azuredevopsNames(t, items), "the repository of the resource is mapped")
			},
		},
		"a git.repo.deleted event deletes the item": {
			mappings:      include("gitrepositories"),
			payload:       "git-repo-deleted.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "azuredevops/webhook-repo-deleted",
			check: func(t *testing.T, items []map[string]any) {
				t.Helper()
				assert.Equal(t, "delete", items[0]["operation"])
				assert.NotContains(t, items[0], "data")
			},
		},
		"wrong credentials are refused": {
			mappings:      includeAll(),
			configure:     azuredevopsWebhookAuth,
			authorization: azuredevopsBasicAuth(azuredevopsWebhookUser, "not-the-password"),
			payload:       "git-repo-created.json",
			expectedCode:  http.StatusInternalServerError,
		},
		"missing credentials are refused when the webhook has some": {
			mappings:     includeAll(),
			configure:    azuredevopsWebhookAuth,
			payload:      "git-repo-created.json",
			expectedCode: http.StatusInternalServerError,
		},
		"an event no selected mapping lists is ignored": {
			mappings:     include("teams"),
			payload:      "git-repo-created.json",
			expectedCode: http.StatusNoContent,
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, nil)
			catalog := newFakeCatalog(t)
			doc := azuredevopsConfig(upstream, catalog).withMappings(test.mappings)
			if test.configure != nil {
				test.configure(doc)
			}
			proc := startIBDM(t, doc)

			header := http.Header{}
			if test.authorization != "" {
				header.Set("Authorization", test.authorization)
			}
			body := webhookPayload(t, "azuredevops", test.payload)

			require.Equal(t, test.expectedCode, postWebhook(t, proc, azuredevopsWebhookPath, header, body))
			if test.expectedItems == 0 {
				assertNothingArrives(t, catalog)
				return
			}

			items := catalog.waitFor(t, test.expectedItems, webhookTimeout)
			require.Len(t, items, test.expectedItems)
			test.check(t, items)
			assert.Empty(t, upstream.received(), "a webhook event is mapped as received, without any fetch")
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}

// TestAzureDevOpsWebhookTargeting covers Layer C targeting end to end: an external mapping of the
// team type lists git.repo.created, so the event reaches both the gitrepository and the team
// types, in lexical order of type, and the internal teams mapping, which lists no event, does
// not render it.
func TestAzureDevOpsWebhookTargeting(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, nil)
	catalog := newFakeCatalog(t)
	proc := startIBDM(t, azuredevopsConfig(upstream, catalog).withMappings(includeAll().withFiles(t, filepath.Join(azuredevopsMappingsDir, "targeting"))))

	body := webhookPayload(t, "azuredevops", "git-repo-created.json")
	require.Equal(t, http.StatusNoContent, postWebhook(t, proc, azuredevopsWebhookPath, http.Header{}, body))

	items := catalog.waitFor(t, 2, webhookTimeout)
	require.Len(t, items, 2)
	assert.Equal(t, azuredevopsAPIVersion, items[0]["apiVersion"], "gitrepository is dispatched first")
	assert.Equal(t, "gitrepositories", items[0]["itemFamily"])
	assert.Equal(t, externalAPIVersion, items[1]["apiVersion"], "then team, through the external mapping only")
	assert.Equal(t, "repositorycreations", items[1]["itemFamily"])
	assert.Equal(t, []any{"storefront-mobile"}, specValues(t, items[1:], "repositoryName"))
	assert.Equal(t, []any{"ada@example.com"}, specValues(t, items[1:], "initiatedBy"), "the team type receives the whole resource")
	assert.Empty(t, itemsOf(items, azuredevopsAPIVersion, "teams"), "the internal teams mapping lists no event")
	assert.Equal(t, 1, countLogs(proc.logs(), levelWarn, "external mapping declares a root extra different from the internal mapping of its type, the source fetches its data separately"))
	assertGolden(t, "azuredevops/webhook-targeting", catalog, upstream)
}
