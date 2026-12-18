// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartEventStreamInitialSnapshot(t *testing.T) {
	harness := startStream(t,
		[]string{namespaceType, deploymentType, statefulSetType, daemonSetType, serviceType, helmReleaseType, clusterType, ingressRouteType, certificateType, "unknown"},
		newNamespace("team-a", map[string]string{"env": "test"}),
		newDeployment("team-a", "web", nil, int32Ptr(2), testPodSpec([]corev1.Container{testContainer("app", "img:1")}, nil)),
		newStatefulSet("team-a", "db", nil, nil, testPodSpec(nil, nil)),
		newDaemonSet("team-a", "agent", nil, testPodSpec(nil, nil)),
		newService("team-a", "web-svc", nil, corev1.ServiceSpec{}),
		helmSecret(t, "team-a", "shop", 3, "deployed"),
		helmSecret(t, "team-a", "shop", 2, "superseded"),
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "plain"}},
	)

	byType := make(map[string]source.Data)
	for _, data := range harness.nextN(7) {
		assert.Equal(t, source.DataOperationUpsert, data.Operation)
		assert.Equal(t, testFixedTime, data.Time)
		byType[data.Type] = data
	}
	require.Len(t, byType, 7)

	namespace := byType[namespaceType].Values
	assert.Equal(t, testAPIServer, namespace[keyAPIServer])
	assert.Equal(t, "team-a", namespace[keyNamespace].(map[string]any)["metadata"].(map[string]any)["name"])
	assert.Equal(t, 2, byType[deploymentType].Values["replicas"])
	assert.Equal(t, "web", byType[deploymentType].Values[keyName])
	assert.Equal(t, "db", byType[statefulSetType].Values[keyName])
	assert.Equal(t, "agent", byType[daemonSetType].Values[keyName])
	assert.Equal(t, "web-svc", byType[serviceType].Values[keyName])
	assert.Equal(t, "shop", byType[helmReleaseType].Values[keyName])
	assert.Equal(t, 3, byType[helmReleaseType].Values["revision"])

	assert.Equal(t, 0, byType[clusterType].Values["nodeCount"])
	assert.Equal(t, testClusterName, byType[clusterType].Values["clusterName"])

	harness.waitWatches(7)
	harness.mu.Lock()
	defer harness.mu.Unlock()
	assert.Equal(t, []string{helmSecretSelector}, harness.secretListing[:1])
}

func TestStartEventStreamLiveChanges(t *testing.T) {
	pod := testPodSpec([]corev1.Container{testContainer("app", "img:1")}, nil)

	versioned := func(meta metav1.ObjectMeta, version string) metav1.ObjectMeta {
		meta.ResourceVersion = version
		return meta
	}

	tests := map[string]struct {
		dataType string
		gvr      schema.GroupVersionResource
		ns       string
		build    func(version string) runtime.Object
	}{
		"namespace": {
			dataType: namespaceType, gvr: namespacesGVR,
			build: func(version string) runtime.Object {
				return &corev1.Namespace{ObjectMeta: versioned(testMeta("", "team-a", map[string]string{"v": version}), version)}
			},
		},
		"deployment": {
			dataType: deploymentType, gvr: deploymentsGVR, ns: "team-a",
			build: func(version string) runtime.Object {
				obj := newDeployment("team-a", "web", map[string]string{"v": version}, nil, pod)
				obj.ResourceVersion = version
				return obj
			},
		},
		"statefulset": {
			dataType: statefulSetType, gvr: statefulSetsGVR, ns: "team-a",
			build: func(version string) runtime.Object {
				obj := newStatefulSet("team-a", "db", map[string]string{"v": version}, nil, pod)
				obj.ResourceVersion = version
				return obj
			},
		},
		"daemonset": {
			dataType: daemonSetType, gvr: daemonSetsGVR, ns: "team-a",
			build: func(version string) runtime.Object {
				obj := newDaemonSet("team-a", "agent", map[string]string{"v": version}, pod)
				obj.ResourceVersion = version
				return obj
			},
		},
		"service": {
			dataType: serviceType, gvr: servicesGVR, ns: "team-a",
			build: func(version string) runtime.Object {
				obj := newService("team-a", "web-svc", map[string]string{"v": version}, corev1.ServiceSpec{})
				obj.ResourceVersion = version
				return obj
			},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			harness := startStream(t, []string{test.dataType})
			harness.waitWatches(1)

			kind := findEventKind(t, test.dataType)
			created, updated := test.build("1"), test.build("2")

			harness.create(test.gvr, created, test.ns)
			data := harness.next()
			wantCreated, err := kind.values(created, testAPIServer)
			require.NoError(t, err)
			assert.Equal(t, source.Data{Type: test.dataType, Operation: source.DataOperationUpsert, Values: wantCreated, Time: testFixedTime}, data)

			harness.update(test.gvr, updated, test.ns)
			data = harness.next()
			wantUpdated, err := kind.values(updated, testAPIServer)
			require.NoError(t, err)
			assert.Equal(t, source.DataOperationUpsert, data.Operation)
			assert.Equal(t, wantUpdated, data.Values)
			assert.NotEqual(t, wantCreated, data.Values)

			harness.remove(test.gvr, test.ns, created.(metav1.Object).GetName())
			data = harness.next()
			assert.Equal(t, source.DataOperationDelete, data.Operation)
			assert.Equal(t, test.dataType, data.Type)
			assert.Equal(t, wantUpdated, data.Values)
		})
	}
}

func TestStartEventStreamOnlyRequestedTypes(t *testing.T) {
	harness := startStream(t, []string{deploymentType},
		newNamespace("team-a", nil),
		newDeployment("team-a", "web", nil, nil, testPodSpec(nil, nil)),
	)
	harness.waitWatches(1)

	harness.create(namespacesGVR, newNamespace("team-b", nil), "")
	harness.create(deploymentsGVR, newDeployment("team-a", "api", nil, nil, testPodSpec(nil, nil)), "team-a")

	names := []any{harness.next().Values[keyName], harness.next().Values[keyName]}
	assert.ElementsMatch(t, []any{"web", "api"}, names)
	assert.Empty(t, harness.results)
}

func TestStartEventStreamUnsupportedTypesOnly(t *testing.T) {
	setupFixedTime(t)
	s := newFakeSource(t, newNamespace("team-a", nil))
	results := make(chan source.Data, 1)

	err := s.StartEventStream(t.Context(), map[string]source.MappingExtras{"unknown": nil, "node": nil}, results)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestStartEventStreamStopsOnCancellation(t *testing.T) {
	harness := startStream(t, []string{namespaceType, helmReleaseType})
	harness.waitWatches(2)

	harness.cancel()
	select {
	case err := <-harness.done:
		assert.NoError(t, err)
	case <-time.After(eventTimeout):
		t.Fatal("timed out waiting for the stream to stop")
	}
	harness.stop.Do(func() {})
}

func TestStartEventStreamStopsWhileSending(t *testing.T) {
	setupFixedTime(t)
	s := newFakeSource(t, newNamespace("team-a", nil), newNamespace("team-b", nil))
	results := make(chan source.Data) // never read: the handlers stay blocked in send

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.StartEventStream(ctx, map[string]source.MappingExtras{namespaceType: nil}, results) }()

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(eventTimeout):
		t.Fatal("timed out waiting for the stream to stop")
	}
}

func TestStartEventStreamInformerFailureDoesNotBlockOthers(t *testing.T) {
	previous := informerSyncTimeout
	informerSyncTimeout = 50 * time.Millisecond
	t.Cleanup(func() { informerSyncTimeout = previous })
	setupFixedTime(t)

	client := fake.NewClientset(newNamespace("team-a", nil))
	client.PrependReactor("list", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	s := &Source{apiServer: testAPIServer, clientset: client}
	results := make(chan source.Data, 10)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- s.StartEventStream(ctx, map[string]source.MappingExtras{deploymentType: nil, namespaceType: nil}, results)
	}()

	select {
	case data := <-results:
		assert.Equal(t, namespaceType, data.Type)
	case <-time.After(eventTimeout):
		t.Fatal("timed out waiting for the healthy informer")
	}

	// let the failing informer outlive its sync timeout before stopping.
	time.Sleep(3 * informerSyncTimeout)
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(eventTimeout):
		t.Fatal("timed out waiting for the stream to stop")
	}
}
