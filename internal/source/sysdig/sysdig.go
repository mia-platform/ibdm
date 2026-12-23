// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package sysdig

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
	loggerName = "ibdm:source:sysdig"

	// vulnerabilityType is the only data type supported by the Sysdig source.
	vulnerabilityType = "vulnerability"

	// sysqlVulnerabilityQuery is the hardcoded SysQL query for fetching all
	// image vulnerabilities. A future version may introduce user-configurable
	// queries if filtering or additional entity types are needed.
	sysqlVulnerabilityQuery = "MATCH Image AS img AFFECTED_BY Vulnerability AS vuln RETURN img, vuln"
)

var (
	// ErrSysdigSource wraps all errors originating from the Sysdig source.
	ErrSysdigSource = errors.New("sysdig source")

	// knownTypes maps supported data type keys to their SysQL queries.
	knownTypes = map[string]string{
		vulnerabilityType: sysqlVulnerabilityQuery,
	}

	// timeSource is a package-level function for the current time, replaceable in tests.
	timeSource = time.Now
)

var _ source.SyncableSource = &Source{}
var _ source.WebhookSource = &Source{}

// Source implements [source.SyncableSource] and [source.WebhookSource] for
// Sysdig Secure. It queries the SysQL API to fetch vulnerability data and
// pushes results through the IBDM pipeline. It also accepts webhook
// notifications from Sysdig pipeline scans.
type Source struct {
	api        apiSettings
	webhook    webhookSettings
	client     *http.Client
	vulnClient *vulnerabilityClient

	// queries maps every data type the sync can emit to its SysQL query.
	queries map[string]string

	syncLock sync.Mutex
}

// NewSource constructs a [Source] from cfg, which it validates first (see [Config.Validate]).
// The secrets of cfg must be resolved. It returns [ErrSysdigSource] if the configuration is
// invalid.
func NewSource(cfg Config) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSysdigSource, err)
	}
	return newSource(cfg.resolve()), nil
}

// newSource constructs a Source from validated settings.
func newSource(cfg sourceSettings) *Source {
	return &Source{
		api:     cfg.API,
		webhook: cfg.Webhook,
		client: &http.Client{
			Timeout: cfg.API.HTTPTimeout,
		},
		vulnClient: &vulnerabilityClient{
			baseURL:     cfg.Webhook.VulnerabilityURL,
			bearerToken: cfg.Webhook.VulnerabilityToken,
			httpClient: &http.Client{
				Timeout: cfg.API.HTTPTimeout,
			},
		},
		queries: knownTypes,
	}
}

// StartSyncProcess performs a full synchronisation of the requested resource
// types by querying the Sysdig SysQL API and sending results to results.
// Only known data types are processed; unknown types are skipped with a debug
// log message.
//
// A data type that fails is logged and does not stop the others; a failed page
// ends that data type, keeping what was read before it. The failures are
// returned together, wrapped in [ErrSysdigSource], when every data type has
// been read. A cancelled sync stops and returns nil.
func (s *Source) StartSyncProcess(ctx context.Context, typesToSync map[string]source.MappingExtras, results chan<- source.Data) error {
	log := logger.FromContext(ctx).WithName(loggerName)
	if !s.syncLock.TryLock() {
		log.Debug("sync process already running")
		return nil
	}
	defer s.syncLock.Unlock()

	var errs []error
	for dataType := range typesToSync {
		if ctx.Err() != nil {
			return nil
		}

		query, ok := s.queries[dataType]
		if !ok {
			log.Debug("skipping unknown data type", "type", dataType)
			continue
		}

		log.Trace("starting sync for data type", "type", dataType)

		if err := s.syncType(ctx, dataType, query, results); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Error("error syncing data type", "type", dataType, "error", err.Error())
			errs = append(errs, fmt.Errorf("data type %s: %w", dataType, err))
			continue
		}

		log.Trace("completed sync for data type", "type", dataType)
	}

	if len(errs) > 0 {
		log.Trace("sync completed", "failedDataTypes", len(errs))
		return fmt.Errorf("%w: %w", ErrSysdigSource, errors.Join(errs...))
	}
	return nil
}

// syncType fetches all pages for a single data type and pushes each result
// row onto the results channel.
func (s *Source) syncType(ctx context.Context, dataType, query string, results chan<- source.Data) error {
	return queryAllPages(ctx, s.client, s.api.URL, s.api.APIToken, query, s.api.PageSize, func(items []map[string]any) error {
		for _, item := range items {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case results <- source.Data{
				Type:      dataType,
				Operation: source.DataOperationUpsert,
				Values:    item,
				Time:      timeSource(),
			}:
			}
		}
		return nil
	})
}
