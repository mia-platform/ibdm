// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/mia-platform/ibdm/internal/source"
)

// routeServices builds the spec of an IngressRoute with one route per services list.
func routeServices(routes ...[]any) map[string]any {
	items := make([]any, 0, len(routes))
	for _, services := range routes {
		items = append(items, map[string]any{"match": "Host(`a.example.com`)", "services": services})
	}
	return map[string]any{"routes": items}
}

func svcRef(name, namespace, kind string) map[string]any {
	ref := map[string]any{"name": name}
	if namespace != "" {
		ref["namespace"] = namespace
	}
	if kind != "" {
		ref["kind"] = kind
	}
	return ref
}

func ingressPair(routeNamespace, route, serviceNamespace, service string) map[string]any {
	return map[string]any{
		keyAPIServer:        testAPIServer,
		keyNamespace:        routeNamespace,
		keyName:             route,
		keyServiceNamespace: serviceNamespace,
		keyServiceName:      service,
	}
}

func releasePair(kind, namespace, name, releaseNamespace, release string) map[string]any {
	return map[string]any{
		keyAPIServer:        testAPIServer,
		keyKind:             kind,
		keyNamespace:        namespace,
		keyName:             name,
		keyReleaseName:      release,
		keyReleaseNamespace: releaseNamespace,
	}
}

func pairValues(pairs []relation) []map[string]any {
	if len(pairs) == 0 {
		return nil
	}
	values := make([]map[string]any, 0, len(pairs))
	for _, pair := range pairs {
		values = append(values, pair.values)
	}
	return values
}

func helmAnnotations(release, namespace string) map[string]string {
	return map[string]string{helmReleaseNameAnnotation: release, helmReleaseNamespaceAnnotation: namespace}
}

// upsertOf and deleteOf build the expected data of a relationship event.
func relationData(dataType string, operation source.DataOperation, values map[string]any) source.Data {
	return source.Data{Type: dataType, Operation: operation, Values: values, Time: testFixedTime}
}

const swType = serviceWorkloadRelationshipType

func selecting(namespace, name string, selector map[string]string) *corev1.Service {
	return newService(namespace, name, nil, corev1.ServiceSpec{Selector: selector})
}

func labelledDeployment(namespace, name string, labels map[string]string) *appsv1.Deployment {
	dep := newDeployment(namespace, name, nil, nil, testPodSpec(nil, nil))
	dep.Spec.Template.Labels = labels
	return dep
}

func labelledStatefulSet(namespace, name string, labels map[string]string) *appsv1.StatefulSet {
	sts := newStatefulSet(namespace, name, nil, nil, testPodSpec(nil, nil))
	sts.Spec.Template.Labels = labels
	return sts
}

func labelledDaemonSet(namespace, name string, labels map[string]string) *appsv1.DaemonSet {
	ds := newDaemonSet(namespace, name, nil, testPodSpec(nil, nil))
	ds.Spec.Template.Labels = labels
	return ds
}

func swPair(namespace, service, kind, workload string) map[string]any {
	return map[string]any{
		keyAPIServer:    testAPIServer,
		keyNamespace:    namespace,
		keyServiceName:  service,
		keyWorkloadKind: kind,
		keyWorkloadName: workload,
	}
}

func swData(operation source.DataOperation, namespace, service, kind, workload string) source.Data {
	return relationData(swType, operation, swPair(namespace, service, kind, workload))
}

func lbl(pairs ...string) map[string]string {
	result := make(map[string]string, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		result[pairs[i]] = pairs[i+1]
	}
	return result
}
