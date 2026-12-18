// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/runconfig"
	"github.com/mia-platform/ibdm/internal/settings"
)

// unsetVariable is the name of an environment variable no test sets.
const unsetVariable = "IBDM_CMD_TEST_UNSET_VARIABLE"

func TestConfigSchemaCmd(t *testing.T) {
	t.Parallel()

	expected, err := runconfig.BundledSchema()
	require.NoError(t, err)

	output := executeCommand(t, newConfigCmd(missingPath(t)), "", "schema")
	require.NoError(t, output.err)
	assert.Equal(t, string(expected), output.stdout)
	assert.Empty(t, output.stderr)
}

func TestConfigValidateCmd(t *testing.T) {
	t.Parallel()

	withoutWebhook := strings.Replace(githubTestDocument, `,
    "webhook": {"secret": "my-webhook-secret"}`, "", 1)
	envToken := strings.Replace(githubTestDocument, `"token": "my-token"`, `"token": {"type": "env", "key": "`+unsetVariable+`"}`, 1)

	testCases := map[string]struct {
		document       string
		args           []string
		expectedError  error
		expectedStdout string
		expectedStderr string
	}{
		"a valid document": {
			document:       githubTestDocument,
			expectedStdout: "the configuration document is valid\n",
		},
		"without a mode, the rules of each mode are warnings": {
			document:       withoutWebhook,
			expectedStdout: "warning (run): missing setting: /source/webhook/secret: required in run mode\nthe configuration document is valid\n",
		},
		"without a mode, a mode the integration lacks is reported": {
			document:       jenkinsTestDocument,
			expectedStdout: "jenkins: supports sync only\nthe configuration document is valid\n",
		},
		"with a mode, its rules are errors": {
			document:       withoutWebhook,
			args:           []string{"--mode", "run"},
			expectedError:  settings.ErrMissingSetting,
			expectedStderr: "invalid configuration: missing setting: /source/webhook/secret: required in run mode\n",
		},
		"with a mode, the rules of the other mode are not checked": {
			document:       withoutWebhook,
			args:           []string{"--mode", "sync"},
			expectedStdout: "the configuration document is valid\n",
		},
		"a mode the integration lacks is an error": {
			document:       jenkinsTestDocument,
			args:           []string{"--mode", "run"},
			expectedError:  settings.ErrInvalidConfiguration,
			expectedStderr: "invalid configuration: invalid setting: jenkins does not support run: it supports sync only\n",
		},
		"an unknown mode is an error": {
			document:       githubTestDocument,
			args:           []string{"--mode", "watch"},
			expectedError:  errInvalidModeFlag,
			expectedStderr: "invalid --mode \"watch\": it must be sync or run\n",
		},
		"a missing secret is an error": {
			document:       envToken,
			expectedError:  settings.ErrInvalidConfiguration,
			expectedStderr: "invalid configuration: /source/connection/secrets/token: variable not set\n",
		},
		"schema only reads no secret": {
			document:       envToken,
			args:           []string{"--schema-only"},
			expectedStdout: "the configuration document is valid\n",
		},
		"schema only still checks the schema": {
			document:       strings.Replace(envToken, `"organization": "my-org"`, `"organization": ""`, 1),
			args:           []string{"--schema-only"},
			expectedError:  settings.ErrInvalidConfiguration,
			expectedStderr: "invalid configuration: /source/organization: must not be empty\n",
		},
		"a schema error names its path": {
			document:       strings.Replace(githubTestDocument, `"type": "stdout"`, `"type": "queue"`, 1),
			expectedError:  settings.ErrInvalidConfiguration,
			expectedStderr: "invalid configuration: /destination/type: value must be one of 'catalog', 'stdout'\n",
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			args := append([]string{"validate", "--config", writeDocument(t, test.document)}, test.args...)
			output := executeCommand(t, newConfigCmd(missingPath(t)), "", args...)
			if test.expectedError != nil {
				require.ErrorIs(t, output.err, test.expectedError)
			} else {
				require.NoError(t, output.err, output.stderr)
			}
			assert.Equal(t, test.expectedStdout, output.stdout)
			assert.Equal(t, test.expectedStderr, output.stderr)
			assert.NotContains(t, output.stdout+output.stderr+output.logs, "my-token", "secrets are never printed")
		})
	}
}

func TestConfigValidateCmdDocumentSources(t *testing.T) {
	t.Parallel()

	defaultPath := missingPath(t)
	output := executeCommand(t, newConfigCmd(defaultPath), "", "validate")
	require.ErrorIs(t, output.err, errMissingDocument)
	assert.Equal(t, "no configuration document at "+defaultPath+"; pass --config <file>; ibdm reads a JSON document since v0.21.0, "+
		"see "+upgradePageURL+"\n", output.stderr)

	output = executeCommand(t, newConfigCmd(writeDocument(t, githubTestDocument)), "", "validate")
	require.NoError(t, output.err, output.stderr)
	assert.Equal(t, "the configuration document is valid\n", output.stdout)

	output = executeCommand(t, newConfigCmd(defaultPath), githubTestDocument, "validate", "--config", "-")
	require.NoError(t, output.err, output.stderr)
	assert.Equal(t, "the configuration document is valid\n", output.stdout)

	output = executeCommand(t, newConfigCmd(defaultPath), "", "validate", "extra")
	require.Error(t, output.err)
	assert.Contains(t, output.stderr, `unknown command "extra"`)
}
