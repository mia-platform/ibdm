// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	loggerName = "ibdm:source:bitbucket"

	// repositoryType is the data type key for Bitbucket repositories.
	repositoryType = "repository"

	// pipelineType is the data type key for Bitbucket pipelines.
	pipelineType = "pipeline"

	// fullNamePartCount is the number of parts in a Bitbucket full_name ("workspace/repo").
	fullNamePartCount = 2
)

var (
	// ErrRetrievingAssets wraps the failures of the API calls a sync reports when it ends.
	ErrRetrievingAssets = errors.New("error retrieving assets")
)

// timeSource is a package-level function for the current time, replaceable in tests.
var timeSource = time.Now

// StartSyncProcess performs a full synchronisation of the requested resource
// types by querying the Bitbucket REST API and sending results to results.
// Only known data types are processed; unknown types are skipped with a debug
// log message.
//
// A failing call skips only what depends on it and the sync goes on: a failed page of workspaces
// ends the workspace discovery and the workspaces already read are still synced, a failed page of
// repositories ends that workspace and the next workspace is read, a failed page of pipelines ends
// the pipelines of that repository and the next repository is read. Every failure is logged and the
// failures are returned together, wrapped in [ErrBitbucketSource] and [ErrRetrievingAssets], when
// the sync ends. A cancelled sync stops and returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	knownTypes := map[string]bool{
		repositoryType: true,
		pipelineType:   true,
	}
	for dataType := range typesToSync {
		if !knownTypes[dataType] {
			log.Debug("skipping unknown data type", "type", dataType)
		}
	}

	var errs []error
	_, wantsRepo := typesToSync[repositoryType]
	_, wantsPipeline := typesToSync[pipelineType]
	if wantsRepo || wantsPipeline {
		errs = s.syncWorkspaceAssets(ctx, log, typesToSync, results)
	}

	if ctx.Err() != nil {
		return nil
	}
	if len(errs) > 0 {
		log.Trace("sync completed", "failures", len(errs))
		return fmt.Errorf("%w: %w: %w", ErrBitbucketSource, ErrRetrievingAssets, errors.Join(errs...))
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

// syncWorkspaceAssets orchestrates workspace-level sync, returning the failures it met. When
// BITBUCKET_WORKSPACE is set, it delegates directly; otherwise it iterates all accessible
// workspaces. A failed page of workspaces ends the discovery: the workspaces of the earlier pages
// are synced, the later ones are not read.
func (s *Source) syncWorkspaceAssets(ctx context.Context, log logger.Logger, typesToSync map[string]source.MappingExtras, results chan<- source.Data) []error {
	if s.workspace != "" {
		return s.syncRepositoriesForWorkspace(ctx, log, s.workspace, typesToSync, results)
	}

	var errs []error
	workspaceIt := s.client.listWorkspaces()
	for {
		workspaceAccessItems, err := workspaceIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			return errs
		}
		if err != nil {
			if ctx.Err() != nil {
				return errs
			}
			err = fmt.Errorf("workspaces: %w", err)
			log.Error("error listing workspaces, ending the workspace discovery", "error", err.Error())
			return append(errs, err)
		}

		for _, workspaceAccess := range workspaceAccessItems {
			slug := extractWorkspaceSlug(workspaceAccess)
			if slug == "" {
				log.Debug("skipping workspace with empty slug")
				continue
			}
			errs = append(errs, s.syncRepositoriesForWorkspace(ctx, log, slug, typesToSync, results)...)
			if ctx.Err() != nil {
				return errs
			}
		}
	}
}

// syncRepositoriesForWorkspace iterates repositories for a single workspace and,
// depending on the requested types, emits repository entries and/or fetches
// pipelines per repository, returning the failures it met. A failed page of repositories ends
// the workspace; a repository whose pipelines cannot be read is skipped.
func (s *Source) syncRepositoriesForWorkspace(ctx context.Context, log logger.Logger, slug string, typesToSync map[string]source.MappingExtras, results chan<- source.Data) []error {
	_, syncRepo := typesToSync[repositoryType]
	_, syncPipeline := typesToSync[pipelineType]

	var errs []error
	repoIt := s.client.listRepositories(slug)
	for {
		repos, err := repoIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			return errs
		}
		if err != nil {
			if ctx.Err() != nil {
				return errs
			}
			err = fmt.Errorf("repositories of workspace %s: %w", slug, err)
			log.Error("error listing repositories, skipping the remaining repositories of the workspace", "workspace", slug, "error", err.Error())
			return append(errs, err)
		}

		for _, repo := range repos {
			if syncRepo {
				if err := send(ctx, results, source.Data{
					Type:      repositoryType,
					Operation: source.DataOperationUpsert,
					Values: map[string]any{
						repositoryType: repo,
					},
					Time: timeSource(),
				}); err != nil {
					return errs
				}
			}

			if syncPipeline {
				if err := s.syncRepositoryPipelines(ctx, slug, repo, results); err != nil {
					log.Error("error syncing pipelines for repository, skipping", "workspace", slug, "repo", extractRepoSlug(repo), "error", err.Error())
					errs = append(errs, err)
				}
				if ctx.Err() != nil {
					return errs
				}
			}
		}
	}
}

// syncRepositoryPipelines fetches all pipelines for a single repository and
// pushes each as a source.Data entry onto the results channel. A failed page ends the pipelines
// of the repository and is returned; the pipelines of the earlier pages are kept. It returns nil
// when ctx is done.
func (s *Source) syncRepositoryPipelines(ctx context.Context, workspaceSlug string, repo map[string]any, results chan<- source.Data) error {
	repoSlug := extractRepoSlug(repo)
	if repoSlug == "" {
		return nil
	}

	pipelineIt := s.client.listPipelines(workspaceSlug, repoSlug)
	for {
		pipelines, err := pipelineIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("pipelines of repository %s/%s: %w", workspaceSlug, repoSlug, err)
		}

		for _, pipeline := range pipelines {
			if err := send(ctx, results, source.Data{
				Type:      pipelineType,
				Operation: source.DataOperationUpsert,
				Values: map[string]any{
					"repository": repo,
					"pipeline":   pipeline,
				},
				Time: timeSource(),
			}); err != nil {
				return nil
			}
		}
	}
}

// extractWorkspaceSlug extracts the workspace slug from a workspace_access item returned
// by GET /2.0/user/workspaces. It drills into the nested "workspace" object. Falls back
// to a top-level "slug" field in case the input is already a plain workspace object.
func extractWorkspaceSlug(workspaceAccess map[string]any) string {
	if ws, ok := workspaceAccess["workspace"].(map[string]any); ok {
		if slug, ok := ws["slug"].(string); ok {
			return slug
		}
	}
	if slug, ok := workspaceAccess["slug"].(string); ok {
		return slug
	}
	return ""
}

// extractRepoSlug extracts the "slug" field from a repository object.
// Falls back to "name" if "slug" is absent.
func extractRepoSlug(repo map[string]any) string {
	if slug, ok := repo["slug"].(string); ok {
		return slug
	}
	if name, ok := repo["name"].(string); ok {
		return name
	}
	return ""
}

// pipelineTimeOrNow reads the "completed_on" field from a pipeline object and parses it
// as RFC3339. When absent or unparsable, it tries "created_on", and finally
// falls back to timeSource().
func pipelineTimeOrNow(item map[string]any) time.Time {
	if completedOn, ok := item["completed_on"].(string); ok {
		if t, err := time.Parse(time.RFC3339, completedOn); err == nil {
			return t
		}
	}
	if createdOn, ok := item["created_on"].(string); ok {
		if t, err := time.Parse(time.RFC3339, createdOn); err == nil {
			return t
		}
	}
	return timeSource()
}

// splitFullName splits a Bitbucket full_name ("workspace/repo") into its parts.
func splitFullName(fullName string) (workspace, repo string) {
	parts := strings.SplitN(fullName, "/", fullNamePartCount)
	if len(parts) != fullNamePartCount {
		return "", ""
	}
	return parts[0], parts[1]
}
