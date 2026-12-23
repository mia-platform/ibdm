// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

// newTestReconciler returns the service/workload reconciler over empty caches
// and a results channel of the given capacity.
func newTestReconciler(t *testing.T, ctx context.Context, capacity int) (*pairReconciler, map[string]cache.Indexer, chan source.Data) {
	t.Helper()
	setupFixedTime(t)

	results := make(chan source.Data, capacity)
	stream := &eventStream{ctx: ctx, log: logger.FromContext(ctx), apiServer: testAPIServer, results: results}
	reconciler := newServiceWorkloadReconciler(stream)
	for _, src := range serviceWorkloadSources {
		reconciler.indexers[src.kind] = cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	}
	return reconciler, reconciler.indexers, results
}

func addAll(t *testing.T, indexer cache.Indexer, objects ...any) {
	t.Helper()
	for _, obj := range objects {
		require.NoError(t, indexer.Add(obj))
	}
}

func TestPairReconcilerWaitsForEveryInformer(t *testing.T) {
	web := lbl("app", "web")
	reconciler, indexers, results := newTestReconciler(t, t.Context(), 10)
	addAll(t, indexers[serviceType], selecting("team-a", "web", web))
	addAll(t, indexers[deploymentType], labelledDeployment("team-a", "web", web))

	services := reconciler.handlerFor(serviceType)
	deployments := reconciler.handlerFor(deploymentType)

	// events before the initial emission are ignored, even when the other informers synced.
	deployments.OnAdd(labelledDeployment("team-a", "web", web), false)
	services.OnDelete(selecting("team-a", "web", web))

	reconciler.informerSynced(serviceType)
	reconciler.informerSynced(deploymentType)
	reconciler.informerSynced(deploymentType)
	reconciler.informerSynced(statefulSetType)
	assert.Empty(t, results)

	reconciler.informerSynced(daemonSetType)
	require.Len(t, results, 1)
	assert.Equal(t, swData(source.DataOperationUpsert, "team-a", "web", "Deployment", "web"), <-results)

	// once ready, a repeated sync notification emits nothing and the initial list adds are ignored.
	reconciler.informerSynced(daemonSetType)
	deployments.OnAdd(labelledDeployment("team-a", "web", web), true)
	assert.Empty(t, results)

	// a live add is reconciled against the caches.
	addAll(t, indexers[statefulSetType], labelledStatefulSet("team-a", "db", web))
	reconciler.handlerFor(statefulSetType).OnAdd(labelledStatefulSet("team-a", "db", web), false)
	require.Len(t, results, 1)
	assert.Equal(t, swData(source.DataOperationUpsert, "team-a", "web", "StatefulSet", "db"), <-results)

	// the same state again: identical sets emit nothing.
	reconciler.handlerFor(statefulSetType).OnAdd(labelledStatefulSet("team-a", "db", web), false)
	assert.Empty(t, results)
}

func TestPairReconcilerHandlers(t *testing.T) {
	web := lbl("app", "web")
	reconciler, indexers, results := newTestReconciler(t, t.Context(), 10)
	svc := selecting("team-a", "web", web)
	dep := labelledDeployment("team-a", "web", web)
	addAll(t, indexers[serviceType], svc)
	addAll(t, indexers[deploymentType], dep)
	for _, src := range serviceWorkloadSources {
		reconciler.informerSynced(src.kind)
	}
	require.Len(t, results, 1)
	<-results

	assert.Nil(t, reconciler.handlerFor("unknown"))
	assert.Empty(t, (&eventStream{}).newReconcilers(map[string]struct{}{namespaceType: {}}))
	handler := reconciler.handlerFor(deploymentType)

	// unexpected objects, same resource version and unchanged labels are skipped.
	handler.OnAdd("unexpected", false)
	handler.OnUpdate(versioned(dep.DeepCopy(), "1"), versioned(labelledDeployment("team-a", "web", nil), "1"))
	handler.OnUpdate(versioned(dep.DeepCopy(), "1"), versioned(dep.DeepCopy(), "2"))
	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "x", Obj: "unexpected"})
	assert.Empty(t, results)

	// a tombstone deletes the pairs of the last known object.
	require.NoError(t, indexers[deploymentType].Delete(dep))
	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/web", Obj: dep})
	require.Len(t, results, 1)
	assert.Equal(t, swData(source.DataOperationDelete, "team-a", "web", "Deployment", "web"), <-results)

	// the pair is gone from the state: deleting again emits nothing.
	handler.OnDelete(dep)
	assert.Empty(t, results)
}

func TestPairReconcilerConcurrentHandlers(t *testing.T) {
	web := lbl("app", "web")
	reconciler, indexers, results := newTestReconciler(t, t.Context(), 1000)
	addAll(t, indexers[serviceType], selecting("team-a", "web", web))
	for _, src := range serviceWorkloadSources {
		reconciler.informerSynced(src.kind)
	}

	var wg sync.WaitGroup
	for _, dataType := range []string{deploymentType, statefulSetType, daemonSetType} {
		wg.Go(func() {
			handler := reconciler.handlerFor(dataType)
			for range 20 {
				handler.OnAdd(labelledDeployment("team-a", "x", web), false)
				handler.OnUpdate(versioned(labelledDeployment("team-a", "x", web), "1"), versioned(labelledDeployment("team-a", "x", nil), "2"))
			}
		})
	}
	wg.Wait()
	assert.Empty(t, results)
}

func TestPairReconcilerStopsWhileSending(t *testing.T) {
	web := lbl("app", "web")
	ctx, cancel := context.WithCancel(t.Context())
	reconciler, indexers, results := newTestReconciler(t, ctx, 0)
	addAll(t, indexers[serviceType], selecting("team-a", "web", web))
	addAll(t, indexers[deploymentType], labelledDeployment("team-a", "web", web))
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, src := range serviceWorkloadSources {
			reconciler.informerSynced(src.kind)
		}
	}()
	<-done
	assert.Empty(t, results)
}

func TestBindReconcilers(t *testing.T) {
	setupFixedTime(t)
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, results: make(chan source.Data, 1)}

	client := fake.NewClientset()
	factory := informers.NewSharedInformerFactory(client, informerResync)
	informer := factory.Core().V1().Namespaces().Informer()
	assert.Nil(t, stream.bindReconcilers(namespaceType, informer), "no reconciler")

	stream.reconcilers = []*pairReconciler{newServiceWorkloadReconciler(stream)}
	assert.Nil(t, stream.bindReconcilers(namespaceType, informer), "kind not depended on")
	assert.NotNil(t, stream.bindReconcilers(serviceType, factory.Core().V1().Services().Informer()))
	assert.Contains(t, stream.reconcilers[0].indexers, serviceType)

	handlers := stream.sourceHandlers(findEventKind(t, deploymentType), map[string]struct{}{swType: {}})
	assert.Len(t, handlers, 1, "the relationship type alone still needs the workload informers")
	assert.Empty(t, stream.sourceHandlers(findEventKind(t, namespaceType), map[string]struct{}{swType: {}}))
}
