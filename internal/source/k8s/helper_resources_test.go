// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func newService(namespace, name string, labels map[string]string, spec corev1.ServiceSpec) *corev1.Service {
	return &corev1.Service{ObjectMeta: testMeta(namespace, name, labels), Spec: spec}
}

func testPodSpec(containers, initContainers []corev1.Container) corev1.PodSpec {
	return corev1.PodSpec{Containers: containers, InitContainers: initContainers}
}

func testContainer(name, image string) corev1.Container {
	return corev1.Container{Name: name, Image: image}
}

func testMeta(namespace, name string, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: labels}
}

func newDeployment(namespace, name string, labels map[string]string, replicas *int32, pod corev1.PodSpec) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: testMeta(namespace, name, labels),
		Spec:       appsv1.DeploymentSpec{Replicas: replicas, Template: corev1.PodTemplateSpec{Spec: pod}},
	}
}

func newStatefulSet(namespace, name string, labels map[string]string, replicas *int32, pod corev1.PodSpec) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: testMeta(namespace, name, labels),
		Spec:       appsv1.StatefulSetSpec{Replicas: replicas, Template: corev1.PodTemplateSpec{Spec: pod}},
	}
}

func newDaemonSet(namespace, name string, labels map[string]string, pod corev1.PodSpec) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: testMeta(namespace, name, labels),
		Spec:       appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: pod}},
	}
}

func int32Ptr(v int32) *int32 { return &v }

func emptyResources() map[string]any {
	return map[string]any{"requests": map[string]string{}, "limits": map[string]string{}}
}

func portPtr(port intstr.IntOrString) *intstr.IntOrString { return &port }

// helmPayload builds Helm's storage format: JSON, gzip, base64.
func helmPayload(t *testing.T, release map[string]any, compress bool) []byte {
	t.Helper()
	raw, err := json.Marshal(release)
	require.NoError(t, err)

	if compress {
		var buf bytes.Buffer
		writer := gzip.NewWriter(&buf)
		_, err = writer.Write(raw)
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		raw = buf.Bytes()
	}
	return []byte(base64.StdEncoding.EncodeToString(raw))
}

func testRelease(namespace, name string, revision int) map[string]any {
	return map[string]any{
		"name":      name,
		"namespace": namespace,
		"version":   revision,
		"info": map[string]any{
			"status":         "deployed",
			"first_deployed": "2024-01-01T00:00:00Z",
			"last_deployed":  "2024-02-01T00:00:00Z",
		},
		"chart": map[string]any{
			"metadata": map[string]any{"name": "web-chart", "version": "1.2.3", "appVersion": "1.20"},
			"files":    []any{map[string]any{"name": "ignored", "data": "c2VjcmV0"}},
		},
		"manifest": "kind: Secret",
		"config":   map[string]any{"password": "ignored"},
	}
}

func newHelmSecret(namespace, name string, revision int, status string, data []byte) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      "sh.helm.release.v1." + name + ".v" + strconv.Itoa(revision),
			Labels: map[string]string{
				"owner":   "helm",
				"name":    name,
				"status":  status,
				"version": strconv.Itoa(revision),
			},
		},
		Data: map[string][]byte{"release": data},
	}
}

func newPod(namespace, name string, mutate ...func(*corev1.Pod)) *corev1.Pod {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	for _, fn := range mutate {
		fn(pod)
	}
	return pod
}

func ownedBy(kind, name string, controller *bool) func(*corev1.Pod) {
	return func(pod *corev1.Pod) {
		pod.OwnerReferences = append(pod.OwnerReferences, metav1.OwnerReference{Kind: kind, Name: name, Controller: controller})
	}
}

func withPhase(phase corev1.PodPhase) func(*corev1.Pod) {
	return func(pod *corev1.Pod) { pod.Status.Phase = phase }
}

func withLabels(pairs ...string) func(*corev1.Pod) {
	return func(pod *corev1.Pod) { pod.Labels = lbl(pairs...) }
}

func boolPtr(v bool) *bool { return &v }

func int64Ptr(v int64) *int64 { return &v }

func stringPtr(v string) *string { return &v }
