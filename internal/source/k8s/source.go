// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

var (
	// ErrK8sSource wraps all errors originating from the Kubernetes implementation.
	ErrK8sSource = errors.New("k8s source")
	// ErrRetrievingAssets wraps errors that occur while fetching API resources during sync.
	ErrRetrievingAssets = errors.New("error retrieving assets")
)

var _ source.SyncableSource = &Source{}

// Source implements source.SyncableSource and source.EventSource for a Kubernetes cluster.
type Source struct {
	// apiServer is the API server URL of the monitored cluster, used to derive the cluster identity.
	apiServer string
	// clusterName is the human readable name of the cluster.
	clusterName string
	clientset   kubernetes.Interface
	// dynamic reads the CRD-backed kinds (ingressroute, certificate) as unstructured objects.
	dynamic dynamic.Interface

	syncLock sync.Mutex
}

// NewSource constructs a Source from cfg, which it validates first (see Config.Validate), and
// builds the Kubernetes clients. The secrets of cfg must be resolved. With AuthMethodInCluster, the
// client configuration is read from the pod ibdm runs in. It returns ErrK8sSource if the
// configuration is invalid, the in-cluster configuration cannot be read or the clients cannot be
// created.
func NewSource(cfg Config) (*Source, error) {
	return newSourceFromConfig(cfg, rest.InClusterConfig)
}

// newSourceFromConfig is NewSource with the function that reads the in-cluster configuration, so
// that tests can replace it.
func newSourceFromConfig(cfg Config, inClusterConfig inClusterConfigFunc) (*Source, error) {
	if err := cfg.Validate(settings.ModeNone); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrK8sSource, err)
	}
	resolved, err := cfg.resolve(inClusterConfig)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrK8sSource, err)
	}
	return newSource(resolved)
}

// newSource constructs a Source from validated settings, building the Kubernetes clients. It
// returns ErrK8sSource if they cannot be created.
func newSource(cfg sourceSettings) (*Source, error) {
	clientset, err := kubernetes.NewForConfig(cfg.restConfig)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrK8sSource, err)
	}

	dynamicClient, err := dynamic.NewForConfig(cfg.restConfig)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrK8sSource, err)
	}

	return &Source{
		apiServer:   cfg.restConfig.Host,
		clusterName: resolveClusterName(cfg.clusterName, cfg.restConfig.Host),
		clientset:   clientset,
		dynamic:     dynamicClient,
	}, nil
}

// handleErr converts errors leaving the package boundary: a context cancellation
// is a normal shutdown and returns nil, everything else is wrapped with ErrK8sSource.
// A deadline error is returned: every request to the API server is bounded by
// requestTimeout, and a request that hits it reports a deadline, which is a failure.
// A joined error is returned when any of its members is a real failure, so a
// cancellation never masks the failures of the other types.
func handleErr(err error) error {
	if err == nil || isCanceled(err) {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrK8sSource, err)
}

// isCanceled reports whether err is a context cancellation and nothing else: an error wrapping
// several errors is a cancellation only when every wrapped error is one.
func isCanceled(err error) bool {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		members := joined.Unwrap()
		for _, member := range members {
			if !isCanceled(member) {
				return false
			}
		}
		return len(members) > 0
	}

	return errors.Is(err, context.Canceled)
}

const (
	// requestTimeout bounds every single request made to the API server.
	requestTimeout = 30 * time.Second
	// pageSize is the number of objects requested per List call.
	pageSize int64 = 500
)

// resolveClusterName returns the configured cluster name or, when unset, the
// bare host (without scheme and port) of the API server.
func resolveClusterName(configured, apiServer string) string {
	if configured != "" {
		return configured
	}

	parsed, err := url.Parse(apiServer)
	if err != nil || parsed.Hostname() == "" {
		return strings.TrimPrefix(apiServer, "https://")
	}

	return parsed.Hostname()
}
