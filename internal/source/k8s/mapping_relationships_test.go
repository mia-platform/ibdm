// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
)

// renderedURN renders values through the item mapping called name and returns the URN of the item
// it writes, so that a relationship can be checked against the items it links.
func renderedURN(t *testing.T, name, dataType, catalogKind string, values map[string]any) string {
	t.Helper()

	m, _ := loadK8sMapper(t, name, dataType)
	output, _, err := m.ApplyTemplates(values, mapper.ParentItemInfo{})
	require.NoError(t, err)
	return k8sURN(catalogKind, output.Identifier)
}

// relationshipCase is a relation the source emits and the URNs of the items it links.
type relationshipCase struct {
	relation         relation
	sourceRef        string
	targetRef        string
	relationshipType string
}

// assertRelationshipMapping checks that the relationship mapping called name renders every case
// as the relationship between its items, on upsert and on delete.
func assertRelationshipMapping(t *testing.T, name, dataType string, testCases map[string]relationshipCase) {
	t.Helper()

	m, mapping := loadK8sMapper(t, name, dataType)
	require.Equal(t, mappings.RelationshipsAPIVersion, mapping.APIVersion)
	require.Equal(t, mappings.RelationshipsItemFamily, mapping.ItemFamily)

	for caseName, test := range testCases {
		t.Run(caseName, func(t *testing.T) {
			t.Parallel()

			expected := k8sRelationship(test.sourceRef, test.relationshipType, test.targetRef)
			output, extras, err := m.ApplyTemplates(test.relation.values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Empty(t, extras)
			require.Equal(t, expected.Identifier, output.Identifier)
			require.Empty(t, output.Metadata)
			require.Equal(t, expected.Spec, output.Spec)

			deleteIdentifier, deleteExtras, err := m.ApplyIdentifierTemplate(test.relation.values)
			require.NoError(t, err)
			require.Equal(t, expected.Identifier, deleteIdentifier)
			require.Empty(t, deleteExtras)
		})
	}
}

// onlyRelation returns the single relation of relations.
func onlyRelation(t *testing.T, relations []relation) relation {
	t.Helper()

	require.Len(t, relations, 1)
	return relations[0]
}

func TestIngressRouteServiceRelationshipsMapping(t *testing.T) {
	t.Parallel()

	route := unstructuredObject(t, `{
  "apiVersion": "traefik.io/v1alpha1",
  "kind": "IngressRoute",
  "metadata": {"name": "my-route", "namespace": "my-namespace"},
  "spec": {"routes": [
    {"match": "PathPrefix(`+"`/api`"+`)", "services": [{"name": "my-service", "port": 80}, {"name": "my-weighted", "kind": "TraefikService"}]},
    {"match": "PathPrefix(`+"`/`"+`)", "services": [{"name": "my-frontend", "namespace": "my-other-namespace", "port": 80}]}
  ]}
}`)
	relations := ingressRouteServicePairs(route.Object, testAPIServer)
	// a TraefikService is not a Kubernetes Service, so it is not linked
	require.Len(t, relations, 2)

	routeRef := renderedURN(t, "ingressroutes", ingressRouteType, "TraefikIngressRoute", ingressRouteKind.objectValues(route, testAPIServer))
	serviceRef := func(namespace, name string) string {
		service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
		return renderedURN(t, "services", serviceType, "K8sService", serviceValues(service, testAPIServer))
	}

	assertRelationshipMapping(t, "ingressroute-service-relationships", ingressRouteServiceRelationshipType, map[string]relationshipCase{
		"service of the namespace of the route": {
			relation:         relations[0],
			sourceRef:        routeRef,
			targetRef:        serviceRef(mappingNamespace, "my-service"),
			relationshipType: relationshipDepend,
		},
		"service of another namespace": {
			relation:         relations[1],
			sourceRef:        routeRef,
			targetRef:        serviceRef("my-other-namespace", "my-frontend"),
			relationshipType: relationshipDepend,
		},
	})
}

func TestWorkloadHelmReleaseRelationshipsMapping(t *testing.T) {
	t.Parallel()

	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: mappingNamespace, Name: name, Annotations: helmAnnotations("my-release", "my-release-namespace")}
	}
	deployment := &appsv1.Deployment{ObjectMeta: meta("my-deployment")}
	statefulSet := &appsv1.StatefulSet{ObjectMeta: meta("my-statefulset")}
	daemonSet := &appsv1.DaemonSet{ObjectMeta: meta("my-daemonset")}

	releaseSecret := newHelmSecret("my-release-namespace", "my-release", 1, "deployed",
		helmPayload(t, map[string]any{"name": "my-release", "namespace": "my-release-namespace", "version": 1}, true))
	releaseValues, err := helmSecretValues(releaseSecret, testAPIServer)
	require.NoError(t, err)
	releaseRef := renderedURN(t, "helmreleases", helmReleaseType, "K8sHelmRelease", releaseValues)

	// a workload without the annotations of a release is not linked
	require.Empty(t, workloadReleasePairs(kindDeployment, &metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-manual-deployment"}, testAPIServer))

	assertRelationshipMapping(t, "workload-helmrelease-relationships", workloadHelmReleaseRelationshipType, map[string]relationshipCase{
		"deployment": {
			relation:         onlyRelation(t, workloadReleasePairs(kindDeployment, &deployment.ObjectMeta, testAPIServer)),
			sourceRef:        renderedURN(t, "deployments", deploymentType, "K8sDeployment", deploymentValues(deployment, testAPIServer)),
			targetRef:        releaseRef,
			relationshipType: relationshipPartOf,
		},
		"statefulset": {
			relation:         onlyRelation(t, workloadReleasePairs(kindStatefulSet, &statefulSet.ObjectMeta, testAPIServer)),
			sourceRef:        renderedURN(t, "statefulsets", statefulSetType, "K8sStatefulSet", statefulSetValues(statefulSet, testAPIServer)),
			targetRef:        releaseRef,
			relationshipType: relationshipPartOf,
		},
		"daemonset": {
			relation:         onlyRelation(t, workloadReleasePairs(kindDaemonSet, &daemonSet.ObjectMeta, testAPIServer)),
			sourceRef:        renderedURN(t, "daemonsets", daemonSetType, "K8sDaemonSet", daemonSetValues(daemonSet, testAPIServer)),
			targetRef:        releaseRef,
			relationshipType: relationshipPartOf,
		},
	})
}

func TestServiceWorkloadRelationshipsMapping(t *testing.T) {
	t.Parallel()

	selector := map[string]string{"app": "my-app"}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-service"}, Spec: corev1.ServiceSpec{Selector: selector}}
	template := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "my-app", "tier": "backend"}}}
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-deployment"}, Spec: appsv1.DeploymentSpec{Template: template}}
	statefulSet := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-statefulset"}, Spec: appsv1.StatefulSetSpec{Template: template}}
	daemonSet := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-daemonset"}, Spec: appsv1.DaemonSetSpec{Template: template}}

	services := []serviceRef{{name: "my-service", selector: selector}, {name: "my-headless-service"}}
	workloads := make([]workloadRef, 0, 4)
	for _, obj := range []any{deployment, statefulSet, daemonSet} {
		ref, ok := workloadRefOf(obj)
		require.True(t, ok)
		workloads = append(workloads, ref)
	}
	workloads = append(workloads, workloadRef{kind: kindDeployment, name: "my-other-deployment", templateLabels: map[string]string{"app": "my-other-app"}})

	// pairs are ordered by workload kind and name; a service without selector and a workload
	// the selector does not match are not linked
	relations := serviceWorkloadPairs(testAPIServer, mappingNamespace, services, workloads)
	require.Len(t, relations, 3)

	serviceURN := renderedURN(t, "services", serviceType, "K8sService", serviceValues(service, testAPIServer))
	assertRelationshipMapping(t, "service-workload-relationships", serviceWorkloadRelationshipType, map[string]relationshipCase{
		"daemonset": {
			relation:         relations[0],
			sourceRef:        serviceURN,
			targetRef:        renderedURN(t, "daemonsets", daemonSetType, "K8sDaemonSet", daemonSetValues(daemonSet, testAPIServer)),
			relationshipType: relationshipDepend,
		},
		"deployment": {
			relation:         relations[1],
			sourceRef:        serviceURN,
			targetRef:        renderedURN(t, "deployments", deploymentType, "K8sDeployment", deploymentValues(deployment, testAPIServer)),
			relationshipType: relationshipDepend,
		},
		"statefulset": {
			relation:         relations[2],
			sourceRef:        serviceURN,
			targetRef:        renderedURN(t, "statefulsets", statefulSetType, "K8sStatefulSet", statefulSetValues(statefulSet, testAPIServer)),
			relationshipType: relationshipDepend,
		},
	})
}

func TestPodOwnerRelationshipsMapping(t *testing.T) {
	t.Parallel()

	deploymentPod := mappingPod()
	statefulSetPod := newPod(mappingNamespace, "my-statefulset-0", ownedBy(kindStatefulSet, "my-statefulset", boolPtr(true)))
	daemonSetPod := newPod(mappingNamespace, "my-daemonset-x7k2p", ownedBy(kindDaemonSet, "my-daemonset", boolPtr(true)))

	// pods owned by a Job, by a ReplicaSet without a Deployment or by nothing are not linked
	require.Empty(t, podOwnerPairs(newPod(mappingNamespace, "my-job-abcde", ownedBy("Job", "my-job", boolPtr(true))), testAPIServer))
	require.Empty(t, podOwnerPairs(newPod(mappingNamespace, "my-replicaset-abcde", ownedBy(kindReplicaSet, "my-replicaset", boolPtr(true))), testAPIServer))
	require.Empty(t, podOwnerPairs(newPod(mappingNamespace, "my-bare-pod"), testAPIServer))

	podURN := func(pod *corev1.Pod) string {
		return renderedURN(t, "pods", podType, "K8sPod", podValues(pod, testAPIServer))
	}
	workloadMetaOf := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: mappingNamespace, Name: name} }

	assertRelationshipMapping(t, "pod-owner-relationships", podOwnerRelationshipType, map[string]relationshipCase{
		"pod of a deployment, through its replicaset": {
			relation:  onlyRelation(t, podOwnerPairs(deploymentPod, testAPIServer)),
			sourceRef: podURN(deploymentPod),
			targetRef: renderedURN(t, "deployments", deploymentType, "K8sDeployment",
				deploymentValues(&appsv1.Deployment{ObjectMeta: workloadMetaOf("my-deployment")}, testAPIServer)),
			relationshipType: relationshipPartOf,
		},
		"pod of a statefulset": {
			relation:  onlyRelation(t, podOwnerPairs(statefulSetPod, testAPIServer)),
			sourceRef: podURN(statefulSetPod),
			targetRef: renderedURN(t, "statefulsets", statefulSetType, "K8sStatefulSet",
				statefulSetValues(&appsv1.StatefulSet{ObjectMeta: workloadMetaOf("my-statefulset")}, testAPIServer)),
			relationshipType: relationshipPartOf,
		},
		"pod of a daemonset": {
			relation:  onlyRelation(t, podOwnerPairs(daemonSetPod, testAPIServer)),
			sourceRef: podURN(daemonSetPod),
			targetRef: renderedURN(t, "daemonsets", daemonSetType, "K8sDaemonSet",
				daemonSetValues(&appsv1.DaemonSet{ObjectMeta: workloadMetaOf("my-daemonset")}, testAPIServer)),
			relationshipType: relationshipPartOf,
		},
	})
}
