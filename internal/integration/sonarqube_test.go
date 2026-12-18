// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sonarqubeUpstreamDir    = "testdata/upstream/sonarqube"
	sonarqubeWebhookPath    = "/sonarqube/webhook"
	sonarqubeSignatureKey   = "X-Sonar-Webhook-HMAC-SHA256"
	sonarqubeAPIVersion     = "sonarqube.mia-platform.eu/v1"
	sonarqubeIssuesPath     = "/api/issues/search"
	sonarqubeStorefrontKey  = "acme-widgets:storefront"
	sonarqubePartOfTypeRef  = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
	sonarqubeIssuesFamily   = "issues"
	sonarqubeRunsFamily     = "runs"
	sonarqubeRelationsLabel = relationshipsAPIVersion + " relationships"
)

// sonarqubeConfig points the SonarQube source at upstream with SCM links disabled, the webhook at
// the shared secret, and the Catalog destination at catalog.
func sonarqubeConfig(upstream *fakeUpstream, catalog *fakeCatalog) *configDocument {
	doc := newDocument("sonarqube", catalog)
	doc.Source["connection"] = map[string]any{
		"authMethod": "token",
		"parameters": map[string]any{"url": upstream.baseURL()},
		"secrets":    map[string]any{"token": doc.envSecret("SONARQUBE_TOKEN", "test-token")},
	}
	doc.Source["scm"] = map[string]any{"provider": "none"}
	doc.Source["webhook"] = map[string]any{"secret": doc.envSecret("SONARQUBE_WEBHOOK_SECRET", webhookSecret)}
	return doc
}

// sonarqubeUnsignedWebhook accepts unsigned deliveries, without a webhook secret.
func sonarqubeUnsignedWebhook(doc *configDocument) {
	delete(doc.env, "SONARQUBE_WEBHOOK_SECRET")
	doc.Source["webhook"] = map[string]any{"allowUnsigned": true}
}

// sonarqubeRoutes returns overrides followed by the fixture routes, so that an override answers
// first.
func sonarqubeRoutes(t *testing.T, overrides ...route) []route {
	t.Helper()

	return append(overrides, loadRoutes(t, sonarqubeUpstreamDir)...)
}

// sonarqubeRoute builds a route answering path and query with status and a fixture body of the
// sonarqube directory.
func sonarqubeRoute(t *testing.T, path string, query map[string]string, status int, bodyFile string) route {
	t.Helper()

	body, err := os.ReadFile(filepath.Join(sonarqubeUpstreamDir, bodyFile))
	require.NoError(t, err)
	return route{Method: http.MethodGet, Path: path, Query: query, Status: status, body: body}
}

// sonarqubeSignature signs body as SonarQube does: bare hex of HMAC-SHA256 with the secret.
func sonarqubeSignature(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// sonarqubeRunField returns the spec field key of every run item.
func sonarqubeRunField(t *testing.T, items []map[string]any, key string) []any {
	t.Helper()
	return specValues(t, itemsOf(items, sonarqubeAPIVersion, sonarqubeRunsFamily), key)
}

// TestSonarQubeSync covers ibdm sync sonarqube, and the dependency claims of the "Internal
// Mappings and Their Dependencies" section of docs/how-to/120_sonarqube-source.md.
func TestSonarQubeSync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		mappings         mappingsBlock
		overrides        func(t *testing.T) []route
		expectedExitCode int
		golden           string
		check            func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream)
	}{
		"all internal mappings": {
			mappings: includeAll(),
			golden:   "sonarqube/all",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{
					sonarqubeAPIVersion + " " + sonarqubeRunsFamily:   2,
					sonarqubeAPIVersion + " " + sonarqubeIssuesFamily: 2,
					sonarqubeRelationsLabel:                           2,
				}, countItems(items), "one run per project, the two storefront issues, one part-of relationship per issue")
				assert.Equal(t, []any{float64(0), float64(2)}, sortedNumbers(t, sonarqubeRunField(t, items, "issuesRead")), "the runs carry their issue counts")
				for _, relationship := range itemsOf(items, relationshipsAPIVersion, "relationships") {
					assert.Equal(t, sonarqubePartOfTypeRef, relationship["data"].(map[string]any)["typeRef"])
				}
				assertRelationshipsResolve(t, items)
				assert.Equal(t, 2, upstream.calls(http.MethodGet, sonarqubeIssuesPath), "one issue search per project")
			},
		},
		"runs alone read no issue": {
			mappings: include("runs"),
			golden:   "sonarqube/runs-only",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{sonarqubeAPIVersion + " " + sonarqubeRunsFamily: 2}, countItems(items))
				assert.Zero(t, upstream.calls(http.MethodGet, sonarqubeIssuesPath), "no issue is read")
				for _, key := range []string{"issuesRead", "truncated", "issueCounts"} {
					assert.Equal(t, []any{nil, nil}, sonarqubeRunField(t, items, key), "%s is null when issues are not selected", key)
				}
			},
		},
		"issues alone have no relationship to a run": {
			mappings: include("issues"),
			golden:   "sonarqube/issues-only",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{sonarqubeAPIVersion + " " + sonarqubeIssuesFamily: 2}, countItems(items),
					"the part-of relationship is not created: the run key is only computed when runs are selected")
				assert.Equal(t, 2, upstream.calls(http.MethodGet, sonarqubeIssuesPath))
			},
		},
		"a failing project is logged, the others are written, and the sync fails at the end": {
			mappings: includeAll(),
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{sonarqubeRoute(t, sonarqubeIssuesPath, map[string]string{"components": sonarqubeStorefrontKey},
					http.StatusInternalServerError, "error-server.json")}
			},
			expectedExitCode: 1,
			golden:           "sonarqube/project-failure",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, 1, countLogs(run.logs, levelError, "error syncing project"))
				assert.Equal(t, map[string]int{sonarqubeAPIVersion + " " + sonarqubeRunsFamily: 2}, countItems(items),
					"both runs are written; the storefront issues could not be read, the backoffice has none")
				assert.ElementsMatch(t, []any{nil, float64(0)}, sonarqubeRunField(t, items, "issuesRead"),
					"the storefront run is written without counts")
				assert.Equal(t, 2, upstream.calls(http.MethodGet, sonarqubeIssuesPath), "the backoffice is read after the storefront failed")
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var overrides []route
			if test.overrides != nil {
				overrides = test.overrides(t)
			}
			upstream := newFakeUpstream(t, sonarqubeRoutes(t, overrides...))
			catalog := newFakeCatalog(t)

			run := runIBDM(t, sonarqubeConfig(upstream, catalog).withMappings(test.mappings), "sync")
			require.Equal(t, test.expectedExitCode, run.exitCode, "stderr:\n%s", run.stderr)

			test.check(t, run, catalog.received(), upstream)
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}

// sortedNumbers returns the numeric values sorted, failing on any other value.
func sortedNumbers(t *testing.T, values []any) []any {
	t.Helper()

	numbers := make([]float64, 0, len(values))
	for _, value := range values {
		number, ok := value.(float64)
		require.True(t, ok, "%v is not a number", value)
		numbers = append(numbers, number)
	}
	slices.Sort(numbers)
	sorted := make([]any, 0, len(numbers))
	for _, number := range numbers {
		sorted = append(sorted, number)
	}
	return sorted
}

// TestSonarQubeWebhook covers ibdm run sonarqube end to end, and the webhook claim of the
// dependency section of docs/how-to/120_sonarqube-source.md.
func TestSonarQubeWebhook(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		mappings      mappingsBlock
		configure     func(*configDocument)
		payload       string
		secret        string
		unsigned      bool
		expectedCode  int
		expectedItems int
		golden        string
		check         func(t *testing.T, items []map[string]any, upstream *fakeUpstream)
	}{
		"a signed successful analysis records the run and its issues": {
			mappings:      includeAll(),
			payload:       "analysis-success.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1 + 2 + 2,
			golden:        "sonarqube/webhook-analysis-success",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{
					sonarqubeAPIVersion + " " + sonarqubeRunsFamily:   1,
					sonarqubeAPIVersion + " " + sonarqubeIssuesFamily: 2,
					sonarqubeRelationsLabel:                           2,
				}, countItems(items))
				assertRelationshipsResolve(t, items)
				require.Len(t, upstream.received(), 1, "the issues of the analysed branch are the only read")
				assert.Equal(t, sonarqubeIssuesPath, upstream.received()[0].Path)
				assert.Contains(t, upstream.received()[0].Query, "branch=main")
			},
		},
		"a failed analysis records only its run": {
			mappings:      includeAll(),
			payload:       "analysis-failed.json",
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "sonarqube/webhook-analysis-failed",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{sonarqubeAPIVersion + " " + sonarqubeRunsFamily: 1}, countItems(items))
				assert.Equal(t, []any{"FAILED"}, sonarqubeRunField(t, items, "status"))
				assert.Empty(t, upstream.received(), "no issue is read for an analysis that did not complete")
			},
		},
		"issues alone ignore a failed analysis": {
			mappings:     include("issues"),
			payload:      "analysis-failed.json",
			expectedCode: http.StatusNoContent,
		},
		"a badly signed delivery is refused": {
			mappings:     includeAll(),
			payload:      "analysis-success.json",
			secret:       "not-the-webhook-secret",
			expectedCode: http.StatusInternalServerError,
		},
		"an unsigned delivery is refused while a secret is set": {
			mappings:     includeAll(),
			payload:      "analysis-success.json",
			unsigned:     true,
			expectedCode: http.StatusInternalServerError,
		},
		"an unsigned delivery is accepted when explicitly allowed without a secret": {
			mappings:      include("runs"),
			configure:     sonarqubeUnsignedWebhook,
			payload:       "analysis-success.json",
			unsigned:      true,
			expectedCode:  http.StatusNoContent,
			expectedItems: 1,
			golden:        "sonarqube/webhook-unsigned-runs",
			check: func(t *testing.T, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Equal(t, map[string]int{sonarqubeAPIVersion + " " + sonarqubeRunsFamily: 1}, countItems(items))
				assert.Empty(t, upstream.received())
			},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, loadRoutes(t, sonarqubeUpstreamDir))
			catalog := newFakeCatalog(t)
			doc := sonarqubeConfig(upstream, catalog).withMappings(test.mappings)
			if test.configure != nil {
				test.configure(doc)
			}
			proc := startIBDM(t, doc)

			secret := test.secret
			if secret == "" {
				secret = webhookSecret
			}
			body := webhookPayload(t, "sonarqube", test.payload)
			header := http.Header{}
			if !test.unsigned {
				header.Set(sonarqubeSignatureKey, sonarqubeSignature(body, secret))
			}

			require.Equal(t, test.expectedCode, postWebhook(t, proc, sonarqubeWebhookPath, header, body))
			if test.expectedItems == 0 {
				assertNothingArrives(t, catalog)
				assert.Empty(t, upstream.received())
				return
			}

			items := catalog.waitFor(t, test.expectedItems, webhookTimeout)
			require.Len(t, items, test.expectedItems)
			test.check(t, items, upstream)
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}
