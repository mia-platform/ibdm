// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"context"
	"fmt"

	"github.com/mia-platform/ibdm/internal/settings"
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
	"github.com/mia-platform/ibdm/internal/source/sonarqube"
	"github.com/mia-platform/ibdm/internal/source/sysdig"
)

// builtinIntegrations returns the integrations ibdm supports, one entry per source package that
// can be configured from a document. The list is written out here rather than filled by the
// sources themselves, so that every integration is visible in one place and tests can use their
// own list.
func builtinIntegrations() []Integration {
	return []Integration{
		withTypedConfig(Integration{
			Name:         "azure",
			Description:  "Microsoft Azure integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       azure.ConfigSchema,
		}, azure.DefaultConfig, azure.Config.Validate, func(_ context.Context, cfg azure.Config) (*azure.Source, error) {
			return azure.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "azure-devops",
			Description:  "Microsoft Azure DevOps integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       azuredevops.ConfigSchema,
		}, azuredevops.DefaultConfig, azuredevops.Config.Validate, func(_ context.Context, cfg azuredevops.Config) (*azuredevops.Source, error) {
			return azuredevops.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "bitbucket",
			Description:  "Bitbucket integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       bitbucket.ConfigSchema,
		}, bitbucket.DefaultConfig, bitbucket.Config.Validate, func(_ context.Context, cfg bitbucket.Config) (*bitbucket.Source, error) {
			return bitbucket.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "console",
			Description:  "Mia Platform Console integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       console.ConfigSchema,
		}, console.DefaultConfig, console.Config.Validate, func(_ context.Context, cfg console.Config) (*console.Source, error) {
			return console.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "gcp",
			Description:  "Google Cloud Platform integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       gcp.ConfigSchema,
		}, gcp.DefaultConfig, gcp.Config.Validate, func(_ context.Context, cfg gcp.Config) (*gcp.Source, error) {
			return gcp.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "github",
			Description:  "GitHub integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       github.ConfigSchema,
		}, github.DefaultConfig, github.Config.Validate, func(_ context.Context, cfg github.Config) (*github.Source, error) {
			return github.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "gitlab",
			Description:  "GitLab integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       gitlab.ConfigSchema,
		}, gitlab.DefaultConfig, gitlab.Config.Validate, func(_ context.Context, cfg gitlab.Config) (*gitlab.Source, error) {
			return gitlab.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "jenkins",
			Description:  "Jenkins integration",
			SupportsSync: true,
			Schema:       jenkins.ConfigSchema,
		}, jenkins.DefaultConfig, jenkins.Config.Validate, func(_ context.Context, cfg jenkins.Config) (*jenkins.Source, error) {
			return jenkins.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "jira",
			Description:  "Jira Cloud integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       jira.ConfigSchema,
		}, jira.DefaultConfig, jira.Config.Validate, func(_ context.Context, cfg jira.Config) (*jira.Source, error) {
			return jira.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "k8s",
			Description:  "Kubernetes integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       k8s.ConfigSchema,
		}, k8s.DefaultConfig, k8s.Config.Validate, func(_ context.Context, cfg k8s.Config) (*k8s.Source, error) {
			return k8s.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "nexus",
			Description:  "Sonatype Nexus Repository Manager integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       nexus.ConfigSchema,
		}, nexus.DefaultConfig, nexus.Config.Validate, func(_ context.Context, cfg nexus.Config) (*nexus.Source, error) {
			return nexus.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "sonarqube",
			Description:  "SonarQube integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       sonarqube.ConfigSchema,
		}, sonarqube.DefaultConfig, sonarqube.Config.Validate, func(_ context.Context, cfg sonarqube.Config) (*sonarqube.Source, error) {
			return sonarqube.NewSource(cfg)
		}),
		withTypedConfig(Integration{
			Name:         "sysdig",
			Description:  "Sysdig Secure integration",
			SupportsSync: true,
			SupportsRun:  true,
			Schema:       sysdig.ConfigSchema,
		}, sysdig.DefaultConfig, sysdig.Config.Validate, func(_ context.Context, cfg sysdig.Config) (*sysdig.Source, error) {
			return sysdig.NewSource(cfg)
		}),
	}
}

// withTypedConfig completes integration with the typed functions of its source package: defaults
// returns the default configuration, validate checks it for a mode and build constructs the source.
// The configuration the returned functions receive is the *C that NewConfig returns; on error, New
// returns a nil source rather than a typed nil.
func withTypedConfig[C, S any](
	integration Integration,
	defaults func() C,
	validate func(C, settings.Mode) error,
	build func(context.Context, C) (S, error),
) Integration {
	integration.NewConfig = func() any {
		cfg := defaults()
		return &cfg
	}
	integration.Validate = func(cfg any, mode settings.Mode) error {
		typed, err := typedConfig[C](integration.Name, cfg)
		if err != nil {
			return err
		}
		return validate(*typed, mode)
	}
	integration.New = func(ctx context.Context, cfg any) (any, error) {
		typed, err := typedConfig[C](integration.Name, cfg)
		if err != nil {
			return nil, err
		}
		src, err := build(ctx, *typed)
		if err != nil {
			return nil, err
		}
		return src, nil
	}
	return integration
}

// typedConfig returns cfg as the *C the integration named name works with.
func typedConfig[C any](name string, cfg any) (*C, error) {
	typed, ok := cfg.(*C)
	if !ok || typed == nil {
		return nil, fmt.Errorf("%w: %s: unexpected configuration %T", errInvalidIntegration, name, cfg)
	}
	return typed, nil
}
