// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"

	"github.com/mia-platform/ibdm/internal/source"
)

var nodesGVR = corev1.SchemeGroupVersion.WithResource("nodes")

// testNode builds a node with the given CPU capacity and taints.
func testNode(name, cpu string, taints ...corev1.Taint) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.NodeSpec{Taints: taints},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)},
			NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.30.0"},
		},
	}
}

func TestStartEventStreamClusterSingleInitialUpsert(t *testing.T) {
	harness := startStream(t, []string{clusterType},
		testNode("node-b", "2"), testNode("node-a", "4"), testNode("node-c", "500m"),
	)

	first := harness.next()
	assert.Equal(t, source.DataOperationUpsert, first.Operation)
	assert.Equal(t, clusterType, first.Type)
	assert.Equal(t, testFixedTime, first.Time)
	assert.Equal(t, testAPIServer, first.Values[keyAPIServer])
	assert.Equal(t, testClusterName, first.Values["clusterName"])
	assert.Equal(t, 3, first.Values["nodeCount"])
	assert.InDelta(t, 6.5, first.Values["totalCPUCores"], 0.0001)
	assert.Equal(t, clusterValues(testAPIServer, testClusterName, []corev1.Node{*testNode("node-b", "2"), *testNode("node-a", "4"), *testNode("node-c", "500m")}), first.Values)
	harness.waitWatches(1)

	// the next item is the change below, not one more upsert per initial node.
	harness.create(nodesGVR, testNode("node-d", "1"), "")
	second := harness.next()
	assert.Equal(t, 4, second.Values["nodeCount"])
	assert.InDelta(t, 7.5, second.Values["totalCPUCores"], 0.0001)
	assert.Empty(t, harness.results)
	assert.Empty(t, harness.watches, "only the node informer is started")
}

func TestStartEventStreamClusterChanges(t *testing.T) {
	harness := startStream(t, []string{clusterType}, testNode("node-a", "4"), testNode("node-b", "2"))
	require.Equal(t, 2, harness.next().Values["nodeCount"])
	harness.waitWatches(1)

	// condition and image churn does not change the cluster values.
	churn := testNode("node-a", "4")
	churn.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue, Reason: "KubeletReady"}}
	churn.Status.Images = []corev1.ContainerImage{{Names: []string{"img:1"}}}
	harness.update(nodesGVR, churn, "")

	// taint change.
	tainted := testNode("node-a", "4", corev1.Taint{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule})
	harness.update(nodesGVR, tainted, "")
	data := harness.next()
	assert.Equal(t, source.DataOperationUpsert, data.Operation)
	nodes := data.Values["nodes"].([]map[string]any)
	assert.Equal(t, []map[string]any{{"key": "dedicated", "value": "gpu", "effect": "NoSchedule"}}, nodes[0]["taints"])

	// capacity change.
	harness.update(nodesGVR, testNode("node-a", "8", tainted.Spec.Taints...), "")
	data = harness.next()
	assert.InDelta(t, 10.0, data.Values["totalCPUCores"], 0.0001)

	// node removal.
	harness.remove(nodesGVR, "", "node-b")
	data = harness.next()
	assert.Equal(t, 1, data.Values["nodeCount"])
	assert.InDelta(t, 8.0, data.Values["totalCPUCores"], 0.0001)
	assert.Empty(t, harness.results)
}

func TestStartEventStreamClusterIsNeverDeleted(t *testing.T) {
	harness := startStream(t, []string{clusterType}, testNode("node-a", "4"))
	require.Equal(t, 1, harness.next().Values["nodeCount"])
	harness.waitWatches(1)

	harness.remove(nodesGVR, "", "node-a")
	data := harness.next()
	assert.Equal(t, source.DataOperationUpsert, data.Operation)
	assert.Equal(t, 0, data.Values["nodeCount"])
	assert.Equal(t, []map[string]any{}, data.Values["nodes"])
	assert.InDelta(t, 0.0, data.Values["totalCPUCores"], 0.0001)

	harness.create(nodesGVR, testNode("node-b", "2"), "")
	data = harness.next()
	assert.Equal(t, source.DataOperationUpsert, data.Operation)
	assert.Equal(t, 1, data.Values["nodeCount"])
}

func TestStartEventStreamClusterStopsOnCancellation(t *testing.T) {
	harness := startStream(t, []string{clusterType, namespaceType}, testNode("node-a", "4"))
	harness.waitWatches(2)
	harness.next()
	harness.shutdown()
}

func TestClusterEmitter(t *testing.T) {
	setupFixedTime(t)
	results := make(chan source.Data, 10)
	stream := &eventStream{ctx: t.Context(), log: nilLogger(t), apiServer: testAPIServer, clusterName: testClusterName, results: results}
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	require.NoError(t, indexer.Add(testNode("node-a", "4")))
	require.NoError(t, indexer.Add(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "not-a-node"}}))

	emitter := &clusterEmitter{stream: stream, indexer: indexer}
	handler := emitter.handlers()

	// nothing is emitted before the initial sync, whatever the event.
	handler.OnAdd(testNode("node-b", "2"), false)
	handler.OnAdd(testNode("node-c", "2"), true)
	handler.OnUpdate(testNode("node-a", "4"), testNode("node-a", "8"))
	handler.OnDelete(testNode("node-a", "4"))
	assert.Empty(t, results)

	emitter.emitInitial()
	require.Len(t, results, 1)
	data := <-results
	assert.Equal(t, 1, data.Values["nodeCount"])

	// initial list adds and unchanged values are ignored; a same resource version is skipped.
	handler.OnAdd(testNode("node-c", "2"), true)
	handler.OnAdd(testNode("node-a", "4"), false)
	handler.OnUpdate(versioned(testNode("node-a", "4"), "1"), versioned(testNode("node-a", "9"), "1"))
	handler.OnDelete(cache.DeletedFinalStateUnknown{Key: "node-x", Obj: testNode("node-x", "1")})
	assert.Empty(t, results)

	require.NoError(t, indexer.Add(testNode("node-b", "2")))
	handler.OnAdd(testNode("node-b", "2"), false)
	require.Len(t, results, 1)
	assert.Equal(t, 2, (<-results).Values["nodeCount"])
}
