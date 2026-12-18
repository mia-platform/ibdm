// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/pipeline"
)

var errNoArguments = errors.New("no integration name provided")

// handleError formats known errors for the CLI and decides whether to propagate them.
// It returns nil when the command should exit successfully; otherwise it returns the
// original error.
func handleError(cmd *cobra.Command, err error) error {
	if errors.Is(err, errNoArguments) {
		_ = cmd.Usage() // do not check error as we cannot do much about it
		return nil
	}

	cmd.PrintErrln(err)
	return err
}

// unwrappedError unwraps err once and falls back to the original error when needed.
func unwrappedError(err error) error {
	if unwrapped := errors.Unwrap(err); unwrapped != nil {
		return unwrapped
	}

	return err
}

// collectPaths discovers every file under the provided paths.
// Directories are walked one level deep to gather their files.
func collectPaths(paths []string) ([]string, error) {
	collected := make([]string, 0)
	for _, p := range paths {
		cleanedPath := filepath.Clean(p)
		err := filepath.WalkDir(cleanedPath, func(walkedPath string, d fs.DirEntry, err error) error {
			if err != nil {
				return fmt.Errorf("mapping file %q: %w", walkedPath, unwrappedError(err))
			}

			switch {
			case d.IsDir() && cleanedPath != walkedPath: // skip nested directories beyond the root path
				return filepath.SkipDir
			case d.Type()&fs.ModeSymlink != 0: // special case for symlink paths
				realPath, err := filepath.EvalSymlinks(walkedPath)
				if err != nil {
					return fmt.Errorf("evaluating symlink %q: %w", walkedPath, unwrappedError(err))
				}

				info, err := os.Lstat(realPath)
				if err != nil {
					return fmt.Errorf("getting info for symlink %q: %w", realPath, unwrappedError(err))
				}

				if !info.IsDir() {
					collected = append(collected, walkedPath)
				}
			case !d.IsDir(): // file found, add it to the collection
				collected = append(collected, walkedPath)
			}

			return nil
		})

		if err != nil {
			return nil, err
		}
	}

	return collected, nil
}

// loadMappers loads the external mapping files at paths and builds typed mappers. When syncOnly
// is true, it skips definitions that are not syncable. Every mapping sharing a type is kept, in
// load order.
func loadMappers(paths []string, syncOnly bool) (map[string][]pipeline.DataMapper, error) {
	configs, err := loadMappingConfigs(paths)
	if err != nil {
		return nil, err
	}

	kept := make([]*config.MappingConfig, 0, len(configs))
	for _, mapping := range configs {
		if syncOnly && !mapping.IsSyncable() {
			continue
		}
		kept = append(kept, mapping)
	}
	return buildMappers(kept)
}

// loadMappingConfigs reads every mapping configuration from the provided paths.
func loadMappingConfigs(paths []string) ([]*config.MappingConfig, error) {
	mappings := make([]*config.MappingConfig, 0)
	for _, path := range paths {
		fileMappings, err := config.NewMappingConfigsFromPath(path)
		if err != nil {
			return nil, err
		}

		mappings = append(mappings, fileMappings...)
	}

	if err := config.ValidateMappingNames(mappings); err != nil {
		return nil, err
	}

	return mappings, nil
}
