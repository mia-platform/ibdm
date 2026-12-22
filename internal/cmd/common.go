// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/pipeline"
	"github.com/mia-platform/ibdm/internal/source/azure"
	azuredevops "github.com/mia-platform/ibdm/internal/source/azure-devops"
	"github.com/mia-platform/ibdm/internal/source/bitbucket"
	"github.com/mia-platform/ibdm/internal/source/console"
	"github.com/mia-platform/ibdm/internal/source/gcp"
	"github.com/mia-platform/ibdm/internal/source/github"
	"github.com/mia-platform/ibdm/internal/source/gitlab"
	"github.com/mia-platform/ibdm/internal/source/jenkins"
	"github.com/mia-platform/ibdm/internal/source/jira"
	"github.com/mia-platform/ibdm/internal/source/k8s"
	"github.com/mia-platform/ibdm/internal/source/nexus"
	"github.com/mia-platform/ibdm/internal/source/p4samd"
	"github.com/mia-platform/ibdm/internal/source/sonarqube"
	"github.com/mia-platform/ibdm/internal/source/sysdig"
)

const (
	azureDevOpsSource      = "azure-devops"
	azureDevOpsDescription = "Microsoft Azure DevOps integration"
	azureSource            = "azure"
	azureDescription       = "Microsoft Azure integration"
	bitbucketSource        = "bitbucket"
	bitbucketDescription   = "Bitbucket integration"
	consoleSource          = "console"
	consoleDescription     = "Mia Platform Console integration"
	gcpSource              = "gcp"
	gcpDescription         = "Google Cloud Platform integration"
	githubSource           = "github"
	githubDescription      = "GitHub integration"
	gitlabSource           = "gitlab"
	gitlabDescription      = "GitLab integration"
	jenkinsSource          = "jenkins"
	jenkinsDescription     = "Jenkins integration"
	jiraSource             = "jira"
	jiraDescription        = "Jira Cloud integration"
	k8sSource              = "k8s"
	k8sDescription         = "Kubernetes integration"
	nexusSource            = "nexus"
	nexusDescription       = "Sonatype Nexus Repository Manager integration"
	p4samdSource           = "p4samd"
	p4samdDescription      = "Mia-Care P4SaMD integration"
	sonarqubeSource        = "sonarqube"
	sonarqubeDescription   = "SonarQube integration"
	sysdigSource           = "sysdig"
	sysdigDescription      = "Sysdig Secure integration"
)

var (
	errNoArguments        = errors.New("no integration name provided")
	errInvalidIntegration = errors.New("invalid integration name provided")

	// availableEventSources covers event-stream integration sources used for completion and help text.
	availableEventSources = map[string]string{
		azureDevOpsSource: azureDevOpsDescription,
		azureSource:       azureDescription,
		bitbucketSource:   bitbucketDescription,
		consoleSource:     consoleDescription,
		gcpSource:         gcpDescription,
		githubSource:      githubDescription,
		gitlabSource:      gitlabDescription,
		jiraSource:        jiraDescription,
		k8sSource:         k8sDescription,
		nexusSource:       nexusDescription,
		p4samdSource:      p4samdDescription,
		sonarqubeSource:   sonarqubeDescription,
		sysdigSource:      sysdigDescription,
	}
	// availableSyncSources covers synchronization sources used for completion and help text.
	availableSyncSources = map[string]string{
		azureDevOpsSource: azureDevOpsDescription,
		azureSource:       azureDescription,
		bitbucketSource:   bitbucketDescription,
		consoleSource:     consoleDescription,
		gcpSource:         gcpDescription,
		githubSource:      githubDescription,
		gitlabSource:      gitlabDescription,
		jenkinsSource:     jenkinsDescription,
		jiraSource:        jiraDescription,
		k8sSource:         k8sDescription,
		nexusSource:       nexusDescription,
		p4samdSource:      p4samdDescription,
		sonarqubeSource:   sonarqubeDescription,
		sysdigSource:      sysdigDescription,
	}
)

// handleError formats known errors for the CLI and decides whether to propagate them.
// It returns nil when the command should exit successfully; otherwise it returns the
// original error.
func handleError(cmd *cobra.Command, err error) error {
	switch {
	case errors.Is(err, errNoArguments):
		_ = cmd.Usage() // do not check error as we cannot do much about it
		return nil
	case errors.Is(err, errInvalidIntegration):
		cmd.PrintErrln(err)
		_ = cmd.Usage() // do not check error as we cannot do much about it
		return err
	default:
		cmd.PrintErrln(err)
		return err
	}
}

// validArgsFunc produces a completion function backed by the provided source map.
func validArgsFunc(sources map[string]string) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		var comps []string
		if len(args) == 0 {
			for name, description := range sources {
				if strings.HasPrefix(name, toComplete) {
					comps = append(comps, cobra.CompletionWithDesc(name, description))
				}
			}
		}

		return comps, cobra.ShellCompDirectiveNoFileComp
	}
}

// sourceFromIntegrationName returns the pipeline source matching integrationName.
func sourceFromIntegrationName(integrationName string) (any, error) {
	switch integrationName {
	case azureSource:
		return azure.NewSource()
	case azureDevOpsSource:
		return azuredevops.NewSource()
	case bitbucketSource:
		return bitbucket.NewSource()
	case gcpSource:
		return gcp.NewSource()
	case githubSource:
		return github.NewSource()
	case consoleSource:
		return console.NewSource()
	case gitlabSource:
		return gitlab.NewSource()
	case jenkinsSource:
		return jenkins.NewSource()
	case jiraSource:
		return jira.NewSource()
	case k8sSource:
		return k8s.NewSource()
	case nexusSource:
		return nexus.NewSource()
	case p4samdSource:
		return p4samd.NewSource()
	case sonarqubeSource:
		return sonarqube.NewSource()
	case sysdigSource:
		return sysdig.NewSource()
	}
	return nil, nil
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
