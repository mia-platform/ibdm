// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"context"
	"errors"
	"fmt"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// StartSyncProcess implements source.SyncableSource.
// It resolves repositories (one or all), then for each repository fans out
// component assets onto the results channel.
//
// A repository that fails is logged and does not stop the others; a failed
// components page ends that repository, keeping what was read before it. The
// failures are returned together, wrapped in [ErrNexusSource], when every
// repository has been read. Failing to resolve the repositories stops the sync
// at once. A cancelled sync stops and returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	_, syncDockerImages := typesToSync[dockerImageType]

	// Log unknown types.
	for typeKey := range typesToSync {
		if typeKey != dockerImageType {
			log.Debug("unknown type, skipping", "type", typeKey)
		}
	}

	if !syncDockerImages {
		log.Debug("no known types requested, nothing to do")
		return nil
	}

	// Resolve repositories.
	repos, err := s.resolveRepositories(ctx, log)
	if err != nil {
		return handleErr(err)
	}

	log.Trace("resolved repositories", "count", len(repos))

	// Iterate over each resolved repository.
	var errs []error
	for _, repo := range repos {
		if ctx.Err() != nil {
			return nil
		}

		repoName, _ := repo["name"].(string)

		if err := s.syncDockerImages(ctx, log, s.config.URLHost, repoName, results); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Error("failed to sync docker images for repository", "repository", repoName, "error", err)
			errs = append(errs, fmt.Errorf("repository %s: %w", repoName, err))
		}
	}

	if len(errs) > 0 {
		log.Trace("sync completed", "failedRepositories", len(errs))
		return fmt.Errorf("%w: %w", ErrNexusSource, errors.Join(errs...))
	}
	return nil
}

// resolveRepositories returns the list of repositories to iterate over.
// If SpecificRepository is set, it fetches just that one; otherwise lists all.
func (s *Source) resolveRepositories(ctx context.Context, log logger.Logger) ([]repositoriesResponse, error) {
	if s.config.SpecificRepository != "" {
		log.Trace("fetching specific repository", "repository", s.config.SpecificRepository)
		repo, err := s.client.getRepository(ctx, s.config.SpecificRepository)
		if err != nil {
			return nil, fmt.Errorf("failed to get repository %q: %w", s.config.SpecificRepository, err)
		}
		return []repositoriesResponse{repo}, nil
	}

	log.Trace("listing all repositories")
	repos, err := s.client.listRepositories(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list repositories: %w", err)
	}
	return repos, nil
}

// syncDockerImages fetches all components for a repository with pagination,
// fans out each component's assets, and pushes one source.Data per asset.
func (s *Source) syncDockerImages(ctx context.Context, log logger.Logger, host, repository string, results chan<- source.Data) error {
	continuationToken := ""
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}

		log.Trace("fetching components page", "repository", repository, "continuationToken", continuationToken)

		page, err := s.client.listComponentsPage(ctx, repository, continuationToken)
		if err != nil {
			return fmt.Errorf("failed to list components: %w", err)
		}

		for _, component := range page.Items {
			format, _ := component["format"].(string)
			if format != "docker" {
				continue
			}

			rawAssets, _ := component["assets"].([]any)
			assets := make([]map[string]any, 0, len(rawAssets))
			for _, raw := range rawAssets {
				if a, ok := raw.(map[string]any); ok {
					assets = append(assets, a)
				}
			}
			if len(assets) == 0 {
				continue
			}

			values := componentWrapper(component, assets, host)
			if err := send(ctx, results, source.Data{
				Type:      dockerImageType,
				Operation: source.DataOperationUpsert,
				Values:    values,
				Time:      timeSource(),
			}); err != nil {
				return err
			}
		}

		if page.ContinuationToken == nil || *page.ContinuationToken == "" {
			break
		}
		continuationToken = *page.ContinuationToken
	}

	return nil
}

// send writes data on results, or returns the context error when ctx is done
// before anyone reads it.
func send(ctx context.Context, results chan<- source.Data, data source.Data) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case results <- data:
		return nil
	}
}

// componentWrapper constructs the values map for a Docker image component,
// embedding all its assets as a slice under the "assets" key.
func componentWrapper(component map[string]any, assets []map[string]any, host string) map[string]any {
	return map[string]any{
		"host":       host,
		"id":         component["id"],
		"repository": component["repository"],
		"format":     component["format"],
		"group":      component["group"],
		"name":       component["name"],
		"version":    component["version"],
		"tags":       component["tags"],
		"assets":     assets,
	}
}

// handleErr wraps non-nil errors with ErrNexusSource, matching the project convention.
// Context cancellation errors are silently swallowed (return nil).
func handleErr(err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, context.Canceled) {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrNexusSource, err)
}
