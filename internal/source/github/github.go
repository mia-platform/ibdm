// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	loggerName = "ibdm:source:github"

	// repositoryType is the data type key for GitHub repositories.
	repositoryType = "repository"

	// personalAccessTokenRequestType is the data type key for GitHub PAT requests.
	personalAccessTokenRequestType = "personal_access_token_request"

	// workflowDispatchType is the data type key for GitHub workflow dispatch events.
	workflowDispatchType = "workflow_dispatch"

	// workflowRunType is the data type key for GitHub workflow runs.
	workflowRunType = "workflow_run"

	// defaultAPIVersion is the GitHub REST API version used when the mapping
	// config does not explicitly set extra["apiVersion"].
	defaultAPIVersion = "2026-03-10"

	// apiVersionKey is the mapping extra key holding the API version to use for a data type.
	apiVersionKey = "apiVersion"
)

var (
	// ErrGitHubSource wraps errors emitted by the GitHub source implementation.
	ErrGitHubSource = errors.New("github source")
	// ErrRetrievingAssets wraps errors that occur while fetching API resources.
	ErrRetrievingAssets = errors.New("error retrieving assets")

	// timeSource is a package-level function for the current time, replaceable in tests.
	timeSource = time.Now
)

var _ source.SyncableSource = &Source{}
var _ source.WebhookSource = &Source{}

// Source implements source.SyncableSource and source.WebhookSource for GitHub.
type Source struct {
	config sourceSettings
	client *client

	syncLock sync.Mutex
}

// NewSource constructs a Source from cfg, which it validates first (see Config.Validate); the
// webhook secret is checked only when the webhook is requested. The secrets of cfg must be
// resolved. It returns ErrGitHubSource if the configuration is invalid.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGitHubSource, err)
	}
	return newSource(cfg.resolve()), nil
}

// newSource constructs a Source from validated settings.
func newSource(cfg sourceSettings) *Source {
	return &Source{
		config: cfg,
		client: &client{
			baseURL:  cfg.URL,
			org:      cfg.Org,
			token:    cfg.Token,
			pageSize: cfg.PageSize,
			httpClient: &http.Client{
				Timeout: cfg.HTTPTimeout,
			},
		},
	}
}

// StartSyncProcess performs a full synchronisation of the requested resource
// types by querying the GitHub REST API and sending results to results.
// Only known data types are processed; unknown types are skipped with a debug
// log message.
//
// A failing call skips only what depends on it and the sync goes on: a failed page of
// repositories ends that listing and the next listing still runs, a failed page of workflow runs
// ends the runs of that repository and the next repository is read, a repository whose languages
// cannot be read is sent without languages. Every failure is logged and the failures are returned
// together, wrapped in [ErrGitHubSource] and [ErrRetrievingAssets], when the sync ends. An
// exhausted rate limit, met on a listing or on a languages call, stops the whole sync at once and
// is returned with the failures met before it, as an error matching [ErrRateLimitExhausted]; a
// repository whose languages were refused that way is not sent. A cancelled sync stops and
// returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	warnUnusableAPIVersions(log, typesToSync, repositoryType, workflowRunType)

	knownTypes := map[string]bool{
		repositoryType:  true,
		workflowRunType: true,
	}
	for dataType := range typesToSync {
		if !knownTypes[dataType] {
			log.Debug("skipping unknown data type", "type", dataType)
		}
	}

	var errs []error
	_, wantsRepo := typesToSync[repositoryType]
	_, wantsRuns := typesToSync[workflowRunType]
	if wantsRepo || wantsRuns {
		errs = s.syncRepositoryAssets(ctx, log, typesToSync, results)
	}

	if ctx.Err() != nil {
		return nil
	}
	if len(errs) > 0 {
		log.Trace("sync completed", "failures", len(errs))
		return fmt.Errorf("%w: %w: %w", ErrGitHubSource, ErrRetrievingAssets, errors.Join(errs...))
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

// repositoryPass describes one listing of the organization repositories made by a sync.
type repositoryPass struct {
	// apiVersion is the API version the repositories are listed, and their languages fetched, with.
	apiVersion string
	// emitRepositories reports whether the pass emits the repositories it lists.
	emitRepositories bool
	// repositoryTargets is the Data.Mappings value of the repositories the pass emits.
	repositoryTargets []string
	// runs lists the workflow runs fetches the pass makes for every repository it lists.
	runs []runsFetch
}

// runsFetch describes the workflow runs fetch of one API version.
type runsFetch struct {
	// apiVersion is the API version the workflow runs are fetched with.
	apiVersion string
	// targets is the Data.Mappings value of the workflow runs fetched.
	targets []string
}

// repositoryPasses plans the repository listings a sync makes for typesToSync.
//
// Repositories are listed once per API version their mappings declare, because the listing
// payload depends on the version and every mapping must receive the payload of its own version.
// Workflow runs only need the owner and the name of a repository, so they are fetched during the
// first listing alone, once per API version their mappings declare: repeating them on every
// listing would emit every run once per repository API version. When only workflow runs are
// requested, a single listing is made with the first of their API versions.
func repositoryPasses(typesToSync map[string]source.MappingExtras) []repositoryPass {
	repoExtras, syncRepo := typesToSync[repositoryType]
	runExtras, syncRuns := typesToSync[workflowRunType]

	var runs []runsFetch
	if syncRuns {
		for _, group := range apiVersionGroups(runExtras) {
			runs = append(runs, runsFetch{apiVersion: group.Key, targets: runExtras.Target(group.Mappings)})
		}
	}

	if !syncRepo {
		if len(runs) == 0 {
			return nil
		}
		return []repositoryPass{{apiVersion: runs[0].apiVersion, runs: runs}}
	}

	repoGroups := apiVersionGroups(repoExtras)
	passes := make([]repositoryPass, 0, len(repoGroups))
	for i, group := range repoGroups {
		pass := repositoryPass{
			apiVersion:        group.Key,
			emitRepositories:  true,
			repositoryTargets: repoExtras.Target(group.Mappings),
		}
		if i == 0 {
			pass.runs = runs
		}
		passes = append(passes, pass)
	}

	return passes
}

// syncRepositoryAssets lists the repositories of the configured organization once per planned
// pass and, for each repository, emits a repository entry and/or fetches workflow runs
// depending on which types are present in typesToSync, returning the failures it met. See
// repositoryPasses. An exhausted rate limit stops every pass and is the last failure returned.
func (s *Source) syncRepositoryAssets(ctx context.Context, log logger.Logger, typesToSync map[string]source.MappingExtras, results chan<- source.Data) []error {
	var errs []error
	for _, pass := range repositoryPasses(typesToSync) {
		passErrs, stop := s.syncRepositoryPass(ctx, log, pass, results)
		errs = append(errs, passErrs...)
		if stop != nil {
			resetsAt, ok := rateLimitResetsAt(stop)
			if !ok {
				resetsAt = "unknown"
			}
			log.Error("rate limit exhausted, stopping the sync", "resetsAt", resetsAt, "error", stop.Error())
			return append(errs, stop)
		}
		if ctx.Err() != nil {
			return errs
		}
	}

	return errs
}

// syncRepositoryPass makes the repository listing pass describes, returning the failures it met.
// A failed page ends the listing. When the rate limit is exhausted it returns at once with that
// error as stop.
func (s *Source) syncRepositoryPass(ctx context.Context, log logger.Logger, pass repositoryPass, results chan<- source.Data) ([]error, error) {
	var errs []error
	it := s.client.listRepositories(pass.apiVersion)
	for {
		items, err := it.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			return errs, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return errs, nil
			}
			err = fmt.Errorf("repositories listed with API version %s: %w", pass.apiVersion, err)
			if errors.Is(err, ErrRateLimitExhausted) {
				return errs, err
			}
			log.Error("error listing repositories, ending the listing", "apiVersion", pass.apiVersion, "error", err.Error())
			return append(errs, err), nil
		}

		for _, item := range items {
			itemErrs, stop := s.syncRepository(ctx, log, pass, item, results)
			errs = append(errs, itemErrs...)
			if stop != nil || ctx.Err() != nil {
				return errs, stop
			}
		}
	}
}

// syncRepository sends one listed repository with its languages when the pass emits
// repositories, then fetches its workflow runs, returning the failures it met. A repository whose
// languages cannot be read is sent without languages. When the rate limit is exhausted, on the
// languages call too, it returns at once with that error as stop: a repository whose languages
// were refused that way is not sent.
func (s *Source) syncRepository(ctx context.Context, log logger.Logger, pass repositoryPass, item map[string]any, results chan<- source.Data) ([]error, error) {
	var errs []error
	if pass.emitRepositories {
		fullName, _ := item["full_name"].(string)
		values := map[string]any{repositoryType: item}
		if fullName != "" {
			langs, err := s.client.getRepositoryLanguages(ctx, fullName, pass.apiVersion)
			switch {
			case err == nil:
				values["repositoryLanguages"] = langs
			case ctx.Err() != nil:
				return nil, nil
			case errors.Is(err, ErrRateLimitExhausted):
				return nil, fmt.Errorf("languages of repository %s: %w", fullName, err)
			default:
				log.Error("error fetching repository languages, sending the repository without languages",
					"repository", fullName, "apiVersion", pass.apiVersion, "error", err.Error())
				errs = append(errs, fmt.Errorf("languages of repository %s: %w", fullName, err))
			}
		}
		if err := send(ctx, results, source.Data{
			Type:      repositoryType,
			Operation: source.DataOperationUpsert,
			Values:    values,
			Time:      timeSource(),
			Mappings:  pass.repositoryTargets,
		}); err != nil {
			return errs, nil
		}
	}

	for _, runs := range pass.runs {
		err := s.syncRepositoryWorkflowRuns(ctx, log, item, runs.apiVersion, runs.targets, results)
		if errors.Is(err, ErrRateLimitExhausted) {
			return errs, err
		}
		if err != nil {
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			return errs, nil
		}
	}

	return errs, nil
}

// apiVersionGroups groups the mappings of a data type by the API version they fetch with, as
// apiVersionFromExtra resolves it, so every mapping belongs to a group. A data type requested
// without any mapping still fetches once, with defaultAPIVersion.
func apiVersionGroups(extras source.MappingExtras) []source.MappingGroup {
	groups := extras.GroupBy(func(extra source.Extra) (string, bool) {
		return apiVersionFromExtra(extra), true
	})
	if len(groups) == 0 {
		return []source.MappingGroup{{Key: defaultAPIVersion}}
	}

	return groups
}

// repositoryEmissions builds the data a repository webhook event emits for repoObject. When the
// languages of the repository can be fetched, they are fetched once per API version the mappings
// in extras declare, and each emission targets the mappings of its version; a version whose
// languages cannot be fetched, an exhausted rate limit included, is logged and emits the
// repository without languages, the log giving the reset time of an exhausted rate limit. Otherwise
// nothing is fetched, every mapping receives the same payload, and a single untargeted emission is
// built.
func repositoryEmissions(ctx context.Context, c *client, extras source.MappingExtras, repoObject map[string]any, operation source.DataOperation) []source.Data {
	timestamp := timeSource()
	fullName, _ := repoObject["full_name"].(string)
	if c == nil || fullName == "" {
		return []source.Data{{
			Type:      repositoryType,
			Operation: operation,
			Values:    map[string]any{repositoryType: repoObject},
			Time:      timestamp,
		}}
	}

	groups := apiVersionGroups(extras)
	data := make([]source.Data, 0, len(groups))
	for _, group := range groups {
		values := map[string]any{repositoryType: repoObject}
		langs, err := c.getRepositoryLanguages(ctx, fullName, group.Key)
		switch {
		case err == nil:
			values["repositoryLanguages"] = langs
		case ctx.Err() == nil:
			fields := []any{"repository", fullName, "apiVersion", group.Key, "error", err.Error()}
			if resetsAt, ok := rateLimitResetsAt(err); ok {
				fields = append(fields, "resetsAt", resetsAt)
			}
			logger.FromContext(ctx).WithName(loggerName).Error("error fetching repository languages, sending the repository without languages", fields...)
		}
		data = append(data, source.Data{
			Type:      repositoryType,
			Operation: operation,
			Values:    values,
			Time:      timestamp,
			Mappings:  extras.Target(group.Mappings),
		})
	}

	return data
}

// warnUnusableAPIVersions logs a warning for every mapping of dataTypes whose apiVersion is
// declared but is not a non-empty string, typically an unquoted date that YAML decodes as a
// timestamp: apiVersionFromExtra silently falls back to defaultAPIVersion for such a mapping.
func warnUnusableAPIVersions(log logger.Logger, typesToStream map[string]source.MappingExtras, dataTypes ...string) {
	for _, dataType := range dataTypes {
		extras := typesToStream[dataType]
		for _, mapping := range extras.InvalidStringValues(apiVersionKey) {
			log.Warn("mapping apiVersion is not a non-empty string, the default API version is used instead: quote it in the mapping file",
				"type", dataType, "mapping", mapping, "valueType", fmt.Sprintf("%T", extras[mapping][apiVersionKey]), "defaultAPIVersion", defaultAPIVersion)
		}
	}
}

// apiVersionFromExtra extracts the API version from the mapping extra config.
// Falls back to defaultAPIVersion if absent or empty.
func apiVersionFromExtra(extra source.Extra) string {
	if v, ok := extra[apiVersionKey]; ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return defaultAPIVersion
}

// syncRepositoryWorkflowRuns fetches all workflow runs for the given repository
// and pushes each as a source.Data entry onto the results channel.
// targets is the Data.Mappings value of the emitted runs.
//
// A failed page ends the runs of the repository: the failure is logged and returned. An exhausted
// rate limit is returned without a log, for the caller to stop the sync. It returns nil when ctx
// is done.
func (s *Source) syncRepositoryWorkflowRuns(ctx context.Context, log logger.Logger, repo map[string]any, apiVersion string, targets []string, results chan<- source.Data) error {
	owner, repoName := extractOwnerRepo(repo)
	if owner == "" || repoName == "" {
		return nil
	}

	runIt := s.client.listWorkflowRuns(owner, repoName, apiVersion)
	for {
		items, err := runIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			repository := owner + "/" + repoName
			err = fmt.Errorf("workflow runs of repository %s: %w", repository, err)
			if !errors.Is(err, ErrRateLimitExhausted) {
				log.Error("error listing workflow runs, skipping the remaining runs of the repository",
					"repository", repository, "apiVersion", apiVersion, "error", err.Error())
			}
			return err
		}

		for _, item := range items {
			if err := send(ctx, results, source.Data{
				Type:      workflowRunType,
				Operation: source.DataOperationUpsert,
				Values:    map[string]any{workflowRunType: item},
				Time:      timeSource(),
				Mappings:  targets,
			}); err != nil {
				return nil
			}
		}
	}
}

// extractOwnerRepo extracts the owner login and repository name from a
// repository object. Returns empty strings if the fields are missing.
func extractOwnerRepo(repo map[string]any) (string, string) {
	name, _ := repo["name"].(string)
	ownerObj, _ := repo["owner"].(map[string]any)
	if ownerObj == nil {
		return "", name
	}
	login, _ := ownerObj["login"].(string)
	return login, name
}
