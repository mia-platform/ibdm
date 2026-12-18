// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/mia-platform/ibdm/internal/mapper"
)

func TestServicesMapping(t *testing.T) {
	t.Parallel()

	clusterIP := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-service", Labels: map[string]string{"app": "my-app"}},
		Spec: corev1.ServiceSpec{
			ClusterIP: "10.96.0.10",
			Ports:     []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromString("http")}},
			Selector:  map[string]string{"app": "my-app"},
		},
	}
	loadBalancer := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-public-service"},
		Spec: corev1.ServiceSpec{
			Type:        corev1.ServiceTypeLoadBalancer,
			ClusterIPs:  []string{"10.96.0.11"},
			Ports:       []corev1.ServicePort{{Port: 443, TargetPort: intstr.FromInt32(8443), NodePort: 30443, Protocol: corev1.ProtocolTCP}},
			ExternalIPs: []string{"203.0.113.10"},
		},
		Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: []corev1.LoadBalancerIngress{{IP: "203.0.113.20", Hostname: "lb.example.com"}}}},
	}
	externalName := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-external-service"},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "db.example.com"},
	}

	serviceID := func(name string) string { return k8sItemID(serviceType, name) }
	partOf := func(name string) []mapper.ExtraMappedData {
		return []mapper.ExtraMappedData{partOfNamespace("K8sService", serviceID(name))}
	}

	assertK8sMapping(t, "services", serviceType, "k8sservices", map[string]k8sRenderCase{
		"cluster ip service with a selector": {
			values:     serviceValues(clusterIP, testAPIServer),
			identifier: serviceID("my-service"),
			title:      "my-service",
			spec: map[string]any{
				"name": "my-service", "namespace": mappingNamespace, "labels": map[string]any{"app": "my-app"}, "type": "ClusterIP",
				"clusterIPs":   []any{"10.96.0.10"},
				"ports":        []any{map[string]any{"name": "http", "protocol": "TCP", "port": 80, "targetPort": "http", "nodePort": 0}},
				"loadBalancer": []any{}, "externalIPs": []any{}, "externalName": "", "selector": map[string]any{"app": "my-app"},
			},
			extras: partOf("my-service"),
		},
		"load balancer service": {
			values:     serviceValues(loadBalancer, testAPIServer),
			identifier: serviceID("my-public-service"),
			title:      "my-public-service",
			spec: map[string]any{
				"name": "my-public-service", "namespace": mappingNamespace, "labels": map[string]any{}, "type": "LoadBalancer",
				"clusterIPs":   []any{"10.96.0.11"},
				"ports":        []any{map[string]any{"name": "", "protocol": "TCP", "port": 443, "targetPort": 8443, "nodePort": 30443}},
				"loadBalancer": []any{map[string]any{"ip": "203.0.113.20", "hostname": "lb.example.com"}},
				"externalIPs":  []any{"203.0.113.10"}, "externalName": "", "selector": map[string]any{},
			},
			extras: partOf("my-public-service"),
		},
		"external name service": {
			values:     serviceValues(externalName, testAPIServer),
			identifier: serviceID("my-external-service"),
			title:      "my-external-service",
			spec: map[string]any{
				"name": "my-external-service", "namespace": mappingNamespace, "labels": map[string]any{}, "type": "ExternalName",
				"clusterIPs": []any{}, "ports": []any{}, "loadBalancer": []any{}, "externalIPs": []any{},
				"externalName": "db.example.com", "selector": map[string]any{},
			},
			extras: partOf("my-external-service"),
		},
	})
}

func TestNetworkPoliciesMapping(t *testing.T) {
	t.Parallel()

	allowFrontend := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-policy", Labels: map[string]string{"team": "my-team"}},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "my-app"}},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From:  []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "my-frontend"}}}},
				Ports: []networkingv1.NetworkPolicyPort{{Port: portPtr(intstr.FromInt32(8080))}},
			}},
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8", Except: []string{"10.1.0.0/16"}}}},
			}},
		},
	}
	denyAll := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: mappingNamespace, Name: "my-default-deny"},
		Spec:       networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}},
	}

	policyID := func(name string) string { return k8sItemID(networkPolicyType, name) }

	assertK8sMapping(t, "networkpolicies", networkPolicyType, "k8snetworkpolicies", map[string]k8sRenderCase{
		"policy with ingress and egress rules": {
			values:     networkPolicyValues(allowFrontend, testAPIServer),
			identifier: policyID("my-policy"),
			title:      "my-policy",
			spec: map[string]any{
				"name": "my-policy", "namespace": mappingNamespace, "labels": map[string]any{"team": "my-team"},
				"podSelector": map[string]any{"matchLabels": map[string]any{"app": "my-app"}, "matchExpressions": []any{}},
				"policyTypes": []any{"Ingress", "Egress"},
				"ingress": []any{map[string]any{
					"from":  []any{map[string]any{"podSelector": map[string]any{"matchLabels": map[string]any{"app": "my-frontend"}, "matchExpressions": []any{}}}},
					"ports": []any{map[string]any{"protocol": "TCP", "port": 8080}},
				}},
				"egress": []any{map[string]any{
					"to":    []any{map[string]any{"ipBlock": map[string]any{"cidr": "10.0.0.0/8", "except": []any{"10.1.0.0/16"}}}},
					"ports": []any{},
				}},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sNetworkPolicy", policyID("my-policy"))},
		},
		"default deny policy": {
			values:     networkPolicyValues(denyAll, testAPIServer),
			identifier: policyID("my-default-deny"),
			title:      "my-default-deny",
			spec: map[string]any{
				"name": "my-default-deny", "namespace": mappingNamespace, "labels": map[string]any{},
				"podSelector": map[string]any{"matchLabels": map[string]any{}, "matchExpressions": []any{}},
				"policyTypes": []any{"Ingress", "Egress"}, "ingress": []any{}, "egress": []any{},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sNetworkPolicy", policyID("my-default-deny"))},
		},
	})
}

// mappingIngressRoute is a Traefik IngressRoute with two routes, one of them to a TraefikService.
const mappingIngressRoute = `{
  "apiVersion": "traefik.io/v1alpha1",
  "kind": "IngressRoute",
  "metadata": {"name": "my-route", "namespace": "my-namespace", "labels": {"app": "my-app"}},
  "spec": {
    "entryPoints": ["websecure"],
    "routes": [
      {
        "match": "Host(` + "`my-app.example.com`" + `) && PathPrefix(` + "`/api`" + `)",
        "services": [{"name": "my-service", "port": 80}],
        "middlewares": [{"name": "my-middleware", "namespace": "my-namespace"}]
      },
      {
        "match": "Host(` + "`my-app.example.com`" + `)",
        "services": [{"name": "my-weighted", "kind": "TraefikService", "namespace": "my-other-namespace", "port": "http"}]
      }
    ],
    "tls": {"secretName": "my-tls", "options": {"name": "my-tls-options"}}
  }
}`

func TestIngressRoutesMapping(t *testing.T) {
	t.Parallel()

	routeID := func(name string) string { return k8sItemID(ingressRouteType, name) }
	bare := `{"apiVersion": "traefik.io/v1alpha1", "kind": "IngressRoute", "metadata": {"name": "my-bare-route", "namespace": "my-namespace"}}`

	assertK8sMapping(t, "ingressroutes", ingressRouteType, "traefikingressroutes", map[string]k8sRenderCase{
		"route with tls": {
			values:     ingressRouteKind.objectValues(unstructuredObject(t, mappingIngressRoute), testAPIServer),
			identifier: routeID("my-route"),
			title:      "my-route",
			spec: map[string]any{
				"name": "my-route", "namespace": mappingNamespace, "labels": map[string]any{"app": "my-app"},
				"entryPoints": []any{"websecure"},
				"routes": []any{
					map[string]any{
						"match":       "Host(`my-app.example.com`) && PathPrefix(`/api`)",
						"services":    []any{map[string]any{"name": "my-service", "kind": "", "namespace": "", "port": 80}},
						"middlewares": []any{map[string]any{"name": "my-middleware", "namespace": mappingNamespace}},
					},
					map[string]any{
						"match":       "Host(`my-app.example.com`)",
						"services":    []any{map[string]any{"name": "my-weighted", "kind": "TraefikService", "namespace": "my-other-namespace", "port": "http"}},
						"middlewares": []any{},
					},
				},
				"tls": map[string]any{"secretName": "my-tls", "certResolver": "", "options": "my-tls-options"},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("TraefikIngressRoute", routeID("my-route"))},
		},
		"route without spec": {
			values:     ingressRouteKind.objectValues(unstructuredObject(t, bare), testAPIServer),
			identifier: routeID("my-bare-route"),
			title:      "my-bare-route",
			spec: map[string]any{
				"name": "my-bare-route", "namespace": mappingNamespace, "labels": map[string]any{},
				"entryPoints": []any{}, "routes": []any{}, "tls": map[string]any{},
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("TraefikIngressRoute", routeID("my-bare-route"))},
		},
	})
}

func TestCertificatesMapping(t *testing.T) {
	t.Parallel()

	ready := `{
  "apiVersion": "cert-manager.io/v1",
  "kind": "Certificate",
  "metadata": {"name": "my-certificate", "namespace": "my-namespace", "labels": {"app": "my-app"}},
  "spec": {"dnsNames": ["my-app.example.com"], "issuerRef": {"name": "my-issuer", "kind": "ClusterIssuer", "group": "cert-manager.io"}},
  "status": {
    "conditions": [{"type": "Ready", "status": "True", "reason": "Ready"}],
    "renewalTime": "2026-11-01T00:00:00Z",
    "notAfter": "2026-12-01T00:00:00Z"
  }
}`
	pending := `{"apiVersion": "cert-manager.io/v1", "kind": "Certificate", "metadata": {"name": "my-pending-certificate", "namespace": "my-namespace"}}`

	certificateID := func(name string) string { return k8sItemID(certificateType, name) }

	assertK8sMapping(t, "certificates", certificateType, "k8scertificates", map[string]k8sRenderCase{
		"ready certificate": {
			values:     certificateKind.objectValues(unstructuredObject(t, ready), testAPIServer),
			identifier: certificateID("my-certificate"),
			title:      "my-certificate",
			spec: map[string]any{
				"name": "my-certificate", "namespace": mappingNamespace, "labels": map[string]any{"app": "my-app"},
				"dnsNames":     []any{"my-app.example.com"},
				"issuer":       map[string]any{"name": "my-issuer", "kind": "ClusterIssuer", "group": "cert-manager.io"},
				"status":       "True",
				"statusReason": "Ready",
				"renewalTime":  "2026-11-01T00:00:00Z",
				"notAfter":     "2026-12-01T00:00:00Z",
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sCertificate", certificateID("my-certificate"))},
		},
		"certificate without spec and status": {
			values:     certificateKind.objectValues(unstructuredObject(t, pending), testAPIServer),
			identifier: certificateID("my-pending-certificate"),
			title:      "my-pending-certificate",
			spec: map[string]any{
				"name": "my-pending-certificate", "namespace": mappingNamespace, "labels": map[string]any{},
				"dnsNames":     []any{},
				"issuer":       map[string]any{"name": "", "kind": "", "group": ""},
				"status":       "Unknown",
				"statusReason": "",
				"renewalTime":  "",
				"notAfter":     "",
			},
			extras: []mapper.ExtraMappedData{partOfNamespace("K8sCertificate", certificateID("my-pending-certificate"))},
		},
	})
}
