// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// baselineBinEnv names the ibdm binary of the previous release.
	baselineBinEnv = "IBDM_BASELINE_BIN"
	// baselineMappingsEnv names the docs/mappings directory of the previous release.
	baselineMappingsEnv = "IBDM_BASELINE_MAPPINGS"
)

// baselineCase is the full-selection sync of one integration, run by both binaries.
type baselineCase struct {
	// slug is the integration name: the source type and the mapping directory.
	slug        string
	upstreamDir string
	// previousEnv returns the variables that configure the source in the previous release, which
	// reads its configuration from the environment.
	previousEnv func(upstream *fakeUpstream) map[string]string
	// config returns the configuration document of this binary.
	config func(upstream *fakeUpstream, catalog *fakeCatalog) *configDocument
}

// baselineCases lists the nine integrations the fakes can serve, with the fixtures, the
// environment and the document of their full-selection sync scenario.
var baselineCases = []baselineCase{
	{slug: "azure-devops", upstreamDir: azuredevopsUpstreamDir, config: azuredevopsConfig,
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{"AZURE_DEVOPS_ORGANIZATION_URL": upstream.baseURL() + "/acme-widgets", "AZURE_DEVOPS_PERSONAL_TOKEN": "test-token"}
		}},
	{slug: "bitbucket", upstreamDir: bitbucketUpstreamDir, config: bitbucketConfig,
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{"BITBUCKET_URL": upstream.baseURL(), "BITBUCKET_ACCESS_TOKEN": "test-token"}
		}},
	{slug: "console", upstreamDir: consoleUpstreamDir, config: consoleConfig,
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{"CONSOLE_ENDPOINT": upstream.baseURL() + consoleAPIPrefix}
		}},
	{slug: "github", upstreamDir: githubUpstreamDir, config: githubConfig,
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{"GITHUB_URL": upstream.baseURL(), "GITHUB_TOKEN": "test-token", "GITHUB_ORG": "acme-widgets"}
		}},
	{slug: "gitlab", upstreamDir: gitlabUpstreamDir, config: gitlabConfig,
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{"GITLAB_BASE_URL": upstream.baseURL(), "GITLAB_TOKEN": "test-token"}
		}},
	{slug: "k8s", upstreamDir: k8sUpstreamDir, config: k8sConfig,
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{
				"HTTP_PROXY": upstream.baseURL(), "NO_PROXY": "127.0.0.1,localhost",
				"K8S_API_SERVER": k8sAPIServer, "K8S_BEARER_TOKEN": "test-token",
			}
		}},
	{slug: "nexus", upstreamDir: nexusUpstreamDir,
		config: func(upstream *fakeUpstream, catalog *fakeCatalog) *configDocument {
			return nexusConfig(upstream, catalog, "")
		},
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{
				"NEXUS_URL_SCHEMA": "http", "NEXUS_URL_HOST": strings.TrimPrefix(upstream.baseURL(), "http://"),
				"NEXUS_TOKEN_NAME": "test-token-name", "NEXUS_TOKEN_PASSCODE": "test-token-passcode",
			}
		}},
	{slug: "sonarqube", upstreamDir: sonarqubeUpstreamDir, config: sonarqubeConfig,
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{"SONARQUBE_URL": upstream.baseURL(), "SONARQUBE_TOKEN": "test-token", "SONARQUBE_SCM_PROVIDER": "none"}
		}},
	{slug: "sysdig", upstreamDir: sysdigPagedUpstreamDir,
		config: func(upstream *fakeUpstream, catalog *fakeCatalog) *configDocument {
			doc := sysdigConfig(upstream, catalog)
			doc.Source["pageSize"] = 2
			return doc
		},
		previousEnv: func(upstream *fakeUpstream) map[string]string {
			return map[string]string{
				"SYSDIG_URL": upstream.baseURL(), "SYSDIG_API_TOKEN": "test-token",
				"SYSDIG_BASE_URL": upstream.baseURL(), "SYSDIG_BEARER_TOKEN": "test-bearer-token", "SYSDIG_PAGE_SIZE": "2",
			}
		}},
}

// TestBaseline compares this branch with a previous release: for every integration the fakes can
// serve, the previous binary, configured with environment variables and the mapping files it
// shipped (--mapping-file docs/mappings/<integration>), and this binary, configured with a document
// selecting all its internal mappings, must send the same items to the Catalog and make the same
// upstream requests.
//
// It is skipped unless IBDM_BASELINE_BIN and IBDM_BASELINE_MAPPINGS are set. To prepare them
// without touching the git state of the repository:
//
//	git fetch origin
//	mkdir -p .tmp/baseline
//	git archive origin/main | tar -x -C .tmp/baseline
//	(cd .tmp/baseline && go build -o ibdm .)
//	IBDM_BASELINE_BIN=$PWD/.tmp/baseline/ibdm IBDM_BASELINE_MAPPINGS=$PWD/.tmp/baseline/docs/mappings \
//	  go test -tags=integration -race -count=1 -run TestBaseline ./internal/integration/...
func TestBaseline(t *testing.T) {
	t.Parallel()

	baselineBinary := os.Getenv(baselineBinEnv)
	baselineMappings := os.Getenv(baselineMappingsEnv)
	if baselineBinary == "" || baselineMappings == "" {
		t.Skipf("set %s and %s to compare with a previous release", baselineBinEnv, baselineMappingsEnv)
	}

	for _, test := range baselineCases {
		t.Run(test.slug, func(t *testing.T) {
			t.Parallel()

			mappingDir := filepath.Join(baselineMappings, test.slug)
			_, err := os.Stat(mappingDir)
			require.NoError(t, err, "the previous release has no mappings for %s", test.slug)

			// One upstream for both runs: identifiers that hash its address, such as those of
			// Nexus, are then the same in both.
			upstream := newFakeUpstream(t, loadRoutes(t, test.upstreamDir))
			baselineCatalog := newFakeCatalog(t)
			currentCatalog := newFakeCatalog(t)

			previousEnv := test.previousEnv(upstream)
			previousEnv["MIA_CATALOG_ENDPOINT"] = baselineCatalog.endpoint()
			baseline := runBinary(t, baselineBinary, previousEnv, "sync", test.slug, "--mapping-file", mappingDir)
			require.Equal(t, 0, baseline.exitCode, "previous release; stderr:\n%s", baseline.stderr)
			baselineRequests := len(upstream.received())

			current := runIBDM(t, test.config(upstream, currentCatalog).withMappings(includeAll()), "sync")
			require.Equal(t, 0, current.exitCode, "this branch; stderr:\n%s", current.stderr)

			replacer := strings.NewReplacer(
				hostOf(t, baselineCatalog.server.URL), catalogPlaceholder,
				hostOf(t, currentCatalog.server.URL), catalogPlaceholder,
				hostOf(t, upstream.server.URL), upstreamPlaceholder,
			)
			requests := upstream.received()
			expected := normalise(golden{CatalogItems: baselineCatalog.received(), UpstreamRequests: requests[:baselineRequests]}, replacer)
			actual := normalise(golden{CatalogItems: currentCatalog.received(), UpstreamRequests: requests[baselineRequests:]}, replacer)

			require.NotEmpty(t, expected.CatalogItems, "the previous release wrote nothing: the comparison would prove nothing")
			assert.Equal(t, expected.CatalogItems, actual.CatalogItems, "items sent to the Catalog")
			assert.Equal(t, expected.UpstreamRequests, actual.UpstreamRequests, "requests to the upstream")
		})
	}
}
