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
	bitbucketUpstreamDir = "testdata/upstream/bitbucket"
	bitbucketWebhookPath = "/bitbucket/webhook"

	bitbucketAPIVersion = "bitbucket.mia-platform.eu/v1"

	bitbucketWorkspacesPath      = "/2.0/user/workspaces"
	bitbucketRepositoriesPath    = "/2.0/repositories/acme-widgets"
	bitbucketLabsPath            = "/2.0/repositories/acme-labs"
	bitbucketGizmoPipelinesPath  = "/2.0/repositories/acme-widgets/gizmo-service/pipelines"
	bitbucketGizmoRepositoryPath = "/2.0/repositories/acme-widgets/gizmo-service"

	bitbucketEventHeader     = "X-Event-Key"
	bitbucketSignatureHeader = "X-Hub-Signature"

	bitbucketPipelinesErrorMessage    = "error syncing pipelines for repository, skipping"
	bitbucketRepositoriesErrorMessage = "error listing repositories, skipping the remaining repositories of the workspace"
)

// bitbucketRepositoryNames are the repositories of acme-widgets in the fixtures, over two pages.
var bitbucketRepositoryNames = []string{"acme-widgets/cog-docs", "acme-widgets/gizmo-service", "acme-widgets/sprocket-ui"}

// bitbucketConfig points the Bitbucket source at upstream through its api-url, with an access
// token and no workspace, so that the workspaces are discovered, and the Catalog destination at
// catalog.
func bitbucketConfig(upstream *fakeUpstream, catalog *fakeCatalog) *configDocument {
	doc := newDocument("bitbucket", catalog)
	doc.Source["connection"] = map[string]any{
		"authMethod": "access-token",
		"parameters": map[string]any{"api-url": upstream.baseURL()},
		"secrets":    map[string]any{"access-token": doc.envSecret("BITBUCKET_ACCESS_TOKEN", "test-token")},
	}
	doc.Source["webhook"] = map[string]any{"secret": doc.envSecret("BITBUCKET_WEBHOOK_SECRET", webhookSecret)}
	return doc
}

// bitbucketTokenFile writes the access token, with the trailing newline editors add, to a file
// and returns its absolute path.
func bitbucketTokenFile(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "access-token")
	require.NoError(t, os.WriteFile(path, []byte("test-token\n"), documentFileMode))
	return path
}

// bitbucketSignature signs body as Bitbucket does: HMAC-SHA256 with the secret, hex encoded,
// with the sha256= prefix. It is the scheme GitHub uses too.
func bitbucketSignature(body []byte, secret string) string {
	return githubSignature(body, secret)
}

// TestBitbucketSync covers ibdm sync bitbucket, and checks the dependency claims of
// docs/how-to/110_bitbucket-source.md.
func TestBitbucketSync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		mappings  mappingsBlock
		configure func(t *testing.T, doc *configDocument)
		overrides []route
		// expectedPipeline counts the Error logs of the failing pipelines of sprocket-ui.
		expectedPipeline int
		// expectedRepositories counts the Error logs of failing repositories pages.
		expectedRepositories int
		expectedExitCode     int
		golden               string
		check                func(t *testing.T, items []map[string]any, upstream *fakeUpstream)
	}{
		"all internal mappings, with workspace discovery and absolute next URLs": {
			mappings:         includeAll(),
			expectedPipeline: 1,
			expectedExitCode: 1,
			golden:           "bitbucket/all",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{
					bitbucketAPIVersion + " repositories":      3,
					bitbucketAPIVersion + " pipelines":         3,
					relationshipsAPIVersion + " relationships": 3,
				}, countItems(items), "gizmo-service holds 3 pipelines over two pages; sprocket-ui fails; cog-docs has none")
				assert.Equal(t, bitbucketRepositoryNames, sortedSpecValues(t, itemsOf(items, bitbucketAPIVersion, "repositories"), "fullName"),
					"cog-docs comes from page 2, reached through the absolute next URL")
				assert.Equal(t, 1, upstream.calls(http.MethodGet, bitbucketWorkspacesPath), "no workspace: the workspaces are discovered")
				assert.Equal(t, 1, upstream.calls(http.MethodGet, bitbucketLabsPath), "every discovered workspace with a slug is walked")
				assert.Equal(t, 2, upstream.calls(http.MethodGet, bitbucketRepositoriesPath))
				assert.Equal(t, 2, upstream.calls(http.MethodGet, bitbucketGizmoPipelinesPath))
				assertRelationshipsResolve(t, items)
			},
		},
		"repositories alone fetch no pipeline": {
			mappings: include("repositories"),
			golden:   "bitbucket/repositories-only",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{bitbucketAPIVersion + " repositories": 3}, countItems(items))
				assert.Zero(t, upstream.calls(http.MethodGet, bitbucketGizmoPipelinesPath))
			},
		},
		"an access token read from a file, without its trailing newline": {
			mappings: include("repositories"),
			configure: func(t *testing.T, doc *configDocument) {
				t.Helper()
				delete(doc.env, "BITBUCKET_ACCESS_TOKEN")
				object(doc.connection(), "secrets")["access-token"] = map[string]any{"type": "file", "path": bitbucketTokenFile(t)}
			},
			golden: "bitbucket/repositories-only",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{bitbucketAPIVersion + " repositories": 3}, countItems(items))
				for _, request := range upstream.received() {
					assert.Equal(t, "Bearer test-token", request.Header["Authorization"])
				}
			},
		},
		"pipelines alone list the repositories without writing them": {
			mappings:         include("pipelines"),
			expectedPipeline: 1,
			expectedExitCode: 1,
			golden:           "bitbucket/pipelines-only",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{
					bitbucketAPIVersion + " pipelines":         3,
					relationshipsAPIVersion + " relationships": 3,
				}, countItems(items))
				assert.Equal(t, 2, upstream.calls(http.MethodGet, bitbucketRepositoriesPath), "the repositories are still listed")
				for _, relationship := range itemsOf(items, relationshipsAPIVersion, "relationships") {
					spec, ok := relationship["data"].(map[string]any)
					require.True(t, ok)
					assert.Contains(t, spec["targetRef"], "urn:mia-platform-catalog:bitbucket.mia-platform.eu:v1:Repository:",
						"the relationships point at repository items nothing creates")
				}
			},
		},
		"a configured workspace with basic auth skips the discovery": {
			mappings: include("repositories"),
			configure: func(_ *testing.T, doc *configDocument) {
				doc.Source["workspace"] = "acme-widgets"
				connection := doc.connection()
				connection["authMethod"] = "api-token"
				object(connection, "parameters")["username"] = "jane-doe"
				delete(doc.env, "BITBUCKET_ACCESS_TOKEN")
				connection["secrets"] = map[string]any{"api-token": doc.envSecret("BITBUCKET_API_TOKEN", "test-token")}
			},
			golden: "bitbucket/configured-workspace",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{bitbucketAPIVersion + " repositories": 3}, countItems(items))
				assert.Zero(t, upstream.calls(http.MethodGet, bitbucketWorkspacesPath))
				assert.Zero(t, upstream.calls(http.MethodGet, bitbucketLabsPath))
				for _, request := range upstream.received() {
					assert.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte("jane-doe:test-token")), request.Header["Authorization"], "basic auth with jane-doe:test-token")
				}
			},
		},
		"a failing repositories page ends that workspace and fails the sync": {
			mappings: include("repositories"),
			overrides: []route{{
				Method: http.MethodGet,
				Path:   bitbucketRepositoriesPath,
				Query:  map[string]string{"page": "2"},
				Status: http.StatusInternalServerError,
			}},
			expectedRepositories: 1,
			expectedExitCode:     1,
			golden:               "bitbucket/repositories-failure",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, []string{"acme-widgets/gizmo-service", "acme-widgets/sprocket-ui"},
					sortedSpecValues(t, itemsOf(items, bitbucketAPIVersion, "repositories"), "fullName"),
					"the repositories of page 1 are written, cog-docs on the failed page 2 is not")
				assert.Equal(t, 2, upstream.calls(http.MethodGet, bitbucketRepositoriesPath))
				assert.Equal(t, 1, upstream.calls(http.MethodGet, bitbucketLabsPath), "the next workspace is still walked")
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, append(test.overrides, loadRoutes(t, bitbucketUpstreamDir)...), "Authorization")
			catalog := newFakeCatalog(t)
			doc := bitbucketConfig(upstream, catalog).withMappings(test.mappings)
			if test.configure != nil {
				test.configure(t, doc)
			}

			result := runIBDM(t, doc, "sync")
			require.Equal(t, test.expectedExitCode, result.exitCode, "a failure fails the sync; stderr:\n%s", result.stderr)
			assert.Equal(t, test.expectedPipeline, countLogs(result.logs, levelError, bitbucketPipelinesErrorMessage),
				"the failing pipelines endpoint of sprocket-ui is logged and skipped")
			assert.Equal(t, test.expectedRepositories, countLogs(result.logs, levelError, bitbucketRepositoriesErrorMessage))
			assert.Equal(t, test.expectedPipeline+test.expectedRepositories, countLogsAtLevel(result.logs, levelError),
				"no other error; stderr:\n%s", result.stderr)

			test.check(t, catalog.received(), upstream)
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}

// TestBitbucketWebhook covers ibdm run bitbucket end to end.
func TestBitbucketWebhook(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		mappings      mappingsBlock
		eventKey      string
		payload       string
		secret        string
		expectedCode  int
		expectedItems int
		golden        string
		check         func(t *testing.T, items []map[string]any, upstream *fakeUpstream)
	}{
		"a signed repo:push event is written, enriched from the API": {
			mappings:      includeAll(),
			eventKey:      "repo:push",
			payload:       "repo-push-gizmo-service.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "bitbucket/webhook-repo-push",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, upstream.calls(http.MethodGet, bitbucketGizmoRepositoryPath))
				assert.Equal(t, []any{"Gizmo service (as read by the enrichment call)"}, specValues(t, items, "description"),
					"the item is rendered from the repository the API returned, not from the payload")
			},
		},
		"a badly signed event is refused": {
			mappings:     includeAll(),
			eventKey:     "repo:push",
			payload:      "repo-push-gizmo-service.json",
			secret:       "not-the-webhook-secret",
			expectedCode: http.StatusInternalServerError,
		},
		"a failed enrichment falls back to the payload": {
			mappings:      include("repositories"),
			eventKey:      "repo:updated",
			payload:       "repo-updated-legacy-tool.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "bitbucket/webhook-enrichment-fallback",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, upstream.calls(http.MethodGet, "/2.0/repositories/acme-widgets/legacy-tool"))
				assert.Equal(t, []any{"Legacy tool (as sent in the webhook payload)"}, specValues(t, items, "description"))
			},
		},
		"pipelines are never produced by the webhook": {
			mappings:     include("pipelines"),
			eventKey:     "repo:push",
			payload:      "repo-push-gizmo-service.json",
			expectedCode: http.StatusNoContent,
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, loadRoutes(t, bitbucketUpstreamDir))
			catalog := newFakeCatalog(t)
			proc := startIBDM(t, bitbucketConfig(upstream, catalog).withMappings(test.mappings))

			secret := test.secret
			if secret == "" {
				secret = webhookSecret
			}
			body := webhookPayload(t, "bitbucket", test.payload)
			header := http.Header{bitbucketEventHeader: {test.eventKey}, bitbucketSignatureHeader: {bitbucketSignature(body, secret)}}

			require.Equal(t, test.expectedCode, postWebhook(t, proc, bitbucketWebhookPath, header, body))
			if test.expectedItems == 0 {
				assertNothingArrives(t, catalog)
				assert.Empty(t, upstream.received(), "nothing is fetched")
				return
			}

			items := catalog.waitFor(t, test.expectedItems, webhookTimeout)
			require.Len(t, items, test.expectedItems)
			test.check(t, items, upstream)
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}
