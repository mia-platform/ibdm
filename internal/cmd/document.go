// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/mia-platform/ibdm/internal/runconfig"
)

const (
	// DefaultConfigPath is where run, sync and config validate read the configuration document when
	// --config is not given: the path a container mounts it at.
	DefaultConfigPath = "/etc/ibdm/config.json"

	configFlagName  = "config"
	configFlagUsage = "path of the JSON configuration document, or - to read it from the standard input"
	// stdinPath is the value of --config that reads the document from the standard input.
	stdinPath = "-"

	// documentSinceVersion is the first release of ibdm configured by a document.
	documentSinceVersion = "v1.0.0"
	// upgradePageURL is the page that maps the environment variables and flags of the releases
	// before documentSinceVersion to the fields of the document.
	upgradePageURL = "https://github.com/mia-platform/ibdm/blob/v1/main/docs/how-to/005_upgrading-to-v1.0.0.md"
)

var errMissingDocument = errors.New("no configuration document")

// documentFlag is the --config flag of the commands that read a configuration document.
type documentFlag struct {
	// path is the value of the flag.
	path string
	// defaultPath is the path read when the flag is not given.
	defaultPath string
}

// addFlag registers --config on cmd.
func (f *documentFlag) addFlag(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.path, configFlagName, f.defaultPath, configFlagUsage)
}

// load reads the configuration document the flag names and checks it with opts.
func (f *documentFlag) load(cmd *cobra.Command, opts runconfig.LoadOptions) (*runconfig.Loaded, error) {
	reader, err := f.open(cmd)
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	return runconfig.Load(reader, opts)
}

// open opens the document the flag names. Without --config and with no file at the default path,
// the error says where ibdm looked and how to give it a document.
func (f *documentFlag) open(cmd *cobra.Command) (io.ReadCloser, error) {
	if f.path == stdinPath {
		return io.NopCloser(cmd.InOrStdin()), nil
	}

	file, err := os.Open(f.path)
	if err == nil {
		return file, nil
	}
	if errors.Is(err, fs.ErrNotExist) && !cmd.Flags().Changed(configFlagName) {
		return nil, fmt.Errorf("%w at %s; pass --%s <file>; ibdm reads a JSON document since %s, see %s",
			errMissingDocument, f.path, configFlagName, documentSinceVersion, upgradePageURL)
	}
	return nil, fmt.Errorf("cannot read the configuration document: %w", err)
}
