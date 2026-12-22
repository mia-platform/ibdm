// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	p4samdUpstreamDir    = "testdata/upstream/p4samd"
	p4samdAPIVersion     = "p4samd.mia-care.io/v1"
	p4samdProductPath    = "/api/v1/projects/000000a1-0000-4000-8000-000000000000"
	p4samdTokenPath      = "/oauth/token"
	p4samdRelationsLabel = relationshipsAPIVersion + " relationships"
)

// p4samdEnv points the P4SaMD source at upstream and the Catalog destination at catalog.
func p4samdEnv(upstream *fakeUpstream, catalog *fakeCatalog) map[string]string {
	env := catalog.env()
	env["P4SAMD_URL"] = upstream.baseURL()
	env["P4SAMD_PUBLIC_URL"] = "https://p4samd.example.com"
	env["P4SAMD_CLIENT_ID"] = "test-client"
	env["P4SAMD_CLIENT_SECRET"] = "test-secret"
	return env
}

// p4samdRoute builds a route answering path with status and a fixture body of the p4samd directory.
func p4samdRoute(t *testing.T, method, path string, status int, bodyFile string) route {
	t.Helper()

	body, err := os.ReadFile(filepath.Join(p4samdUpstreamDir, bodyFile))
	require.NoError(t, err)
	return route{Method: method, Path: path, Status: status, body: body}
}

// p4samdLabel returns the label countItems gives to the items of family.
func p4samdLabel(family string) string {
	return p4samdAPIVersion + " " + family
}

// TestP4SaMDSync covers ibdm sync p4samd, and the claims of docs/how-to/160_p4samd-source.md about
// the mappings, the test scope and the failures.
func TestP4SaMDSync(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		args             []string
		env              map[string]string
		overrides        func(t *testing.T) []route
		expectedExitCode int
		golden           string
		check            func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream)
	}{
		"all internal mappings": {
			args:   []string{"--include-internal-mappings=all"},
			golden: "p4samd/all",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{
					p4samdLabel("products"):              2,
					p4samdLabel("requirements"):          3,
					p4samdLabel("risks"):                 1,
					p4samdLabel("controlmeasures"):       1,
					p4samdLabel("testcases"):             1,
					p4samdLabel("softwareitems"):         3,
					p4samdLabel("vulnerabilityfindings"): 2,
					p4samdLabel("sboms"):                 1,
					p4samdLabel("documents"):             2,
					p4samdRelationsLabel:                 14 + 2 + 9,
				}, countItems(items))
				assertRelationshipsResolve(t, items)
				assert.Equal(t, 1, upstream.calls(http.MethodPost, p4samdTokenPath), "one token serves the whole sync")
			},
		},
		"requirements alone read nothing else": {
			args:   []string{"--include-internal-mappings=requirements"},
			golden: "p4samd/requirements-only",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{p4samdLabel("requirements"): 3, p4samdRelationsLabel: 3}, countItems(items),
					"the relationships to the product are written even if the product is not")
				assert.Zero(t, upstream.calls(http.MethodGet, p4samdProductPath+"/risks"))
			},
		},
		"every test case of one product": {
			args: []string{"--include-internal-mappings=test-cases"},
			env: map[string]string{
				"P4SAMD_TEST_SCOPE":  "all",
				"P4SAMD_PROJECT_IDS": "000000a1-0000-4000-8000-000000000000",
			},
			golden: "p4samd/test-scope-all",
			check: func(t *testing.T, run result, items []map[string]any, upstream *fakeUpstream) {
				t.Helper()
				assert.Zero(t, countLogsAtLevel(run.logs, levelError), "stderr:\n%s", run.stderr)
				assert.Equal(t, map[string]int{p4samdLabel("testcases"): 3, p4samdRelationsLabel: 3}, countItems(items))
				assert.Zero(t, upstream.calls(http.MethodGet, "/api/v1/projects"), "a configured product is not listed")
			},
		},
		"a failing list is logged, the rest is written, and the sync fails at the end": {
			args: []string{"--include-internal-mappings=all"},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{p4samdRoute(t, http.MethodGet, p4samdProductPath+"/requirements", http.StatusInternalServerError, "error-server.json")}
			},
			expectedExitCode: 1,
			golden:           "p4samd/requirements-failure",
			check: func(t *testing.T, run result, items []map[string]any, _ *fakeUpstream) {
				t.Helper()
				assert.Equal(t, 1, countLogs(run.logs, levelError, "error syncing the requirements"), "stderr:\n%s", run.stderr)
				assert.NotContains(t, run.stderr, "REGULATED-TEXT", "the message of the error is not reported")
				assert.Empty(t, itemsOf(items, p4samdAPIVersion, "requirements"))
				assert.Len(t, itemsOf(items, p4samdAPIVersion, "risks"), 1)
				assertRelationshipsResolve(t, items)
			},
		},
		"refused credentials write nothing": {
			args: []string{"--include-internal-mappings=all"},
			overrides: func(t *testing.T) []route {
				t.Helper()
				return []route{p4samdRoute(t, http.MethodPost, p4samdTokenPath, http.StatusUnauthorized, "error-credentials.json")}
			},
			expectedExitCode: 1,
			golden:           "p4samd/refused-credentials",
			check: func(t *testing.T, run result, items []map[string]any, _ *fakeUpstream) {
				t.Helper()
				assert.Empty(t, items)
				assert.Contains(t, run.stderr, "invalid_client")
				assert.NotContains(t, run.stderr, "test-secret")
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
			upstream := newFakeUpstream(t, append(overrides, loadRoutes(t, p4samdUpstreamDir)...))
			catalog := newFakeCatalog(t)
			env := p4samdEnv(upstream, catalog)
			for key, value := range test.env {
				env[key] = value
			}

			run := runIBDM(t, env, append([]string{"sync", "p4samd"}, test.args...)...)
			require.Equal(t, test.expectedExitCode, run.exitCode, "stderr:\n%s", run.stderr)

			items := catalog.received()
			test.check(t, run, items, upstream)
			assert.NotContains(t, canonical(items), "REGULATED-TEXT", "regulated text never reaches the Catalog")
			assertGolden(t, test.golden, catalog, upstream)
		})
	}
}
