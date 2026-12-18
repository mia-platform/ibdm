// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mia-platform/ibdm/internal/source"
)

func syncOnePod(t *testing.T, pod *corev1.Pod) map[string]any {
	t.Helper()
	items, err := syncOne(t, (*Source).syncPods, newFakeSource(t, pod))
	require.NoError(t, err)
	require.Len(t, items, 1)
	return items[0].Values
}

func TestSyncPodsEnvelope(t *testing.T) {
	setupFixedTime(t)

	s := newFakeSource(t, newPod("team-a", "web-0"), newPod("team-b", "web-0"))
	items, err := syncOne(t, (*Source).syncPods, s)
	require.NoError(t, err)
	require.Len(t, items, 2)
	for _, item := range items {
		assert.Equal(t, podType, item.Type)
		assert.Equal(t, source.DataOperationUpsert, item.Operation)
		assert.Equal(t, testFixedTime, item.Time)
		assert.Equal(t, testAPIServer, item.Values["apiServer"])
	}
}

func TestSyncPodsSkipsSucceeded(t *testing.T) {
	setupFixedTime(t)

	s := newFakeSource(t,
		newPod("n", "done", withPhase(corev1.PodSucceeded)),
		newPod("n", "failed", withPhase(corev1.PodFailed)),
		newPod("n", "pending", withPhase(corev1.PodPending)),
		newPod("n", "running", withPhase(corev1.PodRunning)),
		newPod("n", "unknown", withPhase(corev1.PodUnknown)),
		newPod("n", "nophase"),
	)
	items, err := syncOne(t, (*Source).syncPods, s)
	require.NoError(t, err)

	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Values["name"].(string)) //nolint:forcetypeassert // always a string
	}
	assert.ElementsMatch(t, []string{"failed", "pending", "running", "unknown", "nophase"}, names)
}

func TestSyncPodsValuesThroughFakeClientset(t *testing.T) {
	setupFixedTime(t)

	values := syncOnePod(t, newPod("team-a", "web", ownedBy("DaemonSet", "agent", nil)))
	assert.Equal(t, map[string]any{"kind": "DaemonSet", "name": "agent"}, values["owner"])
}

func TestSyncPodsEmpty(t *testing.T) {
	t.Parallel()

	items, err := syncOne(t, (*Source).syncPods, newFakeSource(t))
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestSyncPodsPagination(t *testing.T) {
	setupFixedTime(t)

	var limits []string
	s := newHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/pods", r.URL.Path)
		limits = append(limits, r.URL.Query().Get("limit"))
		if r.URL.Query().Get("continue") == "" {
			writeJSON(t, w, corev1.PodList{
				ListMeta: metav1.ListMeta{Continue: "page-2"},
				Items:    []corev1.Pod{*newPod("team-a", "one")},
			})
			return
		}
		assert.Equal(t, "page-2", r.URL.Query().Get("continue"))
		writeJSON(t, w, corev1.PodList{Items: []corev1.Pod{*newPod("team-b", "two"), *newPod("team-b", "done", withPhase(corev1.PodSucceeded))}})
	}))

	items, err := syncOne(t, (*Source).syncPods, s)
	require.NoError(t, err)
	assert.Len(t, items, 2)
	assert.Equal(t, []string{"500", "500"}, limits)
}

func TestSyncPodsListError(t *testing.T) {
	t.Parallel()

	s := newHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	require.ErrorIs(t, s.syncPods(t.Context(), make(chan source.Data, 1)), ErrRetrievingAssets)
}

func TestSyncPodsContextCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	s := newFakeSource(t, newPod("team-a", "web"))
	require.ErrorIs(t, s.syncPods(ctx, make(chan source.Data)), context.Canceled)
}

func TestSyncPodsCanceledWhileSending(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	s := newFakeSource(t, newPod("team-a", "web"))

	done := make(chan error, 1)
	go func() { done <- s.syncPods(ctx, make(chan source.Data)) }()
	cancel()

	require.ErrorIs(t, <-done, context.Canceled)
}

func TestStartSyncProcessPodDispatchOrder(t *testing.T) {
	setupFixedTime(t)

	s := newFakeSource(t,
		newNamespace("team-a", nil),
		newService("team-a", "web", nil, corev1.ServiceSpec{}),
		newPod("team-a", "web-0", ownedBy("StatefulSet", "web", boolPtr(true))),
	)
	results := make(chan source.Data, 10)

	types := map[string]source.MappingExtras{podOwnerRelationshipType: {}, podType: {}, serviceType: {}, namespaceType: {}, "unknown": {}}
	require.NoError(t, s.StartSyncProcess(t.Context(), types, results))
	close(results)

	items := collectData(results)
	gotTypes := make([]string, 0, len(items))
	for _, item := range items {
		gotTypes = append(gotTypes, item.Type)
	}
	assert.Equal(t, []string{namespaceType, serviceType, podType, podOwnerRelationshipType}, gotTypes)
}

func TestStartSyncProcessPodErrorIsolation(t *testing.T) {
	setupFixedTime(t)

	// pods are forbidden, namespaces are still served.
	s := newHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/namespaces" {
			writeJSON(t, w, corev1.NamespaceList{Items: []corev1.Namespace{*newNamespace("team-a", nil)}})
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	results := make(chan source.Data, 10)

	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{namespaceType: {}, podType: {}}, results)
	require.ErrorIs(t, err, ErrK8sSource)
	require.ErrorIs(t, err, ErrRetrievingAssets)
	close(results)

	items := collectData(results)
	require.Len(t, items, 1)
	assert.Equal(t, namespaceType, items[0].Type)
}

func TestPodTypesAreKnownAndStreamable(t *testing.T) {
	t.Parallel()

	for _, name := range []string{podType, podOwnerRelationshipType} {
		assert.True(t, isKnownType(name), name)
		assert.True(t, isStreamable(name), name)
	}
	assert.Equal(t, networkPolicyType, knownTypes[9].name)
	assert.Equal(t, podType, knownTypes[10].name)
	assert.Equal(t, podOwnerRelationshipType, knownTypes[len(knownTypes)-1].name)
}
