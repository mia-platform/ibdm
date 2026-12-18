// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartSyncProcessCRDs(t *testing.T) {
	setupFixedTime(t)

	route := newIngressRouteObject("team-a", "web", nil, nil)
	cert := newCertificateObject("team-a", nil, nil)

	testCases := map[string]struct {
		served []*metav1.APIResourceList
		types  map[string]source.MappingExtras
		expect []string
	}{
		"both in order": {
			served: allServed(),
			types:  map[string]source.MappingExtras{certificateType: {}, ingressRouteType: {}, namespaceType: {}},
			expect: []string{namespaceType, ingressRouteType, certificateType},
		},
		"traefik not installed does not affect others": {
			served: []*metav1.APIResourceList{serverResources("cert-manager.io/v1", certificatesRes)},
			types:  map[string]source.MappingExtras{certificateType: {}, ingressRouteType: {}, namespaceType: {}},
			expect: []string{namespaceType, certificateType},
		},
		"nothing installed": {
			types:  map[string]source.MappingExtras{certificateType: {}, ingressRouteType: {}, namespaceType: {}},
			expect: []string{namespaceType},
		},
		"unknown types skipped": {
			served: allServed(),
			types:  map[string]source.MappingExtras{"helmrelease": {}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			s := newCRDSource(t, tc.served, route, cert)
			s.clientset = withNamespace(t, s.clientset)
			results := make(chan source.Data, 10)

			require.NoError(t, s.StartSyncProcess(t.Context(), tc.types, results))
			close(results)

			got := make([]string, 0, len(tc.expect))
			for _, item := range collectData(results) {
				got = append(got, item.Type)
			}
			assert.ElementsMatch(t, tc.expect, got)
			if len(tc.expect) > 1 {
				assert.Equal(t, tc.expect, got)
			}
		})
	}
}

// withNamespace adds one namespace to the fake clientset, keeping its fake discovery.
func withNamespace(t *testing.T, clientset kubernetes.Interface) kubernetes.Interface {
	t.Helper()
	_, err := clientset.CoreV1().Namespaces().Create(t.Context(), newNamespace("team-a", nil), metav1.CreateOptions{})
	require.NoError(t, err)
	return clientset
}

func TestStartSyncProcessCRDErrorIsolation(t *testing.T) {
	setupFixedTime(t)

	t.Run("list error on one type", func(t *testing.T) {
		route := newIngressRouteObject("team-a", "web", nil, nil)
		cert := newCertificateObject("team-a", nil, nil)
		s := newCRDSource(t, allServed(), route, cert)
		fakeDyn, ok := s.dynamic.(*dynamicfake.FakeDynamicClient)
		require.True(t, ok)
		fakeDyn.PrependReactor("list", ingressRoutesRes, func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("forbidden")
		})

		results := make(chan source.Data, 10)
		err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{ingressRouteType: {}, certificateType: {}}, results)
		require.ErrorIs(t, err, ErrK8sSource)
		require.ErrorIs(t, err, ErrRetrievingAssets)
		close(results)

		items := collectData(results)
		require.Len(t, items, 1)
		assert.Equal(t, certificateType, items[0].Type)
	})

	t.Run("discovery error", func(t *testing.T) {
		s := newCRDSource(t, allServed(), newCertificateObject("team-a", nil, nil))
		discovery, ok := s.clientset.Discovery().(*fakediscovery.FakeDiscovery)
		require.True(t, ok)
		discovery.PrependReactor("get", "group", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("discovery down")
		})

		results := make(chan source.Data, 10)
		err := s.StartSyncProcess(t.Context(), map[string]source.MappingExtras{ingressRouteType: {}, certificateType: {}}, results)
		require.ErrorIs(t, err, ErrRetrievingAssets)
		close(results)
		assert.Empty(t, collectData(results))
	})

	t.Run("group version discovery error", func(t *testing.T) {
		s := newCRDSource(t, allServed())
		discovery, ok := s.clientset.Discovery().(*fakediscovery.FakeDiscovery)
		require.True(t, ok)
		discovery.PrependReactor("get", "resource", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("boom")
		})

		_, err := syncOne(t, (*Source).syncCertificates, s)
		require.ErrorIs(t, err, ErrRetrievingAssets)
	})
}

func TestSyncCRDContextCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	s := newCRDSource(t, allServed(), newCertificateObject("team-a", nil, nil))
	require.ErrorIs(t, s.syncCertificates(ctx, make(chan source.Data, 1)), context.Canceled)
}

func TestSyncCRDCanceledWhileSending(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	s := newCRDSource(t, allServed(), newCertificateObject("team-a", nil, nil))

	done := make(chan error, 1)
	go func() { done <- s.syncCertificates(ctx, make(chan source.Data)) }()
	cancel()

	require.ErrorIs(t, <-done, context.Canceled)
}

// newCRDHTTPSource creates a Source whose real clientset and dynamic client talk to an httptest server.
func newCRDHTTPSource(t *testing.T, handler http.Handler) *Source {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	config := &rest.Config{Host: server.URL}
	clientset, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	dynamicClient, err := dynamic.NewForConfig(config)
	require.NoError(t, err)

	return &Source{apiServer: testAPIServer, clusterName: testClusterName, clientset: clientset, dynamic: dynamicClient}
}

func TestSyncCRDPagination(t *testing.T) {
	setupFixedTime(t)

	var continues []string
	s := newCRDHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis":
			writeJSON(t, w, metav1.APIGroupList{
				TypeMeta: metav1.TypeMeta{Kind: "APIGroupList", APIVersion: "v1"},
				Groups: []metav1.APIGroup{{
					Name:             certManagerGroup,
					Versions:         []metav1.GroupVersionForDiscovery{{GroupVersion: "cert-manager.io/v1", Version: "v1"}},
					PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "cert-manager.io/v1", Version: "v1"},
				}},
			})
		case "/apis/cert-manager.io/v1":
			writeJSON(t, w, serverResources("cert-manager.io/v1", certificatesRes))
		case "/apis/cert-manager.io/v1/certificates":
			continues = append(continues, r.URL.Query().Get("continue"))
			assert.Equal(t, "500", r.URL.Query().Get("limit"))
			item := func(name string) map[string]any {
				return map[string]any{"metadata": map[string]any{"name": name, "namespace": "team-a"}}
			}
			if r.URL.Query().Get("continue") == "" {
				writeJSON(t, w, map[string]any{
					"apiVersion": "cert-manager.io/v1", "kind": "CertificateList",
					"metadata": map[string]any{"continue": "page-2"},
					"items":    []any{item("first")},
				})
				return
			}
			writeJSON(t, w, map[string]any{
				"apiVersion": "cert-manager.io/v1", "kind": "CertificateList",
				"metadata": map[string]any{},
				"items":    []any{item("second")},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	items, err := syncOne(t, (*Source).syncCertificates, s)
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, "first", items[0].Values["name"])
	assert.Equal(t, "second", items[1].Values["name"])
	assert.Equal(t, []string{"", "page-2"}, continues)
}

func TestSyncCRDDiscoveryHTTP(t *testing.T) {
	t.Parallel()

	s := newCRDHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apis" {
			writeJSON(t, w, metav1.APIGroupList{Groups: []metav1.APIGroup{}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))

	// no group served: skipped
	items, err := syncOne(t, (*Source).syncCertificates, s)
	require.NoError(t, err)
	assert.Empty(t, items)

	// discovery failing on the groups endpoint is a real error
	broken := newCRDHTTPSource(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	_, err = syncOne(t, (*Source).syncCertificates, broken)
	require.ErrorIs(t, err, ErrRetrievingAssets)
}
