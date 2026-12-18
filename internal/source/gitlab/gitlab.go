// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

// Source implements [source.WebhookSource] and [source.SyncableSource] for GitLab.
// It can both poll resources via the GitLab REST API and receive real-time pipeline
// events through a token-authenticated webhook.
type Source struct {
	c        *gitLabClient
	webhook  webhookSettings
	syncLock sync.Mutex
}

const (
	loggerName = "ibdm:source:gitlab"

	projectResource     = "project"
	pipelineResource    = "pipeline"
	accessTokenResource = "accesstoken"
)

var (
	// ErrSourceCreation is returned when the source cannot be initialised.
	ErrSourceCreation = errors.New("source creation error")
	// ErrWebhookTokenMissing is returned when no webhook token is configured.
	ErrWebhookTokenMissing = errors.New("webhook token not configured")
	// ErrSignatureMismatch is returned when the incoming webhook token does not match.
	ErrSignatureMismatch = errors.New("webhook token mismatch")
	// ErrRetrievingAssets is returned when an API listing call fails.
	ErrRetrievingAssets = errors.New("error retrieving assets")
)

var _ source.SyncableSource = &Source{}
var _ source.WebhookSource = &Source{}

// NewSource constructs a [Source] from cfg, which it validates first (see [Config.Validate]); the
// webhook token is checked only when the webhook is requested. The secrets of cfg must be
// resolved. It returns [ErrSourceCreation] if the configuration is invalid.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceCreation, err)
	}
	return newSource(cfg.resolve()), nil
}

// newSource constructs a Source from validated settings.
func newSource(cfg sourceSettings) *Source {
	return &Source{
		c: &gitLabClient{
			config: cfg.API,
			http:   newHTTPClient(),
		},
		webhook: cfg.Webhook,
	}
}

// StartSyncProcess performs a full synchronisation of the requested resource types
// by listing assets from the GitLab API and sending them to results. Supported
// types are "project", "pipeline" and "accesstoken". Concurrent calls are a no-op.
//
// A failing call skips only what depends on it and the sync goes on: a failed
// page of a listing is skipped and the listing continues with the next page, a
// project whose languages cannot be read is sent without languages, a pipeline
// whose details cannot be read is skipped. Every failure is logged and the
// failures are returned together, wrapped in [ErrRetrievingAssets], when both
// the project walk and the group walk have ended. Access tokens that answer 401
// or 403 are skipped with an Error log and are not a failure. A cancelled sync
// stops and returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	var errs []error
	if _, ok := typesToSync[projectResource]; ok {
		errs = append(errs, s.syncProjectAssets(ctx, log, typesToSync, results)...)
	}

	if _, ok := typesToSync[accessTokenResource]; ok && ctx.Err() == nil {
		errs = append(errs, s.syncAccessTokenResources(ctx, log, results)...)
	}

	if ctx.Err() != nil {
		return nil
	}
	if len(errs) > 0 {
		log.Trace("sync completed", "failures", len(errs))
		return fmt.Errorf("%w: %w", ErrRetrievingAssets, errors.Join(errs...))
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

// syncProjectAssets iterates all GitLab projects page by page and sends upsert events to results,
// returning the failures it met. It stops when ctx is done.
func (s *Source) syncProjectAssets(ctx context.Context, log logger.Logger, typesToSync map[string]source.MappingExtras, results chan<- source.Data) []error {
	var errs []error
	it := s.c.listProjects()
	for {
		projects, err := it.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return errs
			}
			log.Error("error listing projects, skipping the page", "error", err.Error())
			errs = append(errs, fmt.Errorf("projects: %w", err))
			continue
		}

		for _, project := range projects {
			projectID, err := getIDFromItem(project)
			if err != nil {
				continue
			}

			errs = append(errs, s.syncProject(ctx, log, typesToSync, project, projectID, results)...)
			if ctx.Err() != nil {
				return errs
			}
		}
	}

	return errs
}

// syncProject sends one project with its languages, then its access tokens and pipelines when
// they are requested, returning the failures it met. A project whose languages cannot be read is
// sent without languages.
func (s *Source) syncProject(ctx context.Context, log logger.Logger, typesToSync map[string]source.MappingExtras, project map[string]any, projectID string, results chan<- source.Data) []error {
	var errs []error

	langs, err := s.c.getProjectLanguages(ctx, projectID)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		log.Error("error fetching project languages, sending the project without languages", "project_id", projectID, "error", err.Error())
		errs = append(errs, fmt.Errorf("languages of project %s: %w", projectID, err))
		langs = map[string]any{}
	}

	if err := send(ctx, results, source.Data{
		Type:      projectResource,
		Operation: source.DataOperationUpsert,
		Values:    projectWrapper(project, langs),
		Time:      updatedAtOrNow(project),
	}); err != nil {
		return errs
	}

	if _, ok := typesToSync[accessTokenResource]; ok {
		errs = append(errs, s.syncProjectAccessTokens(ctx, log, project, projectID, results)...)
		if ctx.Err() != nil {
			return errs
		}
	}

	if _, ok := typesToSync[pipelineResource]; ok {
		errs = append(errs, s.syncProjectPipelines(ctx, log, project, projectID, results)...)
	}

	return errs
}

// syncProjectAccessTokens iterates all access tokens for a given project and sends upsert events
// to results, returning the failures it met. Pages that answer 401 or 403 are skipped and are not
// a failure.
func (s *Source) syncProjectAccessTokens(ctx context.Context, log logger.Logger, project map[string]any, projectID string, results chan<- source.Data) []error {
	var errs []error
	tokenIt := s.c.listProjectAccessTokens(projectID)
	for {
		tokens, err := tokenIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			break
		}

		if err != nil && errors.Is(err, ErrNotAccessible) {
			log.Error("skipping project access tokens: insufficient permissions", "project_id", projectID)
			continue
		}

		if err != nil {
			if ctx.Err() != nil {
				return errs
			}
			log.Error("error listing project access tokens, skipping the page", "project_id", projectID, "error", err.Error())
			errs = append(errs, fmt.Errorf("access tokens of project %s: %w", projectID, err))
			continue
		}

		for _, token := range tokens {
			if err := send(ctx, results, source.Data{
				Type:      accessTokenResource,
				Operation: source.DataOperationUpsert,
				Values: map[string]any{
					projectResource: project,
					"token":         token,
				},
				Time: accessTokenTimeOrNow(token),
			}); err != nil {
				return errs
			}
		}
	}
	return errs
}

// syncProjectPipelines iterates all pipelines for a given project and sends upsert events to
// results, returning the failures it met. A pipeline whose details cannot be read is skipped.
func (s *Source) syncProjectPipelines(ctx context.Context, log logger.Logger, project map[string]any, projectID string, results chan<- source.Data) []error {
	var errs []error
	pipelineIt := s.c.listProjectPipelines(projectID)
	for {
		pipelines, err := pipelineIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return errs
			}
			log.Error("error listing project pipelines, skipping the page", "project_id", projectID, "error", err.Error())
			errs = append(errs, fmt.Errorf("pipelines of project %s: %w", projectID, err))
			continue
		}

		for _, pipeline := range pipelines {
			pipelineID, _ := getIDFromItem(pipeline)

			fullPipeline, err := s.c.getPipeline(ctx, projectID, pipelineID)
			if err != nil {
				if ctx.Err() != nil {
					return errs
				}
				log.Error("error fetching pipeline, skipping it", "project_id", projectID, "pipeline_id", pipelineID, "error", err.Error())
				errs = append(errs, fmt.Errorf("pipeline %s of project %s: %w", pipelineID, projectID, err))
				continue
			}

			if err := send(ctx, results, source.Data{
				Type:      pipelineResource,
				Operation: source.DataOperationUpsert,
				Values: map[string]any{
					projectResource: project,
					"pipeline":      fullPipeline,
				},
				Time: pipelineTimeOrNow(fullPipeline),
			}); err != nil {
				return errs
			}
		}
	}
	return errs
}

// syncAccessTokenResources iterates all GitLab groups and, for each group, iterates all access tokens
// page by page, sending upsert events to results and returning the failures it met.
func (s *Source) syncAccessTokenResources(ctx context.Context, log logger.Logger, results chan<- source.Data) []error {
	var errs []error
	groupIt := s.c.listGroups()
	for {
		groups, err := groupIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return errs
			}
			log.Error("error listing groups, skipping the page", "error", err.Error())
			errs = append(errs, fmt.Errorf("groups: %w", err))
			continue
		}

		for _, group := range groups {
			groupID, err := getIDFromItem(group)
			if err != nil {
				continue
			}

			errs = append(errs, s.syncGroupAccessTokens(ctx, log, group, groupID, results)...)
			if ctx.Err() != nil {
				return errs
			}
		}
	}

	return errs
}

// syncGroupAccessTokens iterates all access tokens of a given group and sends upsert events to
// results, returning the failures it met. Pages that answer 401 or 403 are skipped and are not a
// failure.
func (s *Source) syncGroupAccessTokens(ctx context.Context, log logger.Logger, group map[string]any, groupID string, results chan<- source.Data) []error {
	var errs []error
	tokenIt := s.c.listGroupAccessTokens(groupID)
	for {
		tokens, err := tokenIt.next(ctx)
		if errors.Is(err, ErrIteratorDone) {
			break
		}

		if err != nil && errors.Is(err, ErrNotAccessible) {
			log.Error("skipping group access tokens: insufficient permissions", "group_id", groupID)
			continue
		}

		if err != nil {
			if ctx.Err() != nil {
				return errs
			}
			log.Error("error listing group access tokens, skipping the page", "group_id", groupID, "error", err.Error())
			errs = append(errs, fmt.Errorf("access tokens of group %s: %w", groupID, err))
			continue
		}

		for _, token := range tokens {
			if err := send(ctx, results, source.Data{
				Type:      accessTokenResource,
				Operation: source.DataOperationUpsert,
				Values: map[string]any{
					"group": group,
					"token": token,
				},
				Time: accessTokenTimeOrNow(token),
			}); err != nil {
				return errs
			}
		}
	}
	return errs
}

// validWebhookToken reports whether provided equals the configured token. GitLab sends the token
// in plain text, so the two are compared in constant time, through their SHA-256 hashes: the time
// taken reveals neither the content nor the length of the token.
func validWebhookToken(provided, configured string) bool {
	providedHash := sha256.Sum256([]byte(provided))
	configuredHash := sha256.Sum256([]byte(configured))
	return subtle.ConstantTimeCompare(providedHash[:], configuredHash[:]) == 1
}

// GetWebhook returns a [source.Webhook] that validates incoming GitLab pipeline
// webhook requests by comparing their token in constant time and dispatches matching
// events to results asynchronously. It returns an error matching [ErrWebhookTokenMissing]
// when no token is configured.
func (s *Source) GetWebhook(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) (source.Webhook, error) {
	if s.webhook.WebhookToken == "" {
		return source.Webhook{}, s.webhook.webhookTokenError()
	}

	log := logger.FromContext(ctx).WithName(loggerName)

	return source.Webhook{
		Method: http.MethodPost,
		Path:   s.webhook.WebhookPath,
		Handler: func(ctx context.Context, headers http.Header, body []byte) error {
			if !validWebhookToken(headers.Get(gitlabTokenHeader), s.webhook.WebhookToken) {
				log.Error("webhook token validation failed")
				return ErrSignatureMismatch
			}

			inflight.Go(ctx, func(ctx context.Context) {
				eventType := headers.Get(gitlabEventHeader)
				processor, ok := eventProcessors[eventType]
				if !ok {
					log.Debug("ignoring unsupported event", gitlabEventHeader, eventType)
					return
				}

				data, err := processor.process(ctx, s.c, typesToStream, body)
				if err != nil {
					log.Error("error processing webhook event", "event", eventType, "error", err.Error())
					return
				}

				for _, d := range data {
					select {
					case results <- d:
					case <-ctx.Done():
						log.Debug("context done before every item of the webhook event was sent", "event", eventType)
						return
					}
				}
			})

			return nil
		},
	}, nil
}

// updatedAtOrNow reads the updated_at field from a GitLab API item and parses it
// as RFC3339. When absent or unparsable it falls back to time.Now().
func updatedAtOrNow(item map[string]any) time.Time {
	if updatedAt, ok := item["updated_at"].(string); ok {
		if t, err := time.Parse(time.RFC3339, updatedAt); err == nil {
			return t
		}
	}

	return time.Now()
}

// pipelineTimeOrNow reads the finished_at field from a GitLab API item and parses it
// as RFC3339. When finished_at is absent or unparsable, it tries the created_at field, and finally
// falls back to time.Now().
func pipelineTimeOrNow(item map[string]any) time.Time {
	if finishedAt, ok := item["finished_at"].(string); ok {
		if t, err := time.Parse(time.RFC3339, finishedAt); err == nil {
			return t
		}
	} else if createdAt, ok := item["created_at"].(string); ok {
		if t, err := time.Parse(time.RFC3339, createdAt); err == nil {
			return t
		}
	}

	return time.Now()
}

// accessTokenTimeOrNow reads the created_at field from a GitLab API item and parses it
// as RFC3339. When absent or unparsable it falls back to time.Now().
func accessTokenTimeOrNow(item map[string]any) time.Time {
	if createdAt, ok := item["created_at"].(string); ok {
		if t, err := time.Parse(time.RFC3339, createdAt); err == nil {
			return t
		}
	}

	return time.Now()
}

// getIDFromItem extracts the numeric ID from a GitLab API item.
func getIDFromItem(item map[string]any) (string, error) {
	idFloat, ok := item["id"].(float64)
	if !ok {
		return "", errors.New("item missing id field")
	}

	return strconv.FormatInt(int64(idFloat), 10), nil
}

// projectWrapper wraps a project and its languages into a single map.
func projectWrapper(project, languages map[string]any) map[string]any {
	projectWrapped := make(map[string]any)
	projectWrapped["project"] = project
	projectWrapped["project_languages"] = languages
	return projectWrapped
}
