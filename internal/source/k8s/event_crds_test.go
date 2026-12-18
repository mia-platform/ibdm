// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"

	"github.com/mia-platform/ibdm/internal/source"
)

// crdCase describes how to build the objects of a CRD-backed type in tests.
type crdCase struct {
	kind  crdKind
	gvr   schema.GroupVersionResource
	build func(variant, annotation string) *unstructured.Unstructured
}

func crdCases() map[string]crdCase {
	return map[string]crdCase{
		"ingressroute": {
			kind: ingressRouteKind,
			gvr:  traefikV1Alpha1,
			build: func(variant, annotation string) *unstructured.Unstructured {
				obj := newIngressRouteObject("team-a", "web", map[string]any{"v": variant}, map[string]any{"entryPoints": []any{"web"}})
				setAnnotation(obj, annotation)
				return obj
			},
		},
		"certificate": {
			kind: certificateKind,
			gvr:  certManagerV1,
			build: func(variant, annotation string) *unstructured.Unstructured {
				obj := newCertificateObject("team-a", map[string]any{"dnsNames": []any{variant + ".example.com"}}, nil)
				setAnnotation(obj, annotation)
				return obj
			},
		},
	}
}

func setAnnotation(obj *unstructured.Unstructured, annotation string) {
	if annotation != "" {
		obj.SetAnnotations(map[string]string{"note": annotation})
	}
}

func TestStartEventStreamCRDSnapshot(t *testing.T) {
	route := newIngressRouteObject("team-a", "web", nil, nil)
	cert := newCertificateObject("team-a", nil, nil)
	harness := startStreamWithCRDs(t, []string{ingressRouteType, certificateType}, serving(allServed()...), []runtime.Object{route, cert})

	byType := make(map[string]source.Data)
	for _, data := range harness.nextN(2) {
		byType[data.Type] = data
	}
	require.Len(t, byType, 2)

	assert.Equal(t, source.Data{Type: ingressRouteType, Operation: source.DataOperationUpsert, Values: ingressRouteKind.objectValues(route, testAPIServer), Time: testFixedTime}, byType[ingressRouteType])
	assert.Equal(t, source.Data{Type: certificateType, Operation: source.DataOperationUpsert, Values: certificateKind.objectValues(cert, testAPIServer), Time: testFixedTime}, byType[certificateType])
	harness.waitWatches(2)
}

func TestStartEventStreamCRDLiveChanges(t *testing.T) {
	for name, test := range crdCases() {
		t.Run(name, func(t *testing.T) {
			harness := startStreamWithCRDs(t, []string{test.kind.dataType}, serving(allServed()...), nil)
			harness.waitWatches(1)
			resourceClient := harness.dynamic.Resource(test.gvr).Namespace("team-a")

			created := test.build("one", "")
			_, err := resourceClient.Create(t.Context(), created, metav1.CreateOptions{})
			require.NoError(t, err)
			wantCreated := test.kind.objectValues(created, testAPIServer)
			assert.Equal(t, source.Data{Type: test.kind.dataType, Operation: source.DataOperationUpsert, Values: wantCreated, Time: testFixedTime}, harness.next())

			// an update of a field that is not emitted produces nothing: the next item is the real change.
			_, err = resourceClient.Update(t.Context(), test.build("one", "annotated"), metav1.UpdateOptions{})
			require.NoError(t, err)
			updated := test.build("two", "annotated")
			_, err = resourceClient.Update(t.Context(), updated, metav1.UpdateOptions{})
			require.NoError(t, err)
			wantUpdated := test.kind.objectValues(updated, testAPIServer)
			data := harness.next()
			assert.Equal(t, source.DataOperationUpsert, data.Operation)
			assert.Equal(t, wantUpdated, data.Values)
			assert.NotEqual(t, wantCreated, data.Values)

			require.NoError(t, resourceClient.Delete(t.Context(), created.GetName(), metav1.DeleteOptions{}))
			data = harness.next()
			assert.Equal(t, source.DataOperationDelete, data.Operation)
			assert.Equal(t, test.kind.dataType, data.Type)
			assert.Equal(t, wantUpdated, data.Values)
			assert.Empty(t, harness.results)
		})
	}
}

func TestEventHandlersCRD(t *testing.T) {
	setupFixedTime(t)

	for name, test := range crdCases() {
		t.Run(name, func(t *testing.T) {
			results := make(chan source.Data, 10)
			stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, results: results}
			handler := stream.handlers(test.kind.eventKind())

			obj := test.build("one", "")
			handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/x", Obj: obj})
			require.Len(t, results, 1)
			data := <-results
			assert.Equal(t, source.DataOperationDelete, data.Operation)
			assert.Equal(t, test.kind.objectValues(obj, testAPIServer), data.Values)

			// unexpected objects are ignored without panicking.
			var nilObject *unstructured.Unstructured
			handler.OnAdd(&corev1.Pod{}, false)
			handler.OnAdd(nilObject, false)
			handler.OnUpdate("garbage", &corev1.Pod{})
			handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/x", Obj: "garbage"})
			handler.OnDelete(&corev1.Pod{})
			assert.Empty(t, results)
		})
	}
}

func TestStartEventStreamCRDNotInstalledIsSkipped(t *testing.T) {
	route := newIngressRouteObject("team-a", "web", nil, nil)
	cert := newCertificateObject("team-a", nil, nil)
	harness := startStreamWithCRDs(t,
		[]string{ingressRouteType, certificateType, namespaceType},
		serving(serverResources("cert-manager.io/v1", certificatesRes)),
		[]runtime.Object{route, cert},
		newNamespace("team-a", nil),
	)

	types := []string{harness.next().Type, harness.next().Type}
	assert.ElementsMatch(t, []string{namespaceType, certificateType}, types)
	harness.waitWatches(2)
	assert.Empty(t, harness.results)
}

func TestStartEventStreamCRDDiscoveryErrorIsolation(t *testing.T) {
	t.Run("one type fails", func(t *testing.T) {
		var calls atomic.Int32
		harness := startStreamWithCRDs(t, []string{ingressRouteType, certificateType},
			func(discovery *fakediscovery.FakeDiscovery) {
				discovery.Resources = allServed()
				// the ingressroute type is resolved first: only its group version lookup fails.
				discovery.PrependReactor("get", "resource", func(k8stesting.Action) (bool, runtime.Object, error) {
					if calls.Add(1) == 1 {
						return true, nil, errors.New("discovery down")
					}
					return false, nil, nil
				})
			},
			[]runtime.Object{newIngressRouteObject("team-a", "web", nil, nil), newCertificateObject("team-a", nil, nil)},
		)

		assert.Equal(t, certificateType, harness.next().Type)
		harness.waitWatches(1)
		assert.Empty(t, harness.results)
	})

	t.Run("every discovery call fails", func(t *testing.T) {
		harness := startStreamWithCRDs(t, []string{ingressRouteType, certificateType, namespaceType},
			func(discovery *fakediscovery.FakeDiscovery) {
				discovery.Resources = allServed()
				discovery.PrependReactor("get", "group", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, errors.New("discovery down")
				})
			},
			nil,
			newNamespace("team-a", nil),
		)

		assert.Equal(t, namespaceType, harness.next().Type)
		harness.waitWatches(1)
		assert.Empty(t, harness.results)
	})
}

func TestStartEventStreamCRDOnlyNotInstalledReturns(t *testing.T) {
	setupFixedTime(t)
	s := newCRDSource(t, nil)
	results := make(chan source.Data, 1)

	require.NoError(t, s.StartEventStream(t.Context(), map[string]source.MappingExtras{ingressRouteType: nil, certificateType: nil}, results))
	assert.Empty(t, results)
}

func TestStartEventStreamCRDDiscoveryCancelled(t *testing.T) {
	setupFixedTime(t)
	s := newCRDSource(t, allServed())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	results := make(chan source.Data, 1)
	require.NoError(t, s.StartEventStream(ctx, map[string]source.MappingExtras{ingressRouteType: nil}, results))
	assert.Empty(t, results)
}
