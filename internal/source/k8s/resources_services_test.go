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
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/mia-platform/ibdm/internal/source"
)

func syncOneService(t *testing.T, service *corev1.Service) map[string]any {
	t.Helper()
	results := make(chan source.Data, 2)
	require.NoError(t, newFakeSource(t, service).syncServices(t.Context(), results))
	close(results)

	items := collectData(results)
	require.Len(t, items, 1)
	return items[0].Values
}

func TestSyncServicesEnvelope(t *testing.T) {
	setupFixedTime(t)

	s := newFakeSource(t,
		newService("team-a", "web", map[string]string{"app": "web"}, corev1.ServiceSpec{}),
		newService("team-b", "web", nil, corev1.ServiceSpec{}),
	)
	results := make(chan source.Data, 5)

	require.NoError(t, s.syncServices(t.Context(), results))
	close(results)

	items := collectData(results)
	require.Len(t, items, 2)
	byNamespace := map[any]map[string]any{}
	for _, item := range items {
		assert.Equal(t, serviceType, item.Type)
		assert.Equal(t, source.DataOperationUpsert, item.Operation)
		assert.Equal(t, testFixedTime, item.Time)
		assert.Equal(t, testAPIServer, item.Values["apiServer"])
		byNamespace[item.Values["namespace"]] = item.Values
	}
	require.Contains(t, byNamespace, "team-a")
	require.Contains(t, byNamespace, "team-b")
	assert.Equal(t, "web", byNamespace["team-a"]["name"])
	assert.Equal(t, map[string]string{"app": "web"}, byNamespace["team-a"]["labels"])
	assert.Equal(t, map[string]string{}, byNamespace["team-b"]["labels"])
}

func TestSyncServicesValues(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		service *corev1.Service
		expect  map[string]any
	}{
		"empty spec uses defaults and never nil": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{}),
			expect: map[string]any{
				"type":         "ClusterIP",
				"clusterIPs":   []string{},
				"ports":        []map[string]any{},
				"loadBalancer": []map[string]any{},
				"externalIPs":  []string{},
				"externalName": "",
				"selector":     map[string]string{},
			},
		},
		"clusterip with clusterIP fallback and port defaults": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{
				Type:      corev1.ServiceTypeClusterIP,
				ClusterIP: "10.0.0.10",
				Selector:  map[string]string{"app": "web"},
				Ports:     []corev1.ServicePort{{Name: "http", Port: 80}},
			}),
			expect: map[string]any{
				"type":       "ClusterIP",
				"clusterIPs": []string{"10.0.0.10"},
				"selector":   map[string]string{"app": "web"},
				"ports": []map[string]any{
					{"name": "http", "protocol": "TCP", "port": 80, "targetPort": 80, "nodePort": 0},
				},
			},
		},
		"clusterIPs preferred over clusterIP": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{
				ClusterIP:  "10.0.0.10",
				ClusterIPs: []string{"10.0.0.10", "fd00::10"},
			}),
			expect: map[string]any{"clusterIPs": []string{"10.0.0.10", "fd00::10"}},
		},
		"headless keeps None": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{ClusterIP: "None", ClusterIPs: []string{"None"}}),
			expect:  map[string]any{"clusterIPs": []string{"None"}, "type": "ClusterIP"},
		},
		"headless None from clusterIP only": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{ClusterIP: "None"}),
			expect:  map[string]any{"clusterIPs": []string{"None"}},
		},
		"nodeport with int and named target ports": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{
				Type: corev1.ServiceTypeNodePort,
				Ports: []corev1.ServicePort{
					{Name: "http", Protocol: corev1.ProtocolTCP, Port: 80, TargetPort: intstr.FromInt32(8080), NodePort: 30080},
					{Name: "dns", Protocol: corev1.ProtocolUDP, Port: 53, TargetPort: intstr.FromString("dns-udp"), NodePort: 30053},
					{Name: "unset", Port: 9000, TargetPort: intstr.FromString("")},
				},
			}),
			expect: map[string]any{
				"type": "NodePort",
				"ports": []map[string]any{
					{"name": "http", "protocol": "TCP", "port": 80, "targetPort": 8080, "nodePort": 30080},
					{"name": "dns", "protocol": "UDP", "port": 53, "targetPort": "dns-udp", "nodePort": 30053},
					{"name": "unset", "protocol": "TCP", "port": 9000, "targetPort": 9000, "nodePort": 0},
				},
			},
		},
		"externalname": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{
				Type:         corev1.ServiceTypeExternalName,
				ExternalName: "db.example.com",
			}),
			expect: map[string]any{"type": "ExternalName", "externalName": "db.example.com", "clusterIPs": []string{}},
		},
		"external ips": {
			service: newService("ns", "svc", nil, corev1.ServiceSpec{ExternalIPs: []string{"192.0.2.10"}}),
			expect:  map[string]any{"externalIPs": []string{"192.0.2.10"}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			values := syncOneService(t, tc.service)
			for key, expected := range tc.expect {
				assert.Equal(t, expected, values[key], key)
			}
			// never nil, whatever the case
			assert.NotNil(t, values["labels"])
			assert.NotNil(t, values["clusterIPs"])
			assert.NotNil(t, values["ports"])
			assert.NotNil(t, values["loadBalancer"])
			assert.NotNil(t, values["externalIPs"])
			assert.NotNil(t, values["selector"])
		})
	}
}

func TestSyncServicesLoadBalancer(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		ingress []corev1.LoadBalancerIngress
		expect  []map[string]any
	}{
		"ip":       {ingress: []corev1.LoadBalancerIngress{{IP: "203.0.113.5"}}, expect: []map[string]any{{"ip": "203.0.113.5", "hostname": ""}}},
		"hostname": {ingress: []corev1.LoadBalancerIngress{{Hostname: "lb.example.com"}}, expect: []map[string]any{{"ip": "", "hostname": "lb.example.com"}}},
		"pending":  {expect: []map[string]any{}},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			service := newService("ns", "lb", nil, corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer})
			service.Status.LoadBalancer.Ingress = tc.ingress

			values := syncOneService(t, service)
			assert.Equal(t, "LoadBalancer", values["type"])
			assert.Equal(t, tc.expect, values["loadBalancer"])
		})
	}
}

func TestSyncServicesEmpty(t *testing.T) {
	t.Parallel()

	results := make(chan source.Data, 1)
	require.NoError(t, newFakeSource(t).syncServices(t.Context(), results))
	assert.Empty(t, results)
}

func TestSyncServicesPagination(t *testing.T) {
	setupFixedTime(t)

	var limits []string
	s := newHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/services", r.URL.Path)
		limits = append(limits, r.URL.Query().Get("limit"))
		if r.URL.Query().Get("continue") == "" {
			writeJSON(t, w, corev1.ServiceList{
				ListMeta: metav1.ListMeta{Continue: "page-2"},
				Items:    []corev1.Service{*newService("team-a", "one", nil, corev1.ServiceSpec{})},
			})
			return
		}
		assert.Equal(t, "page-2", r.URL.Query().Get("continue"))
		writeJSON(t, w, corev1.ServiceList{Items: []corev1.Service{*newService("team-b", "two", nil, corev1.ServiceSpec{})}})
	}))
	results := make(chan source.Data, 5)

	require.NoError(t, s.syncServices(t.Context(), results))
	close(results)

	assert.Len(t, collectData(results), 2)
	assert.Equal(t, []string{"500", "500"}, limits)
}

func TestSyncServicesListError(t *testing.T) {
	t.Parallel()

	s := newHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	require.ErrorIs(t, s.syncServices(t.Context(), make(chan source.Data, 1)), ErrRetrievingAssets)
}

func TestSyncServicesContextCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	s := newFakeSource(t, newService("team-a", "web", nil, corev1.ServiceSpec{}))
	require.ErrorIs(t, s.syncServices(ctx, make(chan source.Data)), context.Canceled)
}

func TestSyncServicesCanceledWhileSending(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	s := newFakeSource(t, newService("team-a", "web", nil, corev1.ServiceSpec{}))

	done := make(chan error, 1)
	go func() { done <- s.syncServices(ctx, make(chan source.Data)) }()
	cancel()

	require.ErrorIs(t, <-done, context.Canceled)
}

func TestStartSyncProcessServiceDispatchOrder(t *testing.T) {
	setupFixedTime(t)

	pod := testPodSpec(nil, nil)
	s := newFakeSource(t,
		newNamespace("team-a", nil),
		newDeployment("team-a", "web", nil, nil, pod),
		newService("team-a", "web", nil, corev1.ServiceSpec{}),
	)
	results := make(chan source.Data, 10)

	types := map[string]source.MappingExtras{serviceType: {}, deploymentType: {}, namespaceType: {}, "unknown": {}}
	require.NoError(t, s.StartSyncProcess(t.Context(), types, results))
	close(results)

	items := collectData(results)
	gotTypes := make([]string, 0, len(items))
	for _, item := range items {
		gotTypes = append(gotTypes, item.Type)
	}
	assert.Equal(t, []string{namespaceType, deploymentType, serviceType}, gotTypes)
}

func TestStartSyncProcessServiceErrorIsolation(t *testing.T) {
	setupFixedTime(t)

	// services are forbidden, namespaces are still served.
	s := newHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/namespaces" {
			writeJSON(t, w, corev1.NamespaceList{Items: []corev1.Namespace{*newNamespace("team-a", nil)}})
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	results := make(chan source.Data, 10)

	err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{namespaceType: {}, serviceType: {}}, results)
	require.ErrorIs(t, err, ErrK8sSource)
	require.ErrorIs(t, err, ErrRetrievingAssets)
	close(results)

	items := collectData(results)
	require.Len(t, items, 1)
	assert.Equal(t, namespaceType, items[0].Type)
}
