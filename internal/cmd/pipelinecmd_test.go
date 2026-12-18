// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/runconfig"
	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	// jenkinsTestDocument is a valid document of the sync-only jenkins integration.
	jenkinsTestDocument = `{
  "version": 1,
  "source": {
    "type": "jenkins",
    "connection": {
      "authMethod": "api-token",
      "parameters": {"url": "https://ci.example.com", "username": "my-user"},
      "secrets": {"api-token": "my-token"}
    }
  },
  "destination": {"type": "stdout"}
}`

	// githubTestDocument is a valid document of the github integration.
	githubTestDocument = `{
  "version": 1,
  "source": {
    "type": "github",
    "connection": {"authMethod": "pat", "secrets": {"token": "my-token"}},
    "organization": "my-org",
    "webhook": {"secret": "my-webhook-secret"}
  },
  "destination": {"type": "stdout"}
}`
)

// writeDocument writes content to a file of a new temporary directory and returns its path.
func writeDocument(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// withBlock adds block, a member of the top-level object such as `"log": {"level": "debug"}`, to
// document.
func withBlock(document, block string) string {
	return strings.Replace(document, `"destination": {"type": "stdout"}`, `"destination": {"type": "stdout"}, `+block, 1)
}

// missingPath returns a path of a new temporary directory where no file exists.
func missingPath(t *testing.T) string {
	t.Helper()

	return filepath.Join(t.TempDir(), "config.json")
}

// commandOutput is what a command wrote and returned.
type commandOutput struct {
	stdout string
	stderr string
	logs   string
	err    error
}

// executeCommand runs cmd with args and stdin, with a logger writing to its own buffer.
func executeCommand(t *testing.T, cmd *cobra.Command, stdin string, args ...string) commandOutput {
	t.Helper()

	stdout, stderr, logs := new(bytes.Buffer), new(bytes.Buffer), new(bytes.Buffer)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetUsageTemplate("usage string")
	cmd.SetArgs(args)

	err := cmd.ExecuteContext(logger.WithContext(t.Context(), logger.NewLogger(logs)))
	return commandOutput{stdout: stdout.String(), stderr: stderr.String(), logs: logs.String(), err: err}
}

func TestPipelineCmds(t *testing.T) {
	t.Parallel()

	newCommands := map[string]func(string) *cobra.Command{
		"run":  newRunCmd,
		"sync": newSyncCmd,
	}

	for name, newCommand := range newCommands {
		t.Run(name+": no document at the default path", func(t *testing.T) {
			t.Parallel()

			defaultPath := missingPath(t)
			output := executeCommand(t, newCommand(defaultPath), "")
			require.ErrorIs(t, output.err, errMissingDocument)
			assert.Equal(t, "no configuration document at "+defaultPath+"; pass --config <file>; ibdm reads a JSON document since v0.21.0, "+
				"see "+upgradePageURL+"\n", output.stderr)
			assert.Empty(t, output.stdout, "no usage")
		})

		t.Run(name+": a missing document given with --config", func(t *testing.T) {
			t.Parallel()

			output := executeCommand(t, newCommand(missingPath(t)), "", "--config", missingPath(t))
			require.ErrorIs(t, output.err, os.ErrNotExist)
			assert.NotErrorIs(t, output.err, errMissingDocument)
			assert.Contains(t, output.stderr, "cannot read the configuration document: ")
		})

		t.Run(name+": the document at the default path", func(t *testing.T) {
			t.Parallel()

			output := executeCommand(t, newCommand(writeDocument(t, githubTestDocument)), "")
			require.NoError(t, output.err, output.stderr)
			assert.Contains(t, output.logs, "github: no mappings selected, nothing to do")
		})

		t.Run(name+": a document on the standard input", func(t *testing.T) {
			t.Parallel()

			output := executeCommand(t, newCommand(missingPath(t)), githubTestDocument, "--config", "-")
			require.NoError(t, output.err, output.stderr)
			assert.Contains(t, output.logs, "github: no mappings selected, nothing to do")
		})

		t.Run(name+": a positional argument is refused with the usage", func(t *testing.T) {
			t.Parallel()

			output := executeCommand(t, newCommand(missingPath(t)), "", "github")
			require.Error(t, output.err)
			assert.Contains(t, output.stderr, `unknown command "github"`)
			assert.Equal(t, "usage string", output.stdout)
		})

		t.Run(name+": a removed flag is refused", func(t *testing.T) {
			t.Parallel()

			output := executeCommand(t, newCommand(missingPath(t)), "", "--local-output")
			require.Error(t, output.err)
			assert.Contains(t, output.err.Error(), "unknown flag: --local-output")
		})

		t.Run(name+": an unknown field is refused with its path", func(t *testing.T) {
			t.Parallel()

			document := strings.Replace(githubTestDocument, `"version": 1,`, `"version": 1, "sources": [],`, 1)
			output := executeCommand(t, newCommand(writeDocument(t, document)), "")
			require.ErrorIs(t, output.err, settings.ErrInvalidConfiguration)
			assert.Equal(t, "invalid configuration: /sources: unknown field\n", output.stderr)
		})
	}
}

func TestPipelineCmdsModes(t *testing.T) {
	t.Parallel()

	output := executeCommand(t, newRunCmd(writeDocument(t, jenkinsTestDocument)), "")
	require.ErrorIs(t, output.err, settings.ErrInvalidConfiguration)
	assert.Equal(t, "invalid configuration: invalid setting: jenkins does not support run: it supports sync only\n", output.stderr)

	withoutWebhook := strings.Replace(githubTestDocument, `,
    "webhook": {"secret": "my-webhook-secret"}`, "", 1)
	output = executeCommand(t, newRunCmd(writeDocument(t, withoutWebhook)), "")
	require.ErrorIs(t, output.err, settings.ErrMissingSetting, "the rules of run mode apply even when no mapping is selected")
	assert.Equal(t, "invalid configuration: missing setting: /source/webhook/secret: required in run mode\n", output.stderr)

	output = executeCommand(t, newSyncCmd(writeDocument(t, withoutWebhook)), "")
	require.NoError(t, output.err, "sync does not need the webhook secret")
}

func TestPipelineCmdsLogLevel(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		log           string
		expectedDebug bool
	}{
		"info by default": {},
		"debug": {
			log:           `"log": {"level": "debug"}`,
			expectedDebug: true,
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			document := githubTestDocument
			if test.log != "" {
				document = withBlock(document, test.log)
			}
			logs := new(bytes.Buffer)
			log := logger.NewLogger(logs)
			cmd := newSyncCmd(writeDocument(t, document))
			cmd.SetOut(new(bytes.Buffer))
			cmd.SetErr(new(bytes.Buffer))
			cmd.SetArgs(nil)
			require.NoError(t, cmd.ExecuteContext(logger.WithContext(t.Context(), log)))

			log.Debug("debug line after the document is loaded")
			assert.Equal(t, test.expectedDebug, strings.Contains(logs.String(), "debug line after the document is loaded"))
		})
	}
}

func TestPipelineCmdsHelpListsTheIntegrationsOfTheirMode(t *testing.T) {
	t.Parallel()

	assert.Contains(t, RunCmd().Long, "- github: GitHub integration")
	assert.NotContains(t, RunCmd().Long, "- jenkins:")
	assert.Contains(t, SyncCmd().Long, "- jenkins: Jenkins integration")
	assert.Equal(t, "run [--config <file>]", RunCmd().Use)
	assert.Equal(t, "sync [--config <file>]", SyncCmd().Use)
	assert.Equal(t, DefaultConfigPath, RunCmd().Flag(configFlagName).DefValue)
}

// TestIntegrationsMatchInternalMappings keeps the integrations and the internal mapping registry in
// step: an integration is a system source iff ibdm ships mappings for it. Every integration
// supports sync, and every integration runs in run mode too, except those declared in
// syncOnlySources.
func TestIntegrationsMatchInternalMappings(t *testing.T) {
	t.Parallel()

	syncOnlySources := []string{"jenkins"}
	var syncSources, runSources []string
	for _, integration := range runconfig.Integrations() {
		if integration.SupportsSync {
			syncSources = append(syncSources, integration.Name)
		}
		if integration.SupportsRun {
			runSources = append(runSources, integration.Name)
		}
	}

	require.Equal(t, mappings.Sources(), syncSources)
	require.Equal(t, slices.DeleteFunc(mappings.Sources(), func(name string) bool {
		return slices.Contains(syncOnlySources, name)
	}), runSources)
}
