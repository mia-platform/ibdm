// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/cache"

	"github.com/mia-platform/ibdm/internal/source"
)

// relationStream starts the event stream for types with a fake discovery serving the CRDs.
func relationStream(t *testing.T, types []string, crdObjects []runtime.Object) *streamHarness {
	t.Helper()
	return startStreamWithCRDs(t, types, serving(allServed()...), crdObjects)
}

// routes returns the dynamic client of the IngressRoutes of namespace team-a.
func (h *streamHarness) routes() dynamic.ResourceInterface {
	return h.dynamic.Resource(traefikV1Alpha1).Namespace("team-a")
}

func TestStartEventStreamIngressRouteRelationships(t *testing.T) {
	const relType = ingressRouteServiceRelationshipType
	route := newIngressRouteObject("team-a", "web", nil, routeServices(
		[]any{svcRef("api", "team-b", ""), svcRef("ui", "", "Service"), svcRef("lb", "", "TraefikService")},
		[]any{svcRef("ui", "", "")},
	))

	t.Run("snapshot without the item type", func(t *testing.T) {
		harness := relationStream(t, []string{relType}, []runtime.Object{route})

		assert.ElementsMatch(t, []source.Data{
			relationData(relType, source.DataOperationUpsert, ingressPair("team-a", "web", "team-b", "api")),
			relationData(relType, source.DataOperationUpsert, ingressPair("team-a", "web", "team-a", "ui")),
		}, harness.nextN(2))
		harness.waitWatches(1)
		assert.Empty(t, harness.results, "the ingressroute item type was not requested")
	})

	t.Run("update adds and removes services", func(t *testing.T) {
		harness := relationStream(t, []string{relType}, []runtime.Object{route})
		harness.nextN(2)
		harness.waitWatches(1)

		updated := newIngressRouteObject("team-a", "web", nil, routeServices(
			[]any{svcRef("ui", "", ""), svcRef("cache", "", "")},
		))
		_, err := harness.routes().Update(t.Context(), updated, metav1.UpdateOptions{})
		require.NoError(t, err)

		assert.Equal(t, []source.Data{
			relationData(relType, source.DataOperationUpsert, ingressPair("team-a", "web", "team-a", "cache")),
			relationData(relType, source.DataOperationDelete, ingressPair("team-a", "web", "team-b", "api")),
		}, harness.nextN(2))
	})

	t.Run("unchanged pairs emit nothing", func(t *testing.T) {
		harness := relationStream(t, []string{relType}, []runtime.Object{route})
		harness.nextN(2)
		harness.waitWatches(1)

		// same pairs: a new match, a duplicated entry, a TraefikService and an annotation.
		same := newIngressRouteObject("team-a", "web", map[string]any{"v": "2"}, routeServices(
			[]any{svcRef("ui", "", ""), svcRef("api", "team-b", "Service"), svcRef("other", "", "TraefikService")},
			[]any{svcRef("ui", "", "")},
		))
		setAnnotation(same, "note")
		_, err := harness.routes().Update(t.Context(), same, metav1.UpdateOptions{})
		require.NoError(t, err)

		// the next item is the real change: nothing was emitted for the previous update.
		changed := newIngressRouteObject("team-a", "web", nil, routeServices([]any{svcRef("ui", "", "")}))
		_, err = harness.routes().Update(t.Context(), changed, metav1.UpdateOptions{})
		require.NoError(t, err)
		assert.Equal(t, []source.Data{
			relationData(relType, source.DataOperationDelete, ingressPair("team-a", "web", "team-b", "api")),
		}, harness.nextN(1))
		assert.Empty(t, harness.results)
	})

	t.Run("create and delete of the route", func(t *testing.T) {
		harness := relationStream(t, []string{relType}, nil)
		harness.waitWatches(1)

		_, err := harness.routes().Create(t.Context(), route, metav1.CreateOptions{})
		require.NoError(t, err)
		assert.ElementsMatch(t, []source.Data{
			relationData(relType, source.DataOperationUpsert, ingressPair("team-a", "web", "team-b", "api")),
			relationData(relType, source.DataOperationUpsert, ingressPair("team-a", "web", "team-a", "ui")),
		}, harness.nextN(2))

		require.NoError(t, harness.routes().Delete(t.Context(), "web", metav1.DeleteOptions{}))
		assert.ElementsMatch(t, []source.Data{
			relationData(relType, source.DataOperationDelete, ingressPair("team-a", "web", "team-b", "api")),
			relationData(relType, source.DataOperationDelete, ingressPair("team-a", "web", "team-a", "ui")),
		}, harness.nextN(2))
	})

	t.Run("item and relationship types share one informer", func(t *testing.T) {
		harness := relationStream(t, []string{ingressRouteType, relType}, []runtime.Object{route})

		var items, relations int
		for _, data := range harness.nextN(3) {
			switch data.Type {
			case ingressRouteType:
				items++
			case relType:
				relations++
			}
		}
		assert.Equal(t, 1, items)
		assert.Equal(t, 2, relations)
		harness.waitWatches(1)

		var lists, watches int
		for _, action := range harness.dynamic.Actions() {
			switch action.GetVerb() {
			case "list":
				lists++
			case "watch":
				watches++
			}
		}
		assert.Equal(t, 1, lists)
		assert.Equal(t, 1, watches)
	})

	t.Run("CRD not installed", func(t *testing.T) {
		s := newCRDSource(t, nil)
		results := make(chan source.Data, 1)
		require.NoError(t, s.StartEventStream(t.Context(), map[string]source.MappingExtras{relType: nil}, results))
		assert.Empty(t, results)
	})
}

func TestStartEventStreamWorkloadRelationships(t *testing.T) {
	const relType = workloadHelmReleaseRelationshipType
	pod := testPodSpec(nil, nil)

	annotated := func(obj metav1.Object, annotations map[string]string) {
		obj.SetAnnotations(annotations)
	}
	dep := newDeployment("team-a", "web", nil, nil, pod)
	annotated(dep, helmAnnotations("shop", "team-c"))
	sts := newStatefulSet("team-a", "db", nil, nil, pod)
	annotated(sts, helmAnnotations("data", "team-d"))
	ds := newDaemonSet("team-b", "agent", nil, pod)
	annotated(ds, helmAnnotations("shop", "team-c"))
	partial := newDeployment("team-a", "partial", nil, nil, pod)
	annotated(partial, map[string]string{helmReleaseNameAnnotation: "shop"})
	plain := newDeployment("team-a", "plain", nil, nil, pod)

	t.Run("snapshot without the item types", func(t *testing.T) {
		harness := startStream(t, []string{relType}, dep, sts, ds, partial, plain)

		assert.ElementsMatch(t, []source.Data{
			relationData(relType, source.DataOperationUpsert, releasePair("Deployment", "team-a", "web", "team-c", "shop")),
			relationData(relType, source.DataOperationUpsert, releasePair("StatefulSet", "team-a", "db", "team-d", "data")),
			relationData(relType, source.DataOperationUpsert, releasePair("DaemonSet", "team-b", "agent", "team-c", "shop")),
		}, harness.nextN(3))
		harness.waitWatches(3)
		assert.Empty(t, harness.results)
	})

	t.Run("annotation changes", func(t *testing.T) {
		harness := startStream(t, []string{relType}, versioned(dep.DeepCopy(), "1"))
		harness.nextN(1)
		harness.waitWatches(3)

		withRelease := func(annotations map[string]string, labels map[string]string, version string) *appsv1.Deployment {
			obj := newDeployment("team-a", "web", labels, nil, pod)
			obj.Annotations = annotations
			return versioned(obj, version)
		}

		// release changed: the new link is upserted and the old one deleted.
		harness.update(deploymentsGVR, withRelease(helmAnnotations("shop-v2", "team-c"), nil, "2"), "team-a")
		assert.Equal(t, []source.Data{
			relationData(relType, source.DataOperationUpsert, releasePair("Deployment", "team-a", "web", "team-c", "shop-v2")),
			relationData(relType, source.DataOperationDelete, releasePair("Deployment", "team-a", "web", "team-c", "shop")),
		}, harness.nextN(2))

		// unrelated change: nothing is emitted.
		harness.update(deploymentsGVR, withRelease(helmAnnotations("shop-v2", "team-c"), map[string]string{"x": "y"}, "3"), "team-a")

		// annotations removed: the link is deleted.
		harness.update(deploymentsGVR, withRelease(nil, nil, "4"), "team-a")
		assert.Equal(t, []source.Data{
			relationData(relType, source.DataOperationDelete, releasePair("Deployment", "team-a", "web", "team-c", "shop-v2")),
		}, harness.nextN(1))

		// annotations added again: the link is upserted.
		harness.update(deploymentsGVR, withRelease(helmAnnotations("shop", "team-c"), nil, "5"), "team-a")
		assert.Equal(t, []source.Data{
			relationData(relType, source.DataOperationUpsert, releasePair("Deployment", "team-a", "web", "team-c", "shop")),
		}, harness.nextN(1))
		assert.Empty(t, harness.results)
	})

	t.Run("delete of the workloads", func(t *testing.T) {
		harness := startStream(t, []string{relType}, dep, sts, ds)
		harness.nextN(3)
		harness.waitWatches(3)

		harness.remove(deploymentsGVR, "team-a", "web")
		harness.remove(statefulSetsGVR, "team-a", "db")
		harness.remove(daemonSetsGVR, "team-b", "agent")

		got := harness.nextN(3)
		for _, data := range got {
			assert.Equal(t, source.DataOperationDelete, data.Operation)
		}
		assert.ElementsMatch(t, []map[string]any{
			releasePair("Deployment", "team-a", "web", "team-c", "shop"),
			releasePair("StatefulSet", "team-a", "db", "team-d", "data"),
			releasePair("DaemonSet", "team-b", "agent", "team-c", "shop"),
		}, []map[string]any{got[0].Values, got[1].Values, got[2].Values})
	})

	t.Run("item and relationship types share one informer", func(t *testing.T) {
		// The relationship type also covers statefulsets and daemonsets, so every
		// informer must be watching before the deployments actions are counted.
		const informers = 3 // deployments, statefulsets, daemonsets
		harness := startStream(t, []string{deploymentType, relType}, dep)

		types := map[string]int{}
		for _, data := range harness.nextN(2) {
			types[data.Type]++
		}
		assert.Equal(t, map[string]int{deploymentType: 1, relType: 1}, types)
		harness.waitWatches(informers)

		var lists, watches int
		for _, action := range harness.client.Actions() {
			if action.GetResource().Resource != "deployments" {
				continue
			}
			switch action.GetVerb() {
			case "list":
				lists++
			case "watch":
				watches++
			}
		}
		assert.Equal(t, 1, lists)
		assert.Equal(t, 1, watches)
	})
}

func TestRelationHandlersTombstoneAndUnexpectedObjects(t *testing.T) {
	setupFixedTime(t)
	results := make(chan source.Data, 10)
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, results: results}
	handler := stream.relationHandlers(relationshipBindings[1])

	dep := newDeployment("team-a", "web", nil, nil, testPodSpec(nil, nil))
	dep.Annotations = helmAnnotations("shop", "team-c")

	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/web", Obj: dep})
	require.Len(t, results, 1)
	assert.Equal(t, relationData(workloadHelmReleaseRelationshipType, source.DataOperationDelete, releasePair("Deployment", "team-a", "web", "team-c", "shop")), <-results)

	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "x", Obj: "unexpected"})
	handler.OnAdd("unexpected", false)
	handler.OnUpdate("unexpected", "unexpected")
	assert.Empty(t, results)

	// same non empty resource version: skipped without comparing.
	handler.OnUpdate(versioned(dep.DeepCopy(), "1"), versioned(newDeployment("team-a", "web", nil, nil, testPodSpec(nil, nil)), "1"))
	assert.Empty(t, results)
}

func TestRegisterSetsUpEveryHandler(t *testing.T) {
	setupFixedTime(t)
	results := make(chan source.Data, 10)
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, results: results}

	kind := findEventKind(t, deploymentType)
	handlers := stream.sourceHandlers(kind, map[string]struct{}{deploymentType: {}, workloadHelmReleaseRelationshipType: {}, ingressRouteServiceRelationshipType: {}})
	assert.Len(t, handlers, 2)
	assert.Empty(t, stream.sourceHandlers(kind, map[string]struct{}{namespaceType: {}}))
	assert.Len(t, stream.sourceHandlers(kind, map[string]struct{}{workloadHelmReleaseRelationshipType: {}}), 1)
}
