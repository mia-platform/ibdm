// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// eventTimeout bounds every wait on the stream, so that a regression fails instead of hanging.
const eventTimeout = 10 * time.Second

var (
	namespacesGVR   = corev1.SchemeGroupVersion.WithResource("namespaces")
	servicesGVR     = corev1.SchemeGroupVersion.WithResource("services")
	secretsGVR      = corev1.SchemeGroupVersion.WithResource("secrets")
	deploymentsGVR  = appsv1.SchemeGroupVersion.WithResource("deployments")
	statefulSetsGVR = appsv1.SchemeGroupVersion.WithResource("statefulsets")
	daemonSetsGVR   = appsv1.SchemeGroupVersion.WithResource("daemonsets")
)

// streamHarness runs StartEventStream against a fake clientset.
type streamHarness struct {
	t       *testing.T
	client  *fake.Clientset
	dynamic *dynamicfake.FakeDynamicClient
	results chan source.Data
	watches chan string
	done    chan error
	cancel  context.CancelFunc
	stop    sync.Once

	mu            sync.Mutex
	secretListing []string
}

// startStream starts the event stream for types and returns once every informer has
// established its watch, so that changes made afterwards cannot be missed.
func startStream(t *testing.T, types []string, objects ...runtime.Object) *streamHarness {
	t.Helper()
	return startStreamWithCRDs(t, types, nil, nil, objects...)
}

// startStreamWithCRDs is startStream with a fake discovery set up by configure (nil
// serves nothing) and a fake dynamic client preloaded with crdObjects.
func startStreamWithCRDs(t *testing.T, types []string, configure func(*fakediscovery.FakeDiscovery), crdObjects []runtime.Object, objects ...runtime.Object) *streamHarness {
	t.Helper()
	setupFixedTime(t)

	harness := &streamHarness{
		t:       t,
		client:  fake.NewClientset(objects...),
		results: make(chan source.Data, 100),
		watches: make(chan string, 100),
		done:    make(chan error, 1),
	}
	harness.client.PrependWatchReactor("*", func(action k8stesting.Action) (bool, watch.Interface, error) {
		watcher, err := harness.client.Tracker().Watch(action.GetResource(), action.GetNamespace())
		if err != nil {
			return false, nil, err
		}
		harness.watches <- action.GetResource().Resource
		return true, watcher, nil
	})
	discovery, ok := harness.client.Discovery().(*fakediscovery.FakeDiscovery)
	require.True(t, ok)
	if configure != nil {
		configure(discovery)
	}

	harness.dynamic = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		traefikV1Alpha1: "IngressRouteList",
		certManagerV1:   "CertificateList",
	}, crdObjects...)
	harness.dynamic.PrependWatchReactor("*", func(action k8stesting.Action) (bool, watch.Interface, error) {
		watcher, err := harness.dynamic.Tracker().Watch(action.GetResource(), action.GetNamespace())
		if err != nil {
			return false, nil, err
		}
		harness.watches <- action.GetResource().Resource
		return true, watcher, nil
	})
	harness.client.PrependReactor("list", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		harness.mu.Lock()
		defer harness.mu.Unlock()
		harness.secretListing = append(harness.secretListing, action.(k8stesting.ListAction).GetListRestrictions().Labels.String())
		return false, nil, nil
	})

	src := &Source{apiServer: testAPIServer, clusterName: testClusterName, clientset: harness.client, dynamic: harness.dynamic}
	extras := make(map[string]source.MappingExtras, len(types))
	for _, name := range types {
		extras[name] = nil
	}

	ctx, cancel := context.WithCancel(t.Context())
	harness.cancel = cancel
	go func() { harness.done <- src.StartEventStream(ctx, extras, harness.results) }()
	t.Cleanup(harness.shutdown)
	return harness
}

// nilLogger returns the logger carried by the test context.
func nilLogger(t *testing.T) logger.Logger {
	t.Helper()
	return logger.FromContext(t.Context())
}

// waitWatches blocks until count watches have been established.
func (h *streamHarness) waitWatches(count int) {
	h.t.Helper()
	for range count {
		select {
		case <-h.watches:
		case <-time.After(eventTimeout):
			h.t.Fatal("timed out waiting for the informers to start watching")
		}
	}
}

// next returns the next emitted data.
func (h *streamHarness) next() source.Data {
	h.t.Helper()
	select {
	case data := <-h.results:
		return data
	case <-time.After(eventTimeout):
		h.t.Fatal("timed out waiting for data")
		return source.Data{}
	}
}

// nextN returns the next count emitted data items.
func (h *streamHarness) nextN(count int) []source.Data {
	h.t.Helper()
	items := make([]source.Data, 0, count)
	for range count {
		items = append(items, h.next())
	}
	return items
}

// shutdown cancels the stream and checks that it returns nil.
func (h *streamHarness) shutdown() {
	h.stop.Do(func() {
		h.cancel()
		select {
		case err := <-h.done:
			assert.NoError(h.t, err)
		case <-time.After(eventTimeout):
			h.t.Error("timed out waiting for the stream to stop")
		}
	})
}

func (h *streamHarness) create(gvr schema.GroupVersionResource, obj runtime.Object, namespace string) {
	h.t.Helper()
	require.NoError(h.t, h.client.Tracker().Create(gvr, obj, namespace))
}

func (h *streamHarness) update(gvr schema.GroupVersionResource, obj runtime.Object, namespace string) {
	h.t.Helper()
	require.NoError(h.t, h.client.Tracker().Update(gvr, obj, namespace))
}

func (h *streamHarness) remove(gvr schema.GroupVersionResource, namespace, name string) {
	h.t.Helper()
	require.NoError(h.t, h.client.Tracker().Delete(gvr, namespace, name))
}

func helmSecret(t *testing.T, namespace, name string, revision int, status string) *corev1.Secret {
	t.Helper()
	release := testRelease(namespace, name, revision)
	return newHelmSecret(namespace, name, revision, status, helmPayload(t, release, true))
}

func findEventKind(t *testing.T, name string) eventKind {
	t.Helper()
	for _, kind := range eventKinds {
		if kind.name == name {
			return kind
		}
	}
	t.Fatalf("event kind %q not found", name)
	return eventKind{}
}

// serving configures a fake discovery to serve lists.
func serving(lists ...*metav1.APIResourceList) func(*fakediscovery.FakeDiscovery) {
	return func(discovery *fakediscovery.FakeDiscovery) { discovery.Resources = lists }
}

// versioned returns obj with the given resource version.
func versioned[T interface {
	runtime.Object
	metav1.Object
}](obj T, version string) T {
	obj.SetResourceVersion(version)
	return obj
}
