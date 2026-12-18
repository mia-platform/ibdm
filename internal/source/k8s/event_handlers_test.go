// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestEventHandlersUnchangedResourceVersion(t *testing.T) {
	setupFixedTime(t)
	results := make(chan source.Data, 10)
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, results: results}
	handler := stream.handlers(findEventKind(t, deploymentType))

	pod := testPodSpec(nil, nil)
	old := newDeployment("team-a", "web", nil, nil, pod)
	old.ResourceVersion = "7"
	same := newDeployment("team-a", "web", map[string]string{"x": "y"}, nil, pod)
	same.ResourceVersion = "7"
	changed := newDeployment("team-a", "web", nil, int32Ptr(3), pod)
	changed.ResourceVersion = "8"

	handler.OnUpdate(old, same)
	assert.Empty(t, results)

	handler.OnUpdate(old, changed)
	require.Len(t, results, 1)
	assert.Equal(t, 3, (<-results).Values["replicas"])

	// objects without a resource version cannot be proven unchanged.
	old.ResourceVersion, same.ResourceVersion = "", ""
	handler.OnUpdate(old, same)
	assert.Len(t, results, 1)
}

func TestEventHandlersTombstoneDelete(t *testing.T) {
	setupFixedTime(t)
	results := make(chan source.Data, 10)
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, results: results}
	handler := stream.handlers(findEventKind(t, deploymentType))

	deployment := newDeployment("team-a", "web", nil, nil, testPodSpec(nil, nil))
	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/web", Obj: deployment})
	require.Len(t, results, 1)
	data := <-results
	assert.Equal(t, source.DataOperationDelete, data.Operation)
	assert.Equal(t, "web", data.Values[keyName])
	assert.Equal(t, "team-a", data.Values[keyNamespace])

	// a tombstone holding something unexpected is logged and dropped.
	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "team-a/web", Obj: "garbage"})
	handler.OnAdd(&corev1.Pod{}, false)
	assert.Empty(t, results)
}

func TestSameResourceVersionNonObjects(t *testing.T) {
	t.Parallel()

	assert.False(t, sameResourceVersion("a", "b"))
	assert.False(t, sameResourceVersion(&corev1.Secret{}, "b"))
}

func TestRegisterFailsOnStartedInformer(t *testing.T) {
	setupFixedTime(t)
	factory := informers.NewSharedInformerFactory(fake.NewClientset(), 0)
	informer := factory.Core().V1().Namespaces().Informer()
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), results: make(chan source.Data, 1)}

	ctx, cancel := context.WithCancel(t.Context())
	factory.StartWithContext(ctx)
	require.True(t, cache.WaitForCacheSync(ctx.Done(), informer.HasSynced))

	assert.False(t, stream.register(namespaceType, informer, cache.ResourceEventHandlerFuncs{}))
	cancel()
	factory.Shutdown()
}

func TestTypedValuesUnexpectedObject(t *testing.T) {
	t.Parallel()

	_, err := typedValues(infallible(deploymentValues))(&corev1.Pod{}, testAPIServer)
	require.ErrorIs(t, err, errUnexpectedObject)
}

func TestEventHandlersNoOpUpdates(t *testing.T) {
	pod := func(image string) corev1.PodSpec {
		return testPodSpec([]corev1.Container{testContainer("app", image)}, nil)
	}
	labels := map[string]string{"app": "web"}
	withResources := func(requests, limits corev1.ResourceList) corev1.PodSpec {
		container := testContainer("app", "img:1")
		container.Resources = corev1.ResourceRequirements{Requests: requests, Limits: limits}
		return testPodSpec([]corev1.Container{container}, nil)
	}
	cpu := func(quantity string) corev1.ResourceList {
		return corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(quantity)}
	}

	type variant = func() runtime.Object
	tests := map[string]struct {
		kind    string
		old     variant
		noop    []variant
		changed []variant
	}{
		"deployment": {
			kind: deploymentType,
			old: func() runtime.Object {
				return versioned(newDeployment("team-a", "web", labels, int32Ptr(1), pod("img:1")), "1")
			},
			noop: []variant{
				func() runtime.Object {
					obj := newDeployment("team-a", "web", labels, int32Ptr(1), pod("img:1"))
					obj.Status.ReadyReplicas = 1
					obj.Status.ObservedGeneration = 4
					return versioned(obj, "2")
				},
			},
			changed: []variant{
				func() runtime.Object {
					return versioned(newDeployment("team-a", "web", labels, int32Ptr(3), pod("img:1")), "2")
				},
				func() runtime.Object {
					return versioned(newDeployment("team-a", "web", labels, int32Ptr(1), pod("img:2")), "2")
				},
				func() runtime.Object {
					return versioned(newDeployment("team-a", "web", map[string]string{"app": "api"}, int32Ptr(1), pod("img:1")), "2")
				},
				func() runtime.Object {
					return versioned(newDeployment("team-a", "web", labels, int32Ptr(1), withResources(cpu("1"), nil)), "2")
				},
				func() runtime.Object {
					return versioned(newDeployment("team-a", "web", labels, int32Ptr(1), withResources(nil, cpu("1"))), "2")
				},
			},
		},
		"statefulset": {
			kind: statefulSetType,
			old: func() runtime.Object {
				return versioned(newStatefulSet("team-a", "db", labels, int32Ptr(1), pod("img:1")), "1")
			},
			noop: []variant{
				func() runtime.Object {
					obj := newStatefulSet("team-a", "db", labels, int32Ptr(1), pod("img:1"))
					obj.Status.ReadyReplicas = 1
					return versioned(obj, "2")
				},
			},
			changed: []variant{
				func() runtime.Object {
					return versioned(newStatefulSet("team-a", "db", labels, int32Ptr(2), pod("img:1")), "2")
				},
				func() runtime.Object {
					return versioned(newStatefulSet("team-a", "db", labels, int32Ptr(1), pod("img:2")), "2")
				},
				func() runtime.Object {
					return versioned(newStatefulSet("team-a", "db", map[string]string{"x": "y"}, int32Ptr(1), pod("img:1")), "2")
				},
				func() runtime.Object {
					return versioned(newStatefulSet("team-a", "db", labels, int32Ptr(1), withResources(cpu("1"), nil)), "2")
				},
			},
		},
		"daemonset": {
			kind: daemonSetType,
			old:  func() runtime.Object { return versioned(newDaemonSet("team-a", "agent", labels, pod("img:1")), "1") },
			noop: []variant{
				func() runtime.Object {
					obj := newDaemonSet("team-a", "agent", labels, pod("img:1"))
					obj.Status.NumberReady = 5
					return versioned(obj, "2")
				},
			},
			changed: []variant{
				func() runtime.Object { return versioned(newDaemonSet("team-a", "agent", labels, pod("img:2")), "2") },
				func() runtime.Object {
					return versioned(newDaemonSet("team-a", "agent", map[string]string{"x": "y"}, pod("img:1")), "2")
				},
				func() runtime.Object {
					return versioned(newDaemonSet("team-a", "agent", labels, withResources(nil, cpu("1"))), "2")
				},
			},
		},
		"service": {
			kind: serviceType,
			old: func() runtime.Object {
				return versioned(newService("team-a", "web-svc", labels, corev1.ServiceSpec{}), "1")
			},
			noop: []variant{
				func() runtime.Object {
					obj := newService("team-a", "web-svc", labels, corev1.ServiceSpec{})
					obj.Annotations = map[string]string{"note": "not sent"}
					return versioned(obj, "2")
				},
			},
			changed: []variant{
				func() runtime.Object {
					return versioned(newService("team-a", "web-svc", labels, corev1.ServiceSpec{ClusterIP: "10.0.0.1"}), "2")
				},
				func() runtime.Object {
					return versioned(newService("team-a", "web-svc", map[string]string{"x": "y"}, corev1.ServiceSpec{}), "2")
				},
			},
		},
		"namespace": {
			kind: namespaceType,
			old: func() runtime.Object {
				return versioned(newNamespace("team-a", labels), "1")
			},
			noop: []variant{
				func() runtime.Object { return versioned(newNamespace("team-a", labels), "2") },
			},
			changed: []variant{
				func() runtime.Object { return versioned(newNamespace("team-a", map[string]string{"x": "y"}), "2") },
				func() runtime.Object {
					obj := newNamespace("team-a", labels)
					obj.Status.Phase = corev1.NamespaceTerminating
					return versioned(obj, "2")
				},
			},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			setupFixedTime(t)
			results := make(chan source.Data, 10)
			stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, results: results}
			handler := stream.handlers(findEventKind(t, test.kind))

			for _, build := range test.noop {
				handler.OnUpdate(test.old(), build())
			}
			assert.Empty(t, results)

			for _, build := range test.changed {
				handler.OnUpdate(test.old(), build())
				require.Len(t, results, 1)
				data := <-results
				assert.Equal(t, source.DataOperationUpsert, data.Operation)
				assert.Equal(t, test.kind, data.Type)
			}
		})
	}
}

func TestWithoutNamespaceResourceVersion(t *testing.T) {
	t.Parallel()

	values, err := namespaceValues(versioned(newNamespace("team-a", nil), "9"), testAPIServer)
	require.NoError(t, err)

	trimmed := withoutNamespaceResourceVersion(values)
	assert.NotContains(t, trimmed[keyNamespace].(map[string]any)["metadata"], "resourceVersion")
	assert.Equal(t, "9", values[keyNamespace].(map[string]any)["metadata"].(map[string]any)["resourceVersion"], "input must not be modified")

	unexpected := map[string]any{keyNamespace: "x"}
	assert.Equal(t, unexpected, withoutNamespaceResourceVersion(unexpected))
	noMetadata := map[string]any{keyNamespace: map[string]any{}}
	assert.Equal(t, noMetadata, withoutNamespaceResourceVersion(noMetadata))
}
