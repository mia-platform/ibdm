// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azuredevops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mia-platform/ibdm/internal/inflight"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

var (
	ErrDevOpsSource = errors.New("azure devops source")

	ErrNoAuthenticationHeaderFound        = errors.New("no authentication header found in request")
	ErrMultipleAuthenticationHeadersFound = errors.New("multiple authentication headers found in request")
	ErrInvalidAuthenticationType          = errors.New("invalid authentication type in request")
	ErrUnauthorized                       = errors.New("unauthorized request")

	ErrInvalidWebhookPayload = errors.New("invalid webhook payload")
)

const (
	logName = "ibdm:source:azuredevops"

	extraEventNamesKey = "eventNames"
)

var _ source.SyncableSource = &Source{}
var _ source.WebhookSource = &Source{}
var _ source.ClosableSource = &Source{}

// Source implement both source.WebhookSource and source.SyncableSource for Azure DevOps.
type Source struct {
	api     apiSettings
	webhook webhookSettings

	syncContext atomic.Pointer[processContext]
	syncLock    sync.Mutex
}

// processContext holds references needed for a sync process lifecycle.
type processContext struct {
	cancel context.CancelFunc
}

// NewSource constructs a Source from cfg, which it validates first (see Config.Validate). The
// secrets of cfg must be resolved. It returns ErrDevOpsSource if the configuration is invalid.
// The settings a sync or the webhook needs are checked again when the sync starts or the webhook
// is requested.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, handleErr(err)
	}
	return newSource(cfg.resolve()), nil
}

// newSource constructs a Source from settings.
func newSource(cfg sourceSettings) *Source {
	return &Source{
		api:     cfg.API,
		webhook: cfg.Webhook,
	}
}

// StartSyncProcess implement source.SyncableSource interface.
//
// Every requested type is listed with its own paged request, in lexical order. A failing request
// skips only its type, including an answer with a status other than 2xx such as an expired token:
// the pages read before the failure are kept, the remaining pages are not read, and the next type
// runs. Every failure is logged and the failures are returned together, wrapped in
// [ErrDevOpsSource], when the sync ends. A cancelled sync stops and returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToFilter map[string]source.MappingExtras, dataChannel chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(logName)
	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	if err := s.api.syncError(); err != nil {
		return handleErr(err)
	}

	client, err := s.api.client()
	if err != nil {
		return handleErr(err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	s.syncContext.Store(&processContext{
		cancel: cancel,
	})
	defer s.syncContext.Store(nil)

	errs := syncResources(ctx, log, client, typesToFilter, dataChannel)
	if ctx.Err() != nil {
		return nil
	}
	if len(errs) > 0 {
		log.Trace("sync completed", "failures", len(errs))
		return fmt.Errorf("%w: %w", ErrDevOpsSource, errors.Join(errs...))
	}
	return nil
}

// GetWebhook implement source.WebhookSource interface.
func (s *Source) GetWebhook(ctx context.Context, typesToStream map[string]source.MappingExtras, results chan<- source.Data) (source.Webhook, error) {
	if err := s.webhook.webhookError(); err != nil {
		return source.Webhook{}, handleErr(err)
	}

	return source.Webhook{
		Method:  http.MethodPost,
		Path:    s.webhook.WebhookPath,
		Handler: s.webhookHandler(typesToStream, results),
	}, nil
}

func extractDataFromPayload(payload map[string]any) (string, map[string]any, time.Time, error) {
	eventType, found := payload["eventType"]
	if !found {
		return "", nil, time.Time{}, fmt.Errorf("%w: missing eventType", ErrInvalidWebhookPayload)
	}

	resource, ok := payload["resource"].(map[string]any)
	if !ok {
		return "", nil, time.Time{}, fmt.Errorf("%w: invalid resource field", ErrInvalidWebhookPayload)
	}

	operationTime := timeSource()
	timeStamp, ok := resource["utcTimestamp"].(string)
	if ok {
		if parsedTime, err := time.Parse(time.RFC3339Nano, timeStamp); err == nil {
			operationTime = parsedTime
		}
	}

	eventTypeStr, ok := eventType.(string)
	if !ok {
		return "", nil, time.Time{}, fmt.Errorf("%w: eventType is not a string", ErrInvalidWebhookPayload)
	}

	return eventTypeStr, resource, operationTime, nil
}

func (s *Source) webhookHandler(typesToStream map[string]source.MappingExtras, dataChannel chan<- source.Data) source.WebhookHandler {
	return func(ctx context.Context, headers http.Header, body []byte) error {
		log := logger.FromContext(ctx).WithName(logName)
		log.Trace("received webhook from Azure DevOps")
		if err := s.webhookValidation(headers); err != nil {
			log.Debug("webhook failed authentication", "error", err)
			return handleErr(err)
		}

		inflight.Go(ctx, func(ctx context.Context) {
			dispatchWebhookEvent(ctx, log, body, typesToStream, dataChannel)
		})
		return nil
	}
}

// dispatchWebhookEvent parses a webhook body and emits its resource to every type with a mapping
// listing its event type. It stops sending when ctx is done.
func dispatchWebhookEvent(ctx context.Context, log logger.Logger, body []byte, typesToStream map[string]source.MappingExtras, dataChannel chan<- source.Data) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		log.Error("failed to unmarshal webhook payload", "error", err)
		return
	}

	eventType, resource, operationTime, err := extractDataFromPayload(payload)
	if err != nil {
		log.Error("failed to extract data from webhook payload", "error", err)
		return
	}

	operation := source.DataOperationUpsert
	if strings.HasSuffix(eventType, ".deleted") {
		operation = source.DataOperationDelete
	}

	// every type with a mapping listing the event receives it, in lexical order of type, so
	// that the outcome never depends on the map iteration order.
	handled := false
	for _, typeString := range slices.Sorted(maps.Keys(typesToStream)) {
		extras := typesToStream[typeString]
		matched := matchingMappings(extras, eventType)
		if len(matched) == 0 {
			continue
		}

		log.Debug("webhook handled", "webhookType", eventType, "resourceType", typeString)
		handled = true
		data := source.Data{
			Type:      typeString,
			Operation: operation,
			Time:      operationTime,
			Values:    webhookValues(typeString, resource),
			Mappings:  extras.Target(matched),
		}
		select {
		case dataChannel <- data:
		case <-ctx.Done():
			log.Debug("context done before every item of the webhook event was sent", "webhookType", eventType)
			return
		}
	}

	if !handled {
		log.Trace("webhook event type not configured to be streamed", "eventType", eventType)
	}
}

// matchingMappings returns, in lexical order, the names of the mappings in extras whose
// eventNames list eventType.
func matchingMappings(extras source.MappingExtras, eventType string) []string {
	matched := make([]string, 0, len(extras))
	for _, name := range extras.Names() {
		if eventNamesContain(extras[name], eventType) {
			matched = append(matched, name)
		}
	}

	return matched
}

// webhookValues returns the payload a webhook resource produces for typeString: the repository
// object for a git repository, the whole resource otherwise. The payload is a shallow copy, because
// one resource can be emitted for several types and the mapping functions can write into the top
// level of the map they are handed.
func webhookValues(typeString string, resource map[string]any) map[string]any {
	if strings.EqualFold(typeString, gitRepositoryType) {
		if repo, ok := resource["repository"].(map[string]any); ok {
			return maps.Clone(repo)
		}
	}

	return maps.Clone(resource)
}

// eventNamesContain reports whether the eventNames list of a mapping extra contains eventType,
// ignoring case. Entries that are not strings are skipped.
func eventNamesContain(extra source.Extra, eventType string) bool {
	eventNames, ok := extra[extraEventNamesKey].([]any)
	if !ok {
		return false
	}

	for _, eventName := range eventNames {
		if eventNameString, ok := eventName.(string); ok && strings.EqualFold(eventType, eventNameString) {
			return true
		}
	}

	return false
}

func (s *Source) webhookValidation(headers http.Header) error {
	authHeader, found := headers["Authorization"]
	switch {
	case !found && len(s.webhook.WebhookUser) == 0 && len(s.webhook.WebhookPassword) == 0:
		return nil
	case !found:
		return fmt.Errorf("%w: %w", ErrNoAuthenticationHeaderFound, ErrUnauthorized)
	}

	if len(authHeader) > 1 {
		return fmt.Errorf("%w: %w", ErrMultipleAuthenticationHeadersFound, ErrUnauthorized)
	}
	parts := strings.Fields(authHeader[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "basic") {
		return fmt.Errorf("%w: %w", ErrInvalidAuthenticationType, ErrUnauthorized)
	}

	buffer := new(bytes.Buffer)
	fmt.Fprintf(buffer, "%s:%s", s.webhook.WebhookUser, s.webhook.WebhookPassword)
	expectedAuthentication := base64.StdEncoding.AppendEncode([]byte{}, buffer.Bytes())
	expectedAuthenticationHash := sha256.Sum256(expectedAuthentication)
	authenticationHash := sha256.Sum256([]byte(parts[1]))
	if subtle.ConstantTimeCompare(expectedAuthenticationHash[:], authenticationHash[:]) == 1 {
		return nil
	}

	return ErrUnauthorized
}

// Close implement source.ClosableSource interface.
func (s *Source) Close(ctx context.Context, _ time.Duration) error {
	log := logger.FromContext(ctx).WithName(logName)
	log.Debug("closing Microsoft Azure client")

	syncClient := s.syncContext.Swap(nil)
	if syncClient != nil {
		log.Debug("cancelling sync process")
		syncClient.cancel()
	}

	log.Trace("closed Microsoft Azure client")
	return nil
}

// handleError always wraps the given error with ErrAzureDevOpsSource.
// It also unwraps some errors to cleanup the error message and removing unnecessary layers.
func handleErr(err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, context.Canceled) {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrDevOpsSource, err)
}
