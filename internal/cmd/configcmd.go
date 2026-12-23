// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"errors"
	"fmt"
	"slices"

	"github.com/MakeNowJust/heredoc/v2"
	"github.com/spf13/cobra"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/runconfig"
	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	configCmdShort = "inspect and check the configuration document"

	configSchemaCmdShort = "print the JSON Schema of the configuration document"
	configSchemaCmdLong  = `Print the JSON Schema (draft 2020-12) of the configuration document, with the
	schemas of every integration embedded in it. Point an editor at it to complete and check a document
	while writing it.`
	configSchemaCmdExample = `# Save the schema next to the documents
	ibdm config schema > ibdm.schema.json`

	configValidateCmdShort = "check a configuration document without running it"
	configValidateCmdLong  = `Check a configuration document as run and sync do before they start, without
	reading the source or writing to the destination: the JSON Schema, the fields, the secrets and the
	rules of the integration.

	With --mode, the document is checked for that mode: its rules are errors, and an integration
	that does not support it is an error. Without --mode, the rules of each mode the integration
	supports are reported as warnings naming the mode, and the command still succeeds.

	With --schema-only, the secrets are not read and the rules of the integration are not checked:
	use it where the variables and files the secrets reference are not available.

	The command exits with 0 when the document is valid, and 1 otherwise.`
	configValidateCmdExample = `# Check the document at the default path for every mode
	ibdm config validate

	# Check a document for run mode, failing on what run mode needs
	ibdm config validate --config ./github.json --mode run

	# Check the structure of a document on a machine without its secrets
	ibdm config validate --config ./github.json --schema-only`

	modeFlagName        = "mode"
	modeFlagUsage       = "the mode to check the document for: sync or run; without it, the rules of each mode are warnings"
	schemaOnlyFlagName  = "schema-only"
	schemaOnlyFlagUsage = "check the JSON Schema and the fields only, without reading the secrets"

	validDocumentMessage = "the configuration document is valid"
)

var errInvalidModeFlag = errors.New("invalid --" + modeFlagName)

// ConfigCmd returns the Cobra command grouping the configuration document subcommands.
func ConfigCmd() *cobra.Command {
	return newConfigCmd(DefaultConfigPath)
}

// newConfigCmd returns the config command whose validate subcommand reads the document at
// defaultPath without --config.
func newConfigCmd(defaultPath string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: heredoc.Doc(configCmdShort),
	}

	cmd.AddCommand(configSchemaCmd(), configValidateCmd(defaultPath))
	return cmd
}

// configSchemaCmd returns the command printing the JSON Schema of the configuration document.
func configSchemaCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "schema",
		Short:   heredoc.Doc(configSchemaCmdShort),
		Long:    heredoc.Doc(configSchemaCmdLong),
		Example: heredoc.Doc(configSchemaCmdExample),

		SilenceErrors: true,
		SilenceUsage:  true,

		Args:              noArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			schema, err := runconfig.BundledSchema()
			if err != nil {
				return handleError(cmd, err)
			}
			_, err = cmd.OutOrStdout().Write(schema)
			return err
		},
	}
}

// validateFlags are the flags of config validate.
type validateFlags struct {
	document   documentFlag
	mode       string
	schemaOnly bool
}

// configValidateCmd returns the command checking a configuration document.
func configValidateCmd(defaultPath string) *cobra.Command {
	flags := &validateFlags{document: documentFlag{defaultPath: defaultPath}}
	cmd := &cobra.Command{
		Use:     "validate [--config <file>] [--mode sync|run] [--schema-only]",
		Short:   heredoc.Doc(configValidateCmdShort),
		Long:    heredoc.Doc(configValidateCmdLong),
		Example: heredoc.Doc(configValidateCmdExample),

		SilenceErrors: true,
		SilenceUsage:  true,

		Args:              noArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateDocument(cmd, flags); err != nil {
				return handleError(cmd, err)
			}
			return nil
		},
	}

	flags.document.addFlag(cmd)
	cmd.Flags().StringVar(&flags.mode, modeFlagName, "", modeFlagUsage)
	cmd.Flags().BoolVar(&flags.schemaOnly, schemaOnlyFlagName, false, schemaOnlyFlagUsage)
	_ = cmd.RegisterFlagCompletionFunc(modeFlagName, cobra.FixedCompletions(
		[]string{string(settings.ModeSync), string(settings.ModeRun)}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// validateDocument loads the document of flags and prints, on success, the warnings of the modes
// not checked, a line for each mode the integration does not support, and that the document is
// valid.
func validateDocument(cmd *cobra.Command, flags *validateFlags) error {
	mode := settings.Mode(flags.mode)
	if !slices.Contains([]settings.Mode{settings.ModeNone, settings.ModeSync, settings.ModeRun}, mode) {
		return fmt.Errorf("%w %q: it must be %s or %s", errInvalidModeFlag, flags.mode, settings.ModeSync, settings.ModeRun)
	}

	loaded, err := flags.document.load(cmd, runconfig.LoadOptions{
		Mode:       mode,
		SchemaOnly: flags.schemaOnly,
		Logger:     logger.FromContext(cmd.Context()),
	})
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	for _, warning := range loaded.Warnings {
		fmt.Fprintln(out, warning.String())
	}
	if mode == settings.ModeNone && len(loaded.Integration.Modes()) == 1 {
		fmt.Fprintf(out, "%s: %s\n", loaded.Integration.Name, loaded.Integration.ModesDescription())
	}
	fmt.Fprintln(out, validDocumentMessage)
	return nil
}
