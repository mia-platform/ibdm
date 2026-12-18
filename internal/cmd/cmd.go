// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"fmt"
	"strings"

	"github.com/MakeNowJust/heredoc/v2"
	"github.com/spf13/cobra"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/runconfig"
	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	runCmdShort = "start the integration of the configuration document in run mode"
	runCmdLong  = `Start the integration selected by source.type in the configuration document, in run mode.
	The integration receives its data events through a webhook served by ibdm, or reads them from
	an event stream, until ibdm is stopped.
	`
	runCmdExample = `# Run the integration described by the document at the default path
	ibdm run

	# Run the integration described by another document
	ibdm run --config ./github.json`

	syncCmdShort = "run a full sync of the integration of the configuration document"
	syncCmdLong  = `Run a full sync of the integration selected by source.type in the configuration document.
	The synchronization process runs once and uses the syncable mappings only:
	a mapping declaring 'syncable: false' is skipped.
	`
	syncCmdExample = `# Sync the integration described by the document at the default path
	ibdm sync

	# Sync the integration described by another document
	ibdm sync --config ./gitlab.json

	# Write the items to the standard output instead of the destination of the document
	jq '.destination = {"type": "stdout"}' ./gitlab.json | ibdm sync --config -`

	documentHelp = `
	The configuration document is a JSON file read from ` + DefaultConfigPath + `, or from the path
	given with --config ("-" reads the standard input). It selects the integration, configures it,
	the mappings, the destination, the HTTP server of run mode and the log level. Print its JSON
	Schema with 'ibdm config schema' and check a document with 'ibdm config validate'.

	The mappings used are the internal mappings listed in mappings.include, minus the ones listed
	in mappings.exclude, plus every external mapping of mappings.files. List the internal mappings
	with 'ibdm mappings list <integration>'. With no mapping selected, the command exits without
	doing anything.

	The integrations that support this mode are:
	`
)

// pipelineCommand describes a command that loads a configuration document and runs its pipeline.
type pipelineCommand struct {
	name    string
	short   string
	long    string
	example string
	mode    settings.Mode
}

// integrationsHelp lists the integrations that support mode, one per line, in lexical order.
func integrationsHelp(mode settings.Mode) string {
	lines := make([]string, 0)
	for _, integration := range runconfig.Integrations() {
		if integration.Supports(mode) {
			lines = append(lines, fmt.Sprintf("- %s: %s", integration.Name, integration.Description))
		}
	}
	return strings.Join(lines, "\n")
}

// RunCmd returns the Cobra command that starts an integration in run mode.
func RunCmd() *cobra.Command {
	return newRunCmd(DefaultConfigPath)
}

// newRunCmd returns the run command reading the document at defaultPath without --config.
func newRunCmd(defaultPath string) *cobra.Command {
	return newPipelineCmd(pipelineCommand{
		name:    "run",
		short:   runCmdShort,
		long:    runCmdLong,
		example: runCmdExample,
		mode:    settings.ModeRun,
	}, defaultPath)
}

// SyncCmd returns the Cobra command that runs a full sync of an integration.
func SyncCmd() *cobra.Command {
	return newSyncCmd(DefaultConfigPath)
}

// newSyncCmd returns the sync command reading the document at defaultPath without --config.
func newSyncCmd(defaultPath string) *cobra.Command {
	return newPipelineCmd(pipelineCommand{
		name:    "sync",
		short:   syncCmdShort,
		long:    syncCmdLong,
		example: syncCmdExample,
		mode:    settings.ModeSync,
	}, defaultPath)
}

// newPipelineCmd returns the command described by spec.
func newPipelineCmd(spec pipelineCommand, defaultPath string) *cobra.Command {
	document := &documentFlag{defaultPath: defaultPath}
	cmd := &cobra.Command{
		Use:     spec.name + " [--config <file>]",
		Short:   heredoc.Doc(spec.short),
		Long:    heredoc.Doc(spec.long+documentHelp) + integrationsHelp(spec.mode),
		Example: heredoc.Doc(spec.example),

		SilenceErrors: true,
		SilenceUsage:  true,

		Args:              noArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := execute(cmd, document, spec.mode); err != nil {
				return handleError(cmd, err)
			}
			return nil
		},
	}

	document.addFlag(cmd)
	return cmd
}

// execute loads the configuration document for mode, applies its log level, and runs its pipeline.
func execute(cmd *cobra.Command, document *documentFlag, mode settings.Mode) error {
	ctx := cmd.Context()
	log := logger.FromContext(ctx)

	loaded, err := document.load(cmd, runconfig.LoadOptions{Mode: mode, Logger: log})
	if err != nil {
		return err
	}
	log.SetLevel(loaded.Document.Log.LoggerLevel())

	opts, err := newOptions(cmd.OutOrStdout(), loaded)
	if err != nil {
		return err
	}
	if mode == settings.ModeSync {
		return opts.executeSync(ctx)
	}
	return opts.executeEventStream(ctx)
}

// noArgs refuses positional arguments, printing the error and the usage.
func noArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		cmd.PrintErrln(err)
		_ = cmd.Usage() // do not check error as we cannot do much about it
		return err
	}
	return nil
}
