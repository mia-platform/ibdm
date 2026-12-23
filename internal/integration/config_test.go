// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// defaultConfigPath is where ibdm reads its configuration document without --config.
	defaultConfigPath = "/etc/ibdm/config.json"
	// upgradePageURL is the page the missing-document error points to.
	upgradePageURL = "https://github.com/mia-platform/ibdm/blob/v1/main/docs/how-to/005_upgrading-to-v1.0.0.md"

	validLine = "the configuration document is valid\n"

	// notPEMKeyStderr is the error of a privateKeyJwt destination whose private key is not PEM.
	notPEMKeyStderr = "invalid configuration: invalid setting: /destination/auth/privateKey: must hold a PEM private key\n"
)

// withNotPEMPrivateKey makes the destination of doc authenticate with privateKeyJwt and a private
// key that is not PEM.
func withNotPEMPrivateKey(doc *configDocument) {
	doc.Destination["auth"] = map[string]any{
		"method":     "privateKeyJwt",
		"clientId":   "my-client",
		"issuer":     "https://auth.example.com",
		"privateKey": doc.envSecret("CATALOG_PRIVATE_KEY", "my-private-key-value"),
	}
}

// TestMissingDocument covers run, sync and config validate without --config and without a file at
// the default path: one message saying where ibdm looked and how to give it a document.
func TestMissingDocument(t *testing.T) {
	t.Parallel()

	_, err := os.Stat(defaultConfigPath)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Skip("this machine has a file at the default path of the configuration document")
	}

	for _, args := range [][]string{{"run"}, {"sync"}, {"config", "validate"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			result := runCommand(t, nil, args...)
			require.Equal(t, 1, result.exitCode, "stderr:\n%s", result.stderr)
			assert.Equal(t, "no configuration document at "+defaultConfigPath+"; pass --config <file>; "+
				"ibdm reads a JSON document since v1.0.0, see "+upgradePageURL+"\n", result.stderr)
			assert.Empty(t, result.stdout)
		})
	}
}

// TestInvalidDocuments covers documents refused before any traffic, with the JSON path of what is
// wrong and without the value of any secret.
func TestInvalidDocuments(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		command        string
		configure      func(doc *configDocument)
		expectedStderr string
	}{
		"an unknown field": {
			command: "sync",
			configure: func(doc *configDocument) {
				doc.Source["organisation"] = "acme-widgets"
			},
			expectedStderr: "invalid configuration: /source/organisation: unknown field\n",
		},
		"a schema violation": {
			command: "sync",
			configure: func(doc *configDocument) {
				doc.Log["level"] = "verbose"
			},
			expectedStderr: "invalid configuration: /log/level: value must be one of 'trace', 'debug', 'info', 'warn', 'error'\n",
		},
		"a secret whose variable is not set": {
			command: "sync",
			configure: func(doc *configDocument) {
				delete(doc.env, "GITHUB_TOKEN")
			},
			expectedStderr: "invalid configuration: /source/connection/secrets/token: variable not set\n",
		},
		"a rule of run mode": {
			command: "run",
			configure: func(doc *configDocument) {
				delete(doc.Source, "webhook")
			},
			expectedStderr: "invalid configuration: missing setting: /source/webhook/secret: required in run mode\n",
		},
		"a private key that is not PEM": {
			command:        "sync",
			configure:      withNotPEMPrivateKey,
			expectedStderr: notPEMKeyStderr,
		},
		"an endpoint ending with the client id": {
			command: "sync",
			configure: func(doc *configDocument) {
				doc.Destination["endpoint"] = doc.Destination["endpoint"].(string) + "/" + catalogClientID + "/"
			},
			expectedStderr: "invalid configuration: invalid setting: /destination/endpoint: must not end with the client id: remove it, ibdm appends auth.clientId\n",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, nil)
			catalog := newFakeCatalog(t)
			doc := githubConfig(upstream, catalog).withMappings(includeAll())
			test.configure(doc)

			result := runIBDM(t, doc, test.command)
			require.Equal(t, 1, result.exitCode, "stderr:\n%s", result.stderr)
			assert.Equal(t, test.expectedStderr, result.stderr)
			assert.NotContains(t, result.stderr, "test-token")
			assert.Empty(t, upstream.received(), "the source must not be used")
			assert.Empty(t, catalog.received(), "nothing must reach the Catalog")
		})
	}
}

// TestConfigValidate covers ibdm config validate: exit codes, per-mode warnings and the offline
// check of the schema only.
func TestConfigValidate(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		jenkins          bool
		configure        func(doc *configDocument)
		args             []string
		expectedExitCode int
		expectedStdout   string
		expectedStderr   string
	}{
		"a valid document": {
			expectedStdout: validLine,
		},
		"without a mode, a rule of run mode is a warning": {
			configure: func(doc *configDocument) {
				delete(doc.Source, "webhook")
			},
			expectedStdout: "warning (run): missing setting: /source/webhook/secret: required in run mode\n" + validLine,
		},
		"schema only passes without the secrets": {
			configure: func(doc *configDocument) {
				doc.env = map[string]string{}
			},
			args:           []string{"--schema-only"},
			expectedStdout: validLine,
		},
		"without schema only a missing secret is an error": {
			configure: func(doc *configDocument) {
				doc.env = map[string]string{}
			},
			expectedExitCode: 1,
			expectedStderr: "invalid configuration: /destination/auth/clientSecret: variable not set; " +
				"/source/connection/secrets/token: variable not set; /source/webhook/secret: variable not set\n",
		},
		"in sync mode a private key that is not PEM is an error": {
			configure:        withNotPEMPrivateKey,
			args:             []string{"--mode", "sync"},
			expectedExitCode: 1,
			expectedStderr:   notPEMKeyStderr,
		},
		"run mode on jenkins is an error": {
			jenkins:          true,
			args:             []string{"--mode", "run"},
			expectedExitCode: 1,
			expectedStderr:   "invalid configuration: invalid setting: jenkins does not support run: it supports sync only\n",
		},
		"without a mode jenkins is reported as sync only": {
			jenkins:        true,
			expectedStdout: "jenkins: supports sync only\n" + validLine,
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, nil)
			catalog := newFakeCatalog(t)
			doc := githubConfig(upstream, catalog)
			if test.jenkins {
				doc = jenkinsConfig(upstream, catalog)
			}
			if test.configure != nil {
				test.configure(doc)
			}

			args := append([]string{"config", "validate", configFlag, doc.write(t)}, test.args...)
			result := runCommand(t, doc.env, args...)
			require.Equal(t, test.expectedExitCode, result.exitCode, "stderr:\n%s", result.stderr)
			assert.Equal(t, test.expectedStdout, result.stdout)
			assert.Equal(t, test.expectedStderr, result.stderr)
			assert.Empty(t, upstream.received(), "the source must not be used")
			assert.Empty(t, catalog.received(), "nothing must reach the Catalog")
		})
	}
}

// TestConfigSchema covers ibdm config schema: it prints the whole schema, with every integration.
func TestConfigSchema(t *testing.T) {
	t.Parallel()

	result := runCommand(t, nil, "config", "schema")
	require.Equal(t, 0, result.exitCode, "stderr:\n%s", result.stderr)
	assert.Contains(t, result.stdout, `"$id": "urn:ibdm:config:v1"`)
	assert.Contains(t, result.stdout, `"$id": "urn:ibdm:config:v1:source:github"`)
}

// TestStdoutDestination covers the stdout destination: the items are written to the standard output
// and the Catalog receives nothing.
func TestStdoutDestination(t *testing.T) {
	t.Parallel()

	upstream := newFakeUpstream(t, loadRoutes(t, githubUpstreamDir), githubAPIVersionHeader)
	catalog := newFakeCatalog(t)
	doc := githubConfig(upstream, catalog).withMappings(include("repositories"))
	doc.Destination = map[string]any{"type": "stdout"}

	result := runIBDM(t, doc, "sync")
	require.Equal(t, 0, result.exitCode, "stderr:\n%s", result.stderr)
	assert.Equal(t, 3, strings.Count(result.stdout, "Send data:\n"), "one block per repository; stdout:\n%s", result.stdout)
	for _, name := range githubRepositoryNames {
		assert.Contains(t, result.stdout, `"name": "`+name+`"`)
	}
	assert.Empty(t, catalog.received(), "nothing must reach the Catalog")
	assert.NotEmpty(t, upstream.received(), "the source is read")
}

// TestCatalogTenantSelector covers destination.aclContext: every item carries the tenant selector
// header, the base64url encoding without padding of the JSON object of the selector, and no item
// carries it when the document has no selector.
func TestCatalogTenantSelector(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		aclContext   map[string]any
		expectedJSON string
	}{
		"with a tenant selector": {
			aclContext:   map[string]any{"organization": "my-org", "tenant": "my-tenant"},
			expectedJSON: `{"organization":"my-org","tenant":"my-tenant"}`,
		},
		"without a tenant selector": {},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, loadRoutes(t, githubUpstreamDir), githubAPIVersionHeader)
			catalog := newFakeCatalog(t)
			doc := githubConfig(upstream, catalog).withMappings(include("repositories"))
			if test.aclContext != nil {
				doc.Destination["aclContext"] = test.aclContext
			}

			result := runIBDM(t, doc, "sync")
			require.Equal(t, 0, result.exitCode, "stderr:\n%s", result.stderr)

			aclContexts := catalog.receivedACLContexts()
			require.Len(t, aclContexts, len(githubRepositoryNames), "one item per repository")
			for _, values := range aclContexts {
				if test.expectedJSON == "" {
					assert.Empty(t, values, "no tenant selector header without aclContext")
					continue
				}
				require.Len(t, values, 1, "one tenant selector header per item")
				assert.NotContains(t, values[0], "=", "the value has no padding")
				decoded, err := base64.RawURLEncoding.DecodeString(values[0])
				require.NoError(t, err)
				assert.Equal(t, test.expectedJSON, string(decoded))
			}
		})
	}
}

// TestLogLevel covers log.level: the debug records are written only when the document asks for
// them.
func TestLogLevel(t *testing.T) {
	t.Parallel()

	for _, level := range []string{levelInfo, levelDebug} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()

			upstream := newFakeUpstream(t, loadRoutes(t, githubUpstreamDir), githubAPIVersionHeader)
			catalog := newFakeCatalog(t)
			doc := githubConfig(upstream, catalog).withMappings(include("repositories"))
			doc.Log["level"] = level

			result := runIBDM(t, doc, "sync")
			require.Equal(t, 0, result.exitCode, "stderr:\n%s", result.stderr)
			assert.True(t, result.hasLog(levelInfo, "github: using 1 internal mappings and 0 external mappings"))
			if level == levelDebug {
				assert.Positive(t, countLogsAtLevel(result.logs, levelDebug), "stderr:\n%s", result.stderr)
			} else {
				assert.Zero(t, countLogsAtLevel(result.logs, levelDebug), "stderr:\n%s", result.stderr)
			}
		})
	}
}
