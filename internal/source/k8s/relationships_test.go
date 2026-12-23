// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestIngressRouteServicePairs(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		spec map[string]any
		want []map[string]any
	}{
		"no spec": {},
		"service kinds": {
			spec: routeServices([]any{
				svcRef("a", "", ""), svcRef("b", "", "Service"), svcRef("c", "", "TraefikService"), svcRef("d", "", "Other"),
			}),
			want: []map[string]any{ingressPair("team-a", "web", "team-a", "a"), ingressPair("team-a", "web", "team-a", "b")},
		},
		"namespace defaulting": {
			spec: routeServices([]any{svcRef("a", "team-b", ""), svcRef("b", "", "")}),
			want: []map[string]any{ingressPair("team-a", "web", "team-b", "a"), ingressPair("team-a", "web", "team-a", "b")},
		},
		"deduplication across routes and entries": {
			spec: routeServices(
				[]any{svcRef("a", "", ""), svcRef("a", "team-a", "Service"), svcRef("b", "", "")},
				[]any{svcRef("a", "", ""), svcRef("a", "team-b", "")},
			),
			want: []map[string]any{
				ingressPair("team-a", "web", "team-a", "a"),
				ingressPair("team-a", "web", "team-a", "b"),
				ingressPair("team-a", "web", "team-b", "a"),
			},
		},
		"missing and odd fields": {
			spec: map[string]any{"routes": []any{
				"not a map",
				map[string]any{"services": "not a list"},
				map[string]any{"services": []any{map[string]any{"namespace": "team-b"}, 3, map[string]any{"name": 4}, svcRef("ok", "", "")}},
				map[string]any{},
			}},
			want: []map[string]any{ingressPair("team-a", "web", "team-a", "ok")},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			route := newIngressRouteObject("team-a", "web", nil, test.spec)
			assert.Equal(t, test.want, pairValues(ingressRouteServicePairs(route.Object, testAPIServer)))
		})
	}
}

func TestWorkloadReleasePairs(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		annotations map[string]string
		want        []map[string]any
	}{
		"both annotations": {
			annotations: helmAnnotations("shop", "team-c"),
			want:        []map[string]any{releasePair("Deployment", "team-a", "web", "team-c", "shop")},
		},
		"only the release name": {annotations: map[string]string{helmReleaseNameAnnotation: "shop"}},
		"only the namespace":    {annotations: map[string]string{helmReleaseNamespaceAnnotation: "team-c"}},
		"empty values":          {annotations: helmAnnotations("", "")},
		"no annotations":        {},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meta := metav1.ObjectMeta{Namespace: "team-a", Name: "web", Annotations: test.annotations}
			assert.Equal(t, test.want, pairValues(workloadReleasePairs("Deployment", &meta, testAPIServer)))
		})
	}
}

func TestRelationshipPairsIgnoreUnexpectedObjects(t *testing.T) {
	t.Parallel()

	for _, binding := range relationshipBindings {
		assert.Empty(t, binding.pairs("not an object", testAPIServer), binding.sourceType)
		assert.Empty(t, binding.pairs((*appsv1.Deployment)(nil), testAPIServer), binding.sourceType)
		assert.Empty(t, binding.pairs((*unstructured.Unstructured)(nil), testAPIServer), binding.sourceType)
	}
}

func TestRelationshipTypesAreKnownAndStreamable(t *testing.T) {
	t.Parallel()

	for _, name := range []string{ingressRouteServiceRelationshipType, workloadHelmReleaseRelationshipType} {
		assert.True(t, isStreamable(name), name)
		assert.True(t, isKnownType(name), name)
	}
	assert.False(t, isStreamable("unknownRelationship"))

	last := knownTypes[len(knownTypes)-4 : len(knownTypes)-1]
	assert.Equal(t, ingressRouteServiceRelationshipType, last[0].name)
	assert.Equal(t, workloadHelmReleaseRelationshipType, last[1].name)
	assert.Equal(t, serviceWorkloadRelationshipType, last[2].name)
	assert.Equal(t, podType, knownTypes[len(knownTypes)-5].name)
}

func TestSyncIngressRouteServiceRelationships(t *testing.T) {
	setupFixedTime(t)

	routeA := newIngressRouteObject("team-a", "web", nil, routeServices(
		[]any{svcRef("api", "team-b", ""), svcRef("ui", "", "Service"), svcRef("lb", "", "TraefikService")},
		[]any{svcRef("ui", "", "")},
	))
	routeB := newIngressRouteObject("team-b", "admin", nil, routeServices([]any{svcRef("ghost", "", "")}))
	noServices := newIngressRouteObject("team-b", "empty", nil, nil)

	s := newCRDSource(t, allServed(), routeA, routeB, noServices)
	items, err := syncOne(t, (*Source).syncIngressRouteServiceRelationships, s)
	require.NoError(t, err)

	got := make([]map[string]any, 0, len(items))
	for _, item := range items {
		assert.Equal(t, ingressRouteServiceRelationshipType, item.Type)
		assert.Equal(t, source.DataOperationUpsert, item.Operation)
		assert.Equal(t, testFixedTime, item.Time)
		got = append(got, item.Values)
	}
	assert.ElementsMatch(t, []map[string]any{
		ingressPair("team-a", "web", "team-b", "api"),
		ingressPair("team-a", "web", "team-a", "ui"),
		ingressPair("team-b", "admin", "team-b", "ghost"),
	}, got)
}

func TestSyncIngressRouteServiceRelationshipsNotInstalled(t *testing.T) {
	setupFixedTime(t)

	s := newCRDSource(t, nil)
	items, err := syncOne(t, (*Source).syncIngressRouteServiceRelationships, s)
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestSyncIngressRouteServiceRelationshipsErrors(t *testing.T) {
	t.Parallel()

	t.Run("list error", func(t *testing.T) {
		t.Parallel()
		s := newCRDSource(t, allServed())
		fakeDyn, ok := s.dynamic.(*dynamicfake.FakeDynamicClient)
		require.True(t, ok)
		fakeDyn.PrependReactor("list", ingressRoutesRes, func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("forbidden")
		})
		_, err := syncOne(t, (*Source).syncIngressRouteServiceRelationships, s)
		require.ErrorIs(t, err, ErrRetrievingAssets)
	})

	t.Run("canceled while sending", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		s := newCRDSource(t, allServed(), newIngressRouteObject("team-a", "web", nil, routeServices([]any{svcRef("api", "", "")})))

		done := make(chan error, 1)
		go func() { done <- s.syncIngressRouteServiceRelationships(ctx, make(chan source.Data)) }()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestSyncWorkloadHelmReleaseRelationships(t *testing.T) {
	setupFixedTime(t)

	pod := testPodSpec(nil, nil)
	dep := newDeployment("team-a", "web", nil, nil, pod)
	dep.Annotations = helmAnnotations("shop", "team-c")
	partial := newDeployment("team-a", "partial", nil, nil, pod)
	partial.Annotations = map[string]string{helmReleaseNameAnnotation: "shop"}
	plain := newDeployment("team-a", "plain", nil, nil, pod)
	sts := newStatefulSet("team-a", "db", nil, nil, pod)
	sts.Annotations = helmAnnotations("data", "team-d")
	ds := newDaemonSet("team-b", "agent", nil, pod)
	ds.Annotations = helmAnnotations("shop", "team-c")

	s := newFakeSource(t, dep, partial, plain, sts, ds)
	items, err := syncOne(t, (*Source).syncWorkloadHelmReleaseRelationships, s)
	require.NoError(t, err)

	got := make([]map[string]any, 0, len(items))
	for _, item := range items {
		assert.Equal(t, workloadHelmReleaseRelationshipType, item.Type)
		assert.Equal(t, source.DataOperationUpsert, item.Operation)
		assert.Equal(t, testFixedTime, item.Time)
		got = append(got, item.Values)
	}
	assert.ElementsMatch(t, []map[string]any{
		releasePair("Deployment", "team-a", "web", "team-c", "shop"),
		releasePair("StatefulSet", "team-a", "db", "team-d", "data"),
		releasePair("DaemonSet", "team-b", "agent", "team-c", "shop"),
	}, got)
}

func TestSyncWorkloadHelmReleaseRelationshipsErrors(t *testing.T) {
	setupFixedTime(t)

	t.Run("one kind failing does not stop the others", func(t *testing.T) {
		dep := newDeployment("team-a", "web", nil, nil, testPodSpec(nil, nil))
		dep.Annotations = helmAnnotations("shop", "team-c")
		s := newFakeSource(t, dep)
		fakeClient, ok := s.clientset.(*fake.Clientset)
		require.True(t, ok)
		fakeClient.PrependReactor("list", "statefulsets", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("forbidden")
		})

		items, err := syncOne(t, (*Source).syncWorkloadHelmReleaseRelationships, s)
		require.ErrorIs(t, err, ErrRetrievingAssets)
		require.Len(t, items, 1)
		assert.Equal(t, "web", items[0].Values[keyName])
	})

	t.Run("canceled while sending", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		dep := newDeployment("team-a", "web", nil, nil, testPodSpec(nil, nil))
		dep.Annotations = helmAnnotations("shop", "team-c")
		s := newFakeSource(t, dep)

		done := make(chan error, 1)
		go func() { done <- s.syncWorkloadHelmReleaseRelationships(ctx, make(chan source.Data)) }()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestStartSyncProcessRelationships(t *testing.T) {
	setupFixedTime(t)

	route := newIngressRouteObject("team-a", "web", nil, routeServices([]any{svcRef("api", "", "")}))
	dep := newDeployment("team-a", "web", nil, nil, testPodSpec(nil, nil))
	dep.Annotations = helmAnnotations("shop", "team-c")

	s := newCRDSource(t, allServed(), route)
	fakeClient, ok := s.clientset.(*fake.Clientset)
	require.True(t, ok)
	require.NoError(t, fakeClient.Tracker().Add(dep))
	results := make(chan source.Data, 10)

	types := map[string]source.MappingExtras{workloadHelmReleaseRelationshipType: {}, ingressRouteServiceRelationshipType: {}, namespaceType: {}}
	require.NoError(t, s.StartSyncProcess(t.Context(), types, results))
	close(results)

	got := make([]string, 0, 2)
	for _, item := range collectData(results) {
		got = append(got, item.Type)
	}
	assert.Equal(t, []string{ingressRouteServiceRelationshipType, workloadHelmReleaseRelationshipType}, got)
}
