// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mia-platform/ibdm/internal/mapper"
)

// mappingPodSpec is the pod template of the workload fixtures: a container with resources and an
// init container.
func mappingPodSpec() corev1.PodSpec {
	return corev1.PodSpec{
		InitContainers: []corev1.Container{{Name: "my-migrations", Image: "registry.example.com/my-project/my-migrations:1.0.0"}},
		Containers: []corev1.Container{{
			Name:  "my-app",
			Image: "registry.example.com/my-project/my-app:1.0.0",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
			},
		}},
	}
}

// mappingContainers and mappingInitContainers are what the workload mappings render out of
// mappingPodSpec.
var (
	mappingContainers = []any{map[string]any{
		"name":  "my-app",
		"image": "registry.example.com/my-project/my-app:1.0.0",
		"resources": map[string]any{
			"requests": map[string]any{"cpu": "100m", "memory": "128Mi"},
			"limits":   map[string]any{"memory": "256Mi"},
		},
	}}
	mappingInitContainers = []any{map[string]any{"name": "my-migrations", "image": "registry.example.com/my-project/my-migrations:1.0.0"}}
)

// workloadMeta returns the metadata of a workload fixture.
func workloadMeta(name string, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: mappingNamespace, Name: name, Labels: labels}
}

func TestDeploymentsMapping(t *testing.T) {
	t.Parallel()

	full := &appsv1.Deployment{
		ObjectMeta: workloadMeta("my-deployment", map[string]string{"app": "my-app"}),
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(3), Template: corev1.PodTemplateSpec{Spec: mappingPodSpec()}},
	}
	bare := &appsv1.Deployment{ObjectMeta: workloadMeta("my-bare-deployment", nil)}

	assertK8sMapping(t, "deployments", deploymentType, "k8sdeployments", map[string]k8sRenderCase{
		"deployment with replicas, labels and containers": {
			values:     deploymentValues(full, testAPIServer),
			identifier: k8sItemID(deploymentType, "my-deployment"),
			title:      "my-deployment",
			spec: map[string]any{
				"name": "my-deployment", "namespace": mappingNamespace, "labels": map[string]any{"app": "my-app"},
				"replicas": 3, "containers": mappingContainers, "initContainers": mappingInitContainers,
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sDeployment", k8sItemID(deploymentType, "my-deployment"))},
		},
		"deployment without replicas, labels and containers": {
			values:     deploymentValues(bare, testAPIServer),
			identifier: k8sItemID(deploymentType, "my-bare-deployment"),
			title:      "my-bare-deployment",
			spec: map[string]any{
				"name": "my-bare-deployment", "namespace": mappingNamespace, "labels": map[string]any{},
				"replicas": 1, "containers": []any{}, "initContainers": []any{},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sDeployment", k8sItemID(deploymentType, "my-bare-deployment"))},
		},
	})
}

func TestStatefulSetsMapping(t *testing.T) {
	t.Parallel()

	full := &appsv1.StatefulSet{
		ObjectMeta: workloadMeta("my-statefulset", map[string]string{"app": "my-db"}),
		Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(0), Template: corev1.PodTemplateSpec{Spec: mappingPodSpec()}},
	}
	bare := &appsv1.StatefulSet{ObjectMeta: workloadMeta("my-bare-statefulset", nil)}

	assertK8sMapping(t, "statefulsets", statefulSetType, "k8sstatefulsets", map[string]k8sRenderCase{
		"statefulset scaled to zero": {
			values:     statefulSetValues(full, testAPIServer),
			identifier: k8sItemID(statefulSetType, "my-statefulset"),
			title:      "my-statefulset",
			spec: map[string]any{
				"name": "my-statefulset", "namespace": mappingNamespace, "labels": map[string]any{"app": "my-db"},
				"replicas": 0, "containers": mappingContainers, "initContainers": mappingInitContainers,
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sStatefulSet", k8sItemID(statefulSetType, "my-statefulset"))},
		},
		"statefulset without replicas, labels and containers": {
			values:     statefulSetValues(bare, testAPIServer),
			identifier: k8sItemID(statefulSetType, "my-bare-statefulset"),
			title:      "my-bare-statefulset",
			spec: map[string]any{
				"name": "my-bare-statefulset", "namespace": mappingNamespace, "labels": map[string]any{},
				"replicas": 1, "containers": []any{}, "initContainers": []any{},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sStatefulSet", k8sItemID(statefulSetType, "my-bare-statefulset"))},
		},
	})
}

func TestDaemonSetsMapping(t *testing.T) {
	t.Parallel()

	full := &appsv1.DaemonSet{
		ObjectMeta: workloadMeta("my-daemonset", map[string]string{"app": "my-agent"}),
		Spec:       appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: mappingPodSpec()}},
	}
	bare := &appsv1.DaemonSet{ObjectMeta: workloadMeta("my-bare-daemonset", nil)}

	assertK8sMapping(t, "daemonsets", daemonSetType, "k8sdaemonsets", map[string]k8sRenderCase{
		"daemonset with labels and containers": {
			values:     daemonSetValues(full, testAPIServer),
			identifier: k8sItemID(daemonSetType, "my-daemonset"),
			title:      "my-daemonset",
			spec: map[string]any{
				"name": "my-daemonset", "namespace": mappingNamespace, "labels": map[string]any{"app": "my-agent"},
				"containers": mappingContainers, "initContainers": mappingInitContainers,
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sDaemonSet", k8sItemID(daemonSetType, "my-daemonset"))},
		},
		"daemonset without labels and containers": {
			values:     daemonSetValues(bare, testAPIServer),
			identifier: k8sItemID(daemonSetType, "my-bare-daemonset"),
			title:      "my-bare-daemonset",
			spec: map[string]any{
				"name": "my-bare-daemonset", "namespace": mappingNamespace, "labels": map[string]any{},
				"containers": []any{}, "initContainers": []any{},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sDaemonSet", k8sItemID(daemonSetType, "my-bare-daemonset"))},
		},
	})
}

// mappingPod is a running pod of the my-deployment Deployment with most of the fields the pods
// mapping reads.
func mappingPod() *corev1.Pod {
	created := metav1.NewTime(time.Date(2026, time.October, 1, 8, 0, 0, 0, time.UTC))
	started := metav1.NewTime(time.Date(2026, time.October, 1, 8, 0, 5, 0, time.UTC))
	tolerationSeconds := int64(300)
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         mappingNamespace,
			Name:              "my-deployment-5d4f8c7b9-abcde",
			Labels:            map[string]string{"app": "my-app", podTemplateHashLabel: "5d4f8c7b9"},
			Annotations:       map[string]string{"example.com/owner": "my-team"},
			CreationTimestamp: created,
			OwnerReferences:   []metav1.OwnerReference{{Kind: kindReplicaSet, Name: "my-deployment-5d4f8c7b9", Controller: boolPtr(true)}},
		},
		Spec: corev1.PodSpec{
			NodeName:           "my-node-a",
			ServiceAccountName: "my-service-account",
			NodeSelector:       map[string]string{"kubernetes.io/os": "linux"},
			Tolerations:        []corev1.Toleration{{Key: "dedicated", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoExecute, TolerationSeconds: &tolerationSeconds}},
			SecurityContext:    &corev1.PodSecurityContext{RunAsNonRoot: boolPtr(true), RunAsUser: int64Ptr(1000)},
			ImagePullSecrets:   []corev1.LocalObjectReference{{Name: "my-pull-secret"}},
			Volumes: []corev1.Volume{{
				Name:         "my-config",
				VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "my-config-map"}}},
			}},
			Containers: []corev1.Container{{
				Name:            "my-app",
				Image:           "registry.example.com/my-project/my-app:1.0.0",
				SecurityContext: &corev1.SecurityContext{ReadOnlyRootFilesystem: boolPtr(true)},
			}},
		},
		Status: corev1.PodStatus{
			Phase:             corev1.PodRunning,
			PodIP:             "10.0.0.20",
			StartTime:         &started,
			ContainerStatuses: []corev1.ContainerStatus{{Name: "my-app", ImageID: "registry.example.com/my-project/my-app@sha256:0000000000000000000000000000000000000000000000000000000000000001"}},
		},
	}
}

func TestPodsMapping(t *testing.T) {
	t.Parallel()

	podID := k8sItemID(podType, "my-deployment-5d4f8c7b9-abcde")
	pendingID := k8sItemID(podType, "my-pending-pod")

	assertK8sMapping(t, "pods", podType, "k8spods", map[string]k8sRenderCase{
		"running pod of a deployment": {
			values:     podValues(mappingPod(), testAPIServer),
			identifier: podID,
			title:      "my-deployment-5d4f8c7b9-abcde",
			spec: map[string]any{
				"name":               "my-deployment-5d4f8c7b9-abcde",
				"namespace":          mappingNamespace,
				"labels":             map[string]any{"app": "my-app", podTemplateHashLabel: "5d4f8c7b9"},
				"annotations":        map[string]any{"example.com/owner": "my-team"},
				"creationTimestamp":  "2026-10-01T08:00:00Z",
				"owner":              map[string]any{"kind": kindDeployment, "name": "my-deployment"},
				"nodeName":           "my-node-a",
				"phase":              "Running",
				"podIP":              "10.0.0.20",
				"startTime":          "2026-10-01T08:00:05Z",
				"reason":             "",
				"serviceAccountName": "my-service-account",
				"hostNetwork":        false,
				"hostPID":            false,
				"hostIPC":            false,
				"nodeSelector":       map[string]any{"kubernetes.io/os": "linux"},
				"tolerations":        []any{map[string]any{"key": "dedicated", "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": 300}},
				"securityContext":    map[string]any{"runAsNonRoot": true, "runAsUser": 1000},
				"imagePullSecrets":   []any{"my-pull-secret"},
				"volumes":            []any{map[string]any{"name": "my-config", "type": "configMap", "ref": "my-config-map"}},
				"containers": []any{map[string]any{
					"name":            "my-app",
					"image":           "registry.example.com/my-project/my-app:1.0.0",
					"imageID":         "registry.example.com/my-project/my-app@sha256:0000000000000000000000000000000000000000000000000000000000000001",
					"resources":       map[string]any{"requests": map[string]any{}, "limits": map[string]any{}},
					"securityContext": map[string]any{"readOnlyRootFilesystem": true},
				}},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sPod", podID)},
		},
		"pending pod without owner, status and settings": {
			values:     podValues(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-pending-pod"}}, testAPIServer),
			identifier: pendingID,
			title:      "my-pending-pod",
			spec: map[string]any{
				"name": "my-pending-pod", "namespace": mappingNamespace, "labels": map[string]any{}, "annotations": map[string]any{},
				"creationTimestamp": "", "owner": map[string]any{}, "nodeName": "", "phase": "", "podIP": "", "startTime": "",
				"reason": "", "serviceAccountName": "", "hostNetwork": false, "hostPID": false, "hostIPC": false,
				"nodeSelector": map[string]any{}, "tolerations": []any{}, "securityContext": map[string]any{},
				"imagePullSecrets": []any{}, "volumes": []any{}, "containers": []any{},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sPod", pendingID)},
		},
	})
}

func TestHelmReleasesMapping(t *testing.T) {
	t.Parallel()

	release := map[string]any{
		"name":      "my-release",
		"namespace": mappingNamespace,
		"version":   4,
		"info":      map[string]any{"status": "deployed", "first_deployed": "2026-01-01T00:00:00Z", "last_deployed": "2026-02-01T00:00:00Z"},
		"chart":     map[string]any{"metadata": map[string]any{"name": "my-chart", "version": "1.2.3", "appVersion": "2.0.0"}},
	}
	full, err := helmSecretValues(newHelmSecret(mappingNamespace, "my-release", 4, "deployed", helmPayload(t, release, true)), testAPIServer)
	require.NoError(t, err)

	// a release without chart metadata and with dates of another type keeps the name and the
	// revision of its Secret
	bareRelease := map[string]any{"info": map[string]any{"status": "deployed", "first_deployed": 0}}
	bare, err := helmSecretValues(newHelmSecret(mappingNamespace, "my-bare-release", 2, "deployed", helmPayload(t, bareRelease, false)), testAPIServer)
	require.NoError(t, err)

	releaseID := k8sItemID(helmReleaseType, "my-release")
	bareID := k8sItemID(helmReleaseType, "my-bare-release")

	assertK8sMapping(t, "helmreleases", helmReleaseType, "k8shelmreleases", map[string]k8sRenderCase{
		"deployed release": {
			values:     full,
			identifier: releaseID,
			title:      "my-release",
			spec: map[string]any{
				"name": "my-release", "namespace": mappingNamespace, "revision": 4, "status": "deployed",
				"chartName": "my-chart", "chartVersion": "1.2.3", "appVersion": "2.0.0",
				"firstDeployed": "2026-01-01T00:00:00Z", "lastDeployed": "2026-02-01T00:00:00Z",
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sHelmRelease", releaseID)},
		},
		"release without chart metadata": {
			values:     bare,
			identifier: bareID,
			title:      "my-bare-release",
			spec: map[string]any{
				"name": "my-bare-release", "namespace": mappingNamespace, "revision": 2, "status": "deployed",
				"chartName": "", "chartVersion": "", "appVersion": "", "firstDeployed": "", "lastDeployed": "",
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sHelmRelease", bareID)},
		},
	})
}
