// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package console

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
	"github.com/mia-platform/ibdm/internal/source/console/service"
)

const (
	loggerName                         = "ibdm:source:console"
	authHeaderName                     = "X-Mia-Signature"
	configurationResource              = "configuration"
	projectResource                    = "project"
	revisionResource                   = "revision"
	serviceResource                    = "service"
	customResourceResource             = "custom-resource"
	clusterResource                    = "cluster"
	clusterProjectRelationshipResource = "clusterProjectRelationship"
	linkedProjectsField                = "linkedProjects"
)

var (
	ErrSourceCreation       = errors.New("source creation error")
	ErrUnmarshalingEvent    = errors.New("error unmarshaling event")
	ErrEventChainProcessing = errors.New("error in event processing chain")
	ErrSignatureMismatch    = errors.New("webhook signature mismatch")
	ErrRetrievingAssets     = errors.New("error retrieving assets")
	ErrWebhookSecretMissing = errors.New("webhook secret not configured")

	configurationChainTypes = []string{projectResource, revisionResource, serviceResource, customResourceResource}
	timeSource              = time.Now
)

// webhookClient wraps the webhook configuration needed to receive and
// validate incoming Console webhook requests.
type webhookClient struct {
	config webhookConfig
}

var _ source.WebhookSource = &Source{}
var _ source.SyncableSource = &Source{}

// Source implements [source.WebhookSource] and [source.SyncableSource] for the
// Mia Platform Console. It can both poll all assets via the Console API and
// receive real-time mutations through a signed webhook.
type Source struct {
	c  *webhookClient
	cs *service.ConsoleService

	syncLock sync.Mutex
}

// NewSource constructs a [Source] by reading its configuration from environment
// variables and initialising the underlying Console API client. It returns
// [ErrSourceCreation] if either the webhook config or the API client cannot be
// created.
func NewSource() (*Source, error) {
	config, err := loadConfigFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceCreation, err)
	}

	cs, err := service.NewConsoleService()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceCreation, err)
	}

	return &Source{
		c:  &webhookClient{config: *config},
		cs: cs,
	}, nil
}

// StartSyncProcess performs a full synchronisation of the requested resource
// types. It walks the projects (with their revisions and configurations) and
// the tenants (with their clusters) of the Console API, and sends every item to
// results as soon as it is built. It returns nil when ctx is cancelled, and the
// first Console API failure wrapped in [ErrRetrievingAssets] otherwise.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	wanted := selectedTypes(typesToSync)
	if !wanted.projectWalk() && !wanted.clusterWalk() {
		log.Debug("no known types found, end early")
		return nil
	}

	var err error
	if wanted.projectWalk() {
		log.Trace("project walk started")
		err = s.syncProjects(ctx, wanted, results)
		log.Trace("project walk done")
	}
	if err == nil && wanted.clusterWalk() && ctx.Err() == nil {
		log.Trace("cluster walk started")
		err = s.syncClusters(ctx, wanted, results)
		log.Trace("cluster walk done")
	}

	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRetrievingAssets, err)
	}
	return nil
}

// syncSelection records which resource types a sync has to emit.
type syncSelection struct {
	projects             bool
	revisions            bool
	services             bool
	customResources      bool
	clusters             bool
	clusterRelationships bool
}

// selectedTypes resolves the requested types against the resource types the
// sync knows how to emit.
func selectedTypes(types map[string]source.MappingExtras) syncSelection {
	has := func(t string) bool {
		_, ok := types[t]
		return ok
	}
	return syncSelection{
		projects:             has(projectResource),
		revisions:            has(revisionResource),
		services:             has(serviceResource),
		customResources:      has(customResourceResource),
		clusters:             has(clusterResource),
		clusterRelationships: has(clusterProjectRelationshipResource),
	}
}

// projectWalk reports whether any type emitted by the project walk is selected.
func (w syncSelection) projectWalk() bool {
	return w.projects || w.revisions || w.services || w.customResources
}

// clusterWalk reports whether any type emitted by the cluster walk is selected.
func (w syncSelection) clusterWalk() bool {
	return w.clusters || w.clusterRelationships
}

// send writes data to results, giving up when ctx is done.
func send(ctx context.Context, results chan<- source.Data, data source.Data) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case results <- data:
		return nil
	}
}

// filterTypes returns the subset of candidates that are present as keys in
// types, preserving the original ordering of candidates.
func filterTypes(candidates []string, types map[string]source.MappingExtras) []string {
	var result []string
	for _, t := range candidates {
		if _, ok := types[t]; ok {
			result = append(result, t)
		}
	}
	return result
}

// syncProjects fetches all projects from the Console API and, for each project,
// its revisions and their configurations, sending the selected project,
// revision, service and custom-resource items to results as they are built.
// Services and custom resources are only emitted for the project's default
// branch. It stops at the first failing Console API call or when a send fails.
func (s *Source) syncProjects(ctx context.Context, wanted syncSelection, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	projects, err := s.cs.GetProjects(ctx)
	if err != nil {
		return fmt.Errorf("projects: %w", err)
	}
	log.Trace("fetched projects", "count", len(projects))

	for _, project := range projects {
		if wanted.projects {
			if err := send(ctx, results, createProjectData(project, timeSource(), source.DataOperationUpsert)); err != nil {
				return err
			}
		}

		projectID := project["_id"].(string)
		log.Trace("fetching revisions for project", "_id", projectID, "projectId", project["projectId"])
		revisions, err := s.cs.GetRevisions(ctx, projectID)
		if err != nil {
			return fmt.Errorf("revisions of project %s: %w", projectID, err)
		}
		log.Trace("fetched revisions", "count", len(revisions), "_id", projectID, "projectId", project["projectId"])

		for _, revision := range revisions {
			revName := revision["name"].(string)
			if wanted.revisions {
				if err := send(ctx, results, createRevisionData(project, revName, timeSource(), source.DataOperationUpsert)); err != nil {
					return err
				}
			}

			log.Trace("fetching configuration for project", "_id", projectID, "projectId", project["projectId"], "revisionName", revName)
			configuration, err := s.cs.GetConfiguration(ctx, projectID, revName)
			if err != nil {
				return fmt.Errorf("configuration of revision %s of project %s: %w", revName, projectID, err)
			}
			customRemoveFields(configuration)

			if !wanted.services && !wanted.customResources {
				continue
			}
			defaultBranch, ok := project["defaultBranch"].(string)
			if !ok {
				log.Trace("nil defaultBranch for project", "_id", projectID, "projectId", project["projectId"], "revisionName", revName)
				continue
			}
			if revName != defaultBranch {
				continue
			}

			if err := emitConfigurationItems(ctx, project, revName, configuration, wanted.services, wanted.customResources, timeSource(), source.DataOperationUpsert, results); err != nil {
				return err
			}
		}
	}

	return nil
}

// emitConfigurationItems sends to results a service item for every entry of
// the configuration's services that passes isServiceValid, when wantServices
// is set, and a custom-resource item for every entry that passes
// isCustomResourceValid, when wantCustomResources is set.
func emitConfigurationItems(ctx context.Context, project map[string]any, revisionName string, configuration map[string]any,
	wantServices, wantCustomResources bool, t time.Time, operation source.DataOperation, results chan<- source.Data) error {
	for _, svc := range configuration["services"].(map[string]any) {
		svcMap := svc.(map[string]any)
		if wantServices && isServiceValid(svcMap) {
			if err := send(ctx, results, createServiceData(project, revisionName, svcMap, t, operation)); err != nil {
				return err
			}
		}
		if wantCustomResources && isCustomResourceValid(svcMap) {
			if err := send(ctx, results, createCustomResourceData(project, revisionName, svcMap, t, operation)); err != nil {
				return err
			}
		}
	}
	return nil
}

// customRemoveFields strips heavy or irrelevant fields from a raw
// configuration map in-place to reduce downstream payload size.
func customRemoveFields(configuration map[string]any) {
	if fdConfig, ok := configuration["fastDataConfig"].(map[string]any); ok {
		fdConfig["castFunctions"] = nil
	}
	if plugin, ok := configuration["microfrontendPluginsConfig"].(map[string]any); ok {
		if bc, ok := plugin["backofficeConfigurations"].(map[string]any); ok {
			bc["services"] = nil
		}
	}
}

// buildProjectData returns a normalised project map containing only the
// canonical identifier fields (_id, projectId, name, tenantId).
func buildProjectData(project map[string]any) map[string]any {
	return map[string]any{
		"_id":       project["_id"],
		"projectId": project["projectId"],
		"name":      project["name"],
		"tenantId":  project["tenantId"],
		"info":      project["info"],
	}
}

// buildRevisionData returns a minimal revision map keyed by "name".
func buildRevisionData(revisionName string) map[string]any {
	return map[string]any{"name": revisionName}
}

// buildServiceData returns a service map with normalized dockerImage field.
func buildServiceData(svc map[string]any) map[string]any {
	dockerImage, ok := svc["dockerImage"].(string)
	if ok {
		svc["dockerImage"] = ensureDockerImageTag(dockerImage)
	}
	return svc
}

// ensureDockerImageTag guarantees that a Docker image reference always carries
// an explicit tag, defaulting to "latest" if none is present.
func ensureDockerImageTag(image string) string {
	if image == "" {
		return image
	}

	// Digest references are already version-pinned.
	if strings.Contains(image, "@") {
		return image
	}

	// Only inspect the last path component so registry ports are not confused with tags.
	lastSegment := image
	if idx := strings.LastIndex(image, "/"); idx != -1 {
		lastSegment = image[idx+1:]
	}

	// A non-empty tag is present when the last segment contains ":" followed
	// by at least one character.
	if colonIdx := strings.Index(lastSegment, ":"); colonIdx != -1 && colonIdx < len(lastSegment)-1 {
		return image
	}

	return image + ":latest"
}

// isServiceValid reports whether svc qualifies for synchronisation. A service
// is valid when its type is "custom" and it is not marked as advanced.
func isServiceValid(svc map[string]any) bool {
	svcType, typeFound := svc["type"]
	advanced, advancedFound := svc["advanced"]
	return typeFound && advancedFound && svcType.(string) == "custom" && !advanced.(bool)
}

// isCustomResourceValid reports whether svc qualifies as a custom resource for
// synchronisation. A service is a custom resource when its type is "custom-resource".
func isCustomResourceValid(svc map[string]any) bool {
	svcType, typeFound := svc["type"]
	return typeFound && svcType.(string) == customResourceResource
}

// createProjectData assembles a [source.Data] upsert entry for a project,
// embedding the normalised project maps.
func createProjectData(project map[string]any, t time.Time, operation source.DataOperation) source.Data {
	return source.Data{
		Type:      projectResource,
		Operation: operation,
		Time:      t,
		Values: map[string]any{
			projectResource: project,
		},
	}
}

// createRevisionData assembles a [source.Data] upsert entry for a revision,
// embedding the normalised project and revision maps.
func createRevisionData(project map[string]any, revisionName string, t time.Time, operation source.DataOperation) source.Data {
	return source.Data{
		Type:      revisionResource,
		Operation: operation,
		Time:      t,
		Values: map[string]any{
			projectResource:  buildProjectData(project),
			revisionResource: buildRevisionData(revisionName),
		},
	}
}

// createServiceData assembles a [source.Data] upsert entry for a service,
// embedding the normalised project, revision and service maps.
func createServiceData(project map[string]any, revisionName string, svc map[string]any, t time.Time, operation source.DataOperation) source.Data {
	return source.Data{
		Type:      serviceResource,
		Operation: operation,
		Time:      t,
		Values: map[string]any{
			"project":  buildProjectData(project),
			"revision": buildRevisionData(revisionName),
			"service":  buildServiceData(svc),
		},
	}
}

// createCustomResourceData assembles a [source.Data] upsert entry for a custom
// resource, embedding the normalised project, revision and raw custom resource maps.
func createCustomResourceData(project map[string]any, revisionName string, svc map[string]any, t time.Time, operation source.DataOperation) source.Data {
	return source.Data{
		Type:      customResourceResource,
		Operation: operation,
		Time:      t,
		Values: map[string]any{
			"project":        buildProjectData(project),
			"revision":       buildRevisionData(revisionName),
			"customResource": svc,
		},
	}
}

// syncClusters fetches all tenants from the Console API and, for each tenant,
// its clusters, sending the selected cluster and cluster-project relationship
// items to results as they are built. It stops at the first failing Console
// API call or when a send fails.
func (s *Source) syncClusters(ctx context.Context, wanted syncSelection, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	tenants, err := s.cs.GetTenants(ctx)
	if err != nil {
		return fmt.Errorf("tenants: %w", err)
	}
	log.Trace("fetched tenants", "count", len(tenants))

	for _, tenant := range tenants {
		tenantID, ok := tenant["companyId"].(string)
		if !ok || tenantID == "" {
			log.Debug("tenant missing companyId, skipping", "tenant", tenant)
			continue
		}

		clusters, err := s.cs.GetClusters(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("clusters of tenant %s: %w", tenantID, err)
		}
		log.Trace("fetched clusters", "count", len(clusters), "tenantId", tenantID)

		for _, cluster := range clusters {
			if err := sendClusterItems(ctx, wanted, cluster, results); err != nil {
				return err
			}
		}
	}

	return nil
}

// sendClusterItems sends the selected cluster item and one relationship item
// for every linked project of cluster to results.
func sendClusterItems(ctx context.Context, wanted syncSelection, cluster map[string]any, results chan<- source.Data) error {
	clusterData := buildClusterData(cluster)

	if wanted.clusters {
		data := source.Data{
			Type:      clusterResource,
			Operation: source.DataOperationUpsert,
			Time:      timeSource(),
			Values:    map[string]any{clusterResource: clusterData},
		}
		if err := send(ctx, results, data); err != nil {
			return err
		}
	}

	if !wanted.clusterRelationships {
		return nil
	}
	linkedProjects, _ := cluster[linkedProjectsField].([]any)
	for _, lp := range linkedProjects {
		linkedProject, ok := lp.(map[string]any)
		if !ok {
			continue
		}
		data := source.Data{
			Type:      clusterProjectRelationshipResource,
			Operation: source.DataOperationUpsert,
			Time:      timeSource(),
			Values: map[string]any{
				projectResource: linkedProject,
				clusterResource: clusterData,
			},
		}
		if err := send(ctx, results, data); err != nil {
			return err
		}
	}
	return nil
}

// buildClusterData returns a cluster map with the linkedProjects field removed,
// since it is not needed in the cluster item payload.
func buildClusterData(cluster map[string]any) map[string]any {
	result := make(map[string]any, len(cluster))
	for k, v := range cluster {
		if k != linkedProjectsField {
			result[k] = v
		}
	}
	return result
}

// GetWebhook returns a [source.Webhook] that validates incoming Console
// webhook requests against a shared secret and dispatches matching events to
// results asynchronously. It returns [ErrWebhookSecretMissing] when no secret
// is configured.
func (s *Source) GetWebhook(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) (source.Webhook, error) {
	log := logger.FromContext(ctx).WithName(loggerName)

	if s.c.config.WebhookSecret == "" {
		return source.Webhook{}, ErrWebhookSecretMissing
	}

	var webhookTypes []string
	for t := range typesToStream {
		switch t {
		case projectResource:
			webhookTypes = append(webhookTypes, t)
		case revisionResource, serviceResource, customResourceResource:
			webhookTypes = append(webhookTypes, configurationResource)
		}
	}

	return source.Webhook{
		Method: http.MethodPost,
		Path:   s.c.config.WebhookPath,
		Handler: func(ctx context.Context, headers http.Header, body []byte) error {
			if !validateSignature(ctx, body, s.c.config.WebhookSecret, headers.Get(authHeaderName)) {
				log.Error("webhook signature validation failed")
				return ErrSignatureMismatch
			}

			var ev event
			if err := json.Unmarshal(body, &ev); err != nil {
				log.Error(ErrUnmarshalingEvent.Error(), "bodySize", len(body), "error", err.Error())
				return fmt.Errorf("%w: %w", ErrUnmarshalingEvent, err)
			}

			if !ev.IsTypeIn(webhookTypes) {
				log.Debug("ignoring event with unlisted type", "eventName", ev.EventName, "resource", ev.GetResource())
				return nil
			}

			log.Trace("received event", "type", ev.EventName, "resource", ev.GetResource(), "payload", ev.Payload, "timestamp", ev.UnixEventTimestamp())

			go func(ctx context.Context) {
				if err := s.handleEvent(ctx, ev, typesToStream, results); err != nil {
					log.Error("error processing event chain", "error", err.Error())
				}
			}(ctx)
			return nil
		},
	}, nil
}

// handleEvent routes an incoming event to the appropriate processing path.
// Configuration events are expanded via configurationEventChain; all other
// events are forwarded to channel as-is.
func (s *Source) handleEvent(ctx context.Context, ev event, types map[string]source.MappingExtras, channel chan<- source.Data) error {
	switch ev.GetResource() {
	case configurationResource:
		subtypes := filterTypes(configurationChainTypes, types)
		if err := s.configurationEventChain(ctx, ev, subtypes, channel); err != nil {
			return fmt.Errorf("%w: %w", ErrEventChainProcessing, err)
		}
	default:
		channel <- source.Data{
			Type:      ev.GetResource(),
			Operation: ev.Operation(),
			Values:    ev.Payload,
			Time:      ev.UnixEventTimestamp(),
		}
	}
	return nil
}

// configurationEventChain enriches a configuration webhook event by fetching
// the full project from the Console API and emitting revision and/or service
// data entries to channel based on the requested types.
func (s *Source) configurationEventChain(ctx context.Context, ev event, types []string, channel chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)

	if ev.Payload == nil {
		return errors.New("configuration event payload is nil")
	}
	projectID, ok := ev.Payload["projectId"].(string)
	if !ok {
		return errors.New("configuration event payload missing projectId")
	}
	revisionName, ok := ev.Payload["revisionName"].(string)
	if !ok {
		return errors.New("configuration event payload missing revisionName")
	}

	log.Trace("fetching full project", "_id", projectID)
	project, err := s.cs.GetProject(ctx, projectID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRetrievingAssets, err)
	}

	for _, t := range types {
		switch t {
		case projectResource:
			channel <- createProjectData(project, ev.UnixEventTimestamp(), ev.Operation())
		case revisionResource:
			channel <- createRevisionData(project, revisionName, ev.UnixEventTimestamp(), ev.Operation())
		case serviceResource, customResourceResource:
			// processed together after the loop to share one GetConfiguration call
		}
	}

	return s.processConfigurationServices(ctx, project, projectID, revisionName, ev, types, channel)
}

// processConfigurationServices fetches the project configuration once and emits
// service and custom-resource items for the given event to channel. Only the
// project's default branch is processed; non-default revisions are skipped.
func (s *Source) processConfigurationServices(ctx context.Context, project map[string]any, projectID, revisionName string, ev event, types []string, channel chan<- source.Data) error {
	syncServices := slices.Contains(types, serviceResource)
	syncCustomResources := slices.Contains(types, customResourceResource)
	if !syncServices && !syncCustomResources {
		return nil
	}
	if revisionName != project["defaultBranch"].(string) {
		return nil
	}

	configuration, err := s.cs.GetConfiguration(ctx, projectID, revisionName)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRetrievingAssets, err)
	}

	for _, svc := range configuration["services"].(map[string]any) {
		svcMap := svc.(map[string]any)
		if syncServices && isServiceValid(svcMap) {
			channel <- createServiceData(project, revisionName, svcMap, ev.UnixEventTimestamp(), ev.Operation())
		}
		if syncCustomResources && isCustomResourceValid(svcMap) {
			channel <- createCustomResourceData(project, revisionName, svcMap, ev.UnixEventTimestamp(), ev.Operation())
		}
	}
	return nil
}

// validateSignature verifies a Console webhook request by computing
// SHA-256(body || secret) and comparing the result with the hex-encoded
// signature from then header (with an optional "sha256=" prefix stripped).
func validateSignature(ctx context.Context, body []byte, secret, signatureHeader string) bool {
	log := logger.FromContext(ctx).WithName(loggerName)

	signature, _ := strings.CutPrefix(signatureHeader, "sha256=")

	hasher := sha256.New()
	hasher.Write(body)
	hasher.Write([]byte(secret))
	generatedMAC := hasher.Sum(nil)

	expectedMac, err := hex.DecodeString(signature)
	if err != nil {
		log.Error("error decoding webhook signature", "error", err.Error())
		return false
	}

	return hmac.Equal(generatedMAC, expectedMac)
}
