// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	nexusUpstreamDir = "testdata/upstream/nexus"
	nexusMappingsDir = "testdata/mappings/nexus"
	nexusWebhookPath = "/nexus/webhook"

	nexusSignatureKey = "X-Nexus-Webhook-Signature"
	nexusEventKey     = "X-Nexus-Webhook-Id"
	nexusEventName    = "rm:repository:component"

	nexusAPIVersion = "nexus.mia-platform.eu/v1"

	nexusRepositoriesPath = "/service/rest/v1/repositories"
	nexusDockerHostedPath = "/service/rest/v1/repositories/docker-hosted"
	nexusComponentsPath   = "/service/rest/v1/components"
	nexusCatalogAPIPath   = "/service/rest/v1/components/component-catalog-api"
)

// nexusImages are the name and version of every docker component of the fixtures, with assets
// or not: their identifiers hash the address of the fake, so the golden files store placeholders.
var nexusImages = [][2]string{
	{"acme-widgets/catalog-api", "1.4.0"},
	{"acme-widgets/checkout-api", "2.0.1"},
	{"acme-widgets/orders-worker", "0.9.0"},
}

// nexusConfig points the Nexus source at upstream through its url, and the Catalog destination at
// catalog. A secret enables the webhook signature check.
func nexusConfig(upstream *fakeUpstream, catalog *fakeCatalog, secret string) *configDocument {
	doc := newDocument("nexus", catalog)
	doc.Source["connection"] = map[string]any{
		"authMethod": "user-token",
		"parameters": map[string]any{"url": upstream.baseURL()},
		"secrets": map[string]any{
			"token-name":     doc.envSecret("NEXUS_TOKEN_NAME", "test-token-name"),
			"token-passcode": doc.envSecret("NEXUS_TOKEN_PASSCODE", "test-token-passcode"),
		},
	}
	if secret != "" {
		doc.Source["webhook"] = map[string]any{"secret": doc.envSecret("NEXUS_WEBHOOK_SECRET", secret)}
	}
	return doc
}

// nexusRoutes returns overrides followed by the fixture routes, so that an override answers first.
func nexusRoutes(t *testing.T, overrides ...route) []route {
	t.Helper()

	return append(overrides, loadRoutes(t, nexusUpstreamDir)...)
}

// nexusIdentifier computes the identifier the dockerimages mapping renders: the SHA-256 of
// host/name:version.
func nexusIdentifier(host, name, version string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%s:%s", host, name, version)))
	return hex.EncodeToString(sum[:])
}

// nexusIdentifierReplacements returns the old, new pairs that turn the identifiers of the run
// into stable placeholders.
func nexusIdentifierReplacements(t *testing.T, upstream *fakeUpstream) []string {
	t.Helper()

	host := hostOf(t, upstream.baseURL())
	replacements := make([]string, 0, 2*len(nexusImages))
	for _, image := range nexusImages {
		replacements = append(replacements, nexusIdentifier(host, image[0], image[1]), "<nexus-id "+image[0]+":"+image[1]+">")
	}
	return replacements
}

// nexusSignature signs body as Nexus does: HMAC-SHA1 with the secret, raw hex, no prefix.
func nexusSignature(body []byte, secret string) string {
	mac := hmac.New(sha1.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// nexusItemNames returns the sorted item names of the dockerimages items.
func nexusItemNames(t *testing.T, items []map[string]any) []string {
	t.Helper()

	images := itemsOf(items, nexusAPIVersion, "dockerimages")
	names := make([]string, 0, len(images))
	for _, item := range images {
		metadata, ok := item["metadata"].(map[string]any)
		require.True(t, ok, "item without metadata: %v", item)
		title, ok := metadata["title"].(string)
		require.True(t, ok)
		names = append(names, title)
	}
	return names
}

// TestNexusSync covers ibdm sync nexus end to end.
func TestNexusSync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		mappings         mappingsBlock
		settings         map[string]any
		overrides        []route
		expectedExitCode int
		golden           string
		check            func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream)
	}{
		"all internal mappings, docker components with assets only": {
			mappings: includeAll(),
			golden:   "nexus/all",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				nexusAssertNoErrorLogs(t, run)
				host := hostOf(t, upstream.baseURL())
				assert.ElementsMatch(t, []string{
					host + "/acme-widgets/catalog-api:1.4.0",
					host + "/acme-widgets/checkout-api:2.0.1",
				}, nexusItemNames(t, items), "orders-worker has no asset and widget-core is a maven2 component: neither is emitted")
				for _, item := range items {
					spec, ok := item["data"].(map[string]any)
					require.True(t, ok)
					assert.Equal(t, nexusIdentifier(host, spec["name"].(string), spec["version"].(string)), item["name"],
						"the identifier hashes the host of the url the source runs with")
				}
				assert.Equal(t, 2, nexusComponentRequests(t, upstream, "docker-hosted"), "both pages, linked by the continuationToken")
				assert.Equal(t, 1, nexusComponentRequests(t, upstream, "maven-releases"), "non-docker repositories are still read")
				assertRelationshipsResolve(t, items)
			},
		},
		"a specific repository narrows the walk": {
			mappings: includeAll(),
			settings: map[string]any{"specificRepository": "docker-hosted"},
			golden:   "nexus/specific-repository",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				nexusAssertNoErrorLogs(t, run)
				assert.Len(t, items, 2)
				assert.Equal(t, 1, upstream.calls(http.MethodGet, nexusDockerHostedPath))
				assert.Zero(t, upstream.calls(http.MethodGet, nexusRepositoriesPath), "the repositories are not listed")
				assert.Zero(t, nexusComponentRequests(t, upstream, "maven-releases"))
			},
		},
		"an external mapping on the dockerimage type fans out": {
			mappings: includeAll().withFiles(t, filepath.Join(nexusMappingsDir, "fanout")),
			golden:   "nexus/fanout",
			check: func(t *testing.T, run result, items []map[string]any, _ *fakeUpstream) {
				t.Helper()
				nexusAssertNoErrorLogs(t, run)
				assert.Len(t, itemsOf(items, nexusAPIVersion, "dockerimages"), 2)
				assert.Equal(t, []string{"acme-widgets/catalog-api:1.4.0", "acme-widgets/checkout-api:2.0.1"},
					sortedSpecValues(t, itemsOf(items, externalAPIVersion, "imagetags"), "image"))
			},
		},
		"a failing repository is logged, the others are written, and the sync fails at the end": {
			mappings: includeAll(),
			overrides: []route{{
				Method: http.MethodGet,
				Path:   nexusComponentsPath,
				Query:  map[string]string{"repository": "docker-hosted", "continuationToken": "docker-hosted-page-2"},
				Status: http.StatusInternalServerError,
			}},
			expectedExitCode: 1,
			golden:           "nexus/repository-failure",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, 1, countLogs(run.logs, levelError, "failed to sync docker images for repository"))
				host := hostOf(t, upstream.baseURL())
				assert.Equal(t, []string{host + "/acme-widgets/catalog-api:1.4.0"}, nexusItemNames(t, items),
					"the first page of docker-hosted is written; checkout-api, on the failed second page, is not")
				assert.Equal(t, 2, nexusComponentRequests(t, upstream, "docker-hosted"))
				assert.Equal(t, 1, nexusComponentRequests(t, upstream, "maven-releases"),
					"the next repository is read after docker-hosted failed")
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, nexusRoutes(t, test.overrides...))
			catalog := newFakeCatalog(t)
			doc := nexusConfig(upstream, catalog, "").withMappings(test.mappings)
			for key, value := range test.settings {
				doc.Source[key] = value
			}

			run := runIBDM(t, doc, "sync")
			require.Equal(t, test.expectedExitCode, run.exitCode, "stderr:\n%s", run.stderr)

			test.check(t, run, catalog.received(), upstream)
			assertGolden(t, test.golden, catalog, upstream, nexusIdentifierReplacements(t, upstream)...)
		})
	}
}

// nexusAssertNoErrorLogs fails the test if the run logged an error.
func nexusAssertNoErrorLogs(t *testing.T, run result) {
	t.Helper()

	for _, record := range run.logs {
		assert.NotEqual(t, levelError, record[logLevelKey], "unexpected error log: %v", record)
	}
}

// nexusComponentRequests counts the components requests made for repository, every page included.
func nexusComponentRequests(t *testing.T, upstream *fakeUpstream, repository string) int {
	t.Helper()

	count := 0
	for _, request := range upstream.received() {
		query, err := url.ParseQuery(request.Query)
		require.NoError(t, err)
		if request.Path == nexusComponentsPath && query.Get("repository") == repository {
			count++
		}
	}
	return count
}

// TestNexusWebhook covers ibdm run nexus end to end, with and without a webhook secret.
func TestNexusWebhook(t *testing.T) {
	t.Parallel()

	const nexusWrongSecret = "not-the-webhook-secret"

	testCases := map[string]struct {
		secret        string
		payload       string
		signWith      string
		unsigned      bool
		expectedCode  int
		expectedItems int
		golden        string
		check         func(t *testing.T, items []map[string]any, upstream *fakeUpstream, proc *process)
	}{
		"a signed CREATED event fetches and writes the component": {
			secret:        webhookSecret,
			payload:       "component-created.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "nexus/webhook-component-created",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream, _ *process) {
				t.Helper()
				assert.Equal(t, "upsert", items[0]["operation"])
				assert.Equal(t, 1, upstream.calls(http.MethodGet, nexusCatalogAPIPath))
			},
		},
		"a signed DELETED event deletes without any fetch": {
			secret:        webhookSecret,
			payload:       "component-deleted.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "nexus/webhook-component-deleted",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream, _ *process) {
				t.Helper()
				assert.Equal(t, "delete", items[0]["operation"])
				assert.Equal(t, nexusIdentifier(hostOf(t, upstream.baseURL()), "acme-widgets/checkout-api", "2.0.1"), items[0]["name"],
					"the delete targets the identifier the sync wrote")
				assert.Empty(t, upstream.received())
			},
		},
		"a badly signed event is refused": {
			secret:       webhookSecret,
			payload:      "component-created.json",
			signWith:     nexusWrongSecret,
			expectedCode: http.StatusInternalServerError,
		},
		"an unsigned event is refused when a secret is set": {
			secret:       webhookSecret,
			payload:      "component-created.json",
			unsigned:     true,
			expectedCode: http.StatusInternalServerError,
		},
		"without a secret an unsigned event is accepted": {
			payload:       "component-created.json",
			unsigned:      true,
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "nexus/webhook-component-created",
			check: func(t *testing.T, items []map[string]any, _ *fakeUpstream, _ *process) {
				t.Helper()
				assert.Equal(t, "upsert", items[0]["operation"])
			},
		},
		"without a secret a signed event is refused, documentsCurrentBehaviour": {
			payload:      "component-created.json",
			signWith:     nexusWrongSecret,
			expectedCode: http.StatusInternalServerError,
		},
		"a non-docker component event is ignored": {
			secret:       webhookSecret,
			payload:      "component-created-maven.json",
			expectedCode: http.StatusNoContent,
			check: func(t *testing.T, _ []map[string]any, upstream *fakeUpstream, _ *process) {
				t.Helper()
				assert.Empty(t, upstream.received(), "the component is not fetched")
			},
		},
		"an event without a timestamp is skipped": {
			secret:       webhookSecret,
			payload:      "component-created-no-timestamp.json",
			expectedCode: http.StatusNoContent,
			check: func(t *testing.T, _ []map[string]any, _ *fakeUpstream, proc *process) {
				t.Helper()
				require.Eventually(t, func() bool {
					return countLogs(proc.logs(), levelError, "error processing webhook event") == 1
				}, webhookTimeout, pollInterval)
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, loadRoutes(t, nexusUpstreamDir))
			catalog := newFakeCatalog(t)
			proc := startIBDM(t, nexusConfig(upstream, catalog, test.secret).withMappings(includeAll()))

			body := webhookPayload(t, "nexus", test.payload)
			header := http.Header{nexusEventKey: {nexusEventName}}
			if !test.unsigned {
				signWith := test.signWith
				if signWith == "" {
					signWith = test.secret
				}
				header.Set(nexusSignatureKey, nexusSignature(body, signWith))
			}

			require.Equal(t, test.expectedCode, postWebhook(t, proc, nexusWebhookPath, header, body))
			if test.expectedItems == 0 {
				assertNothingArrives(t, catalog)
				if test.check != nil {
					test.check(t, nil, upstream, proc)
				}
				return
			}

			items := catalog.waitFor(t, test.expectedItems, webhookTimeout)
			require.Len(t, items, test.expectedItems)
			test.check(t, items, upstream, proc)
			assertGolden(t, test.golden, catalog, upstream, nexusIdentifierReplacements(t, upstream)...)
		})
	}
}
