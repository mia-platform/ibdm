// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestHandleErr(t *testing.T) {
	t.Parallel()

	errBoom := errors.New("boom")

	testCases := map[string]struct {
		err      error
		expected error
	}{
		"nil":                        {err: nil},
		"canceled":                   {err: context.Canceled},
		"wrapped canceled":           {err: fmt.Errorf("listing pods: %w", context.Canceled)},
		"joined cancellations":       {err: errors.Join(context.Canceled, fmt.Errorf("sending: %w", context.Canceled))},
		"deadline exceeded":          {err: context.DeadlineExceeded, expected: context.DeadlineExceeded},
		"wrapped deadline exceeded":  {err: fmt.Errorf("%w: listing pods: %w", ErrRetrievingAssets, context.DeadlineExceeded), expected: context.DeadlineExceeded},
		"joined deadline and cancel": {err: errors.Join(context.DeadlineExceeded, context.Canceled), expected: context.DeadlineExceeded},
		"joined failure and cancel":  {err: errors.Join(errBoom, context.Canceled), expected: errBoom},
		"other":                      {err: errBoom, expected: errBoom},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := handleErr(tc.err)
			if tc.expected == nil {
				assert.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrK8sSource)
			assert.ErrorIs(t, err, tc.expected)
		})
	}
}

func TestResolveClusterName(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		configured string
		apiServer  string
		expected   string
	}{
		"configured name wins":         {configured: "my-cluster", apiServer: "https://api.example.com", expected: "my-cluster"},
		"host without port":            {apiServer: "https://api.example.com", expected: "api.example.com"},
		"host with port":               {apiServer: "https://api.example.com:6443", expected: "api.example.com"},
		"unparsable falls back to raw": {apiServer: "https://%zz", expected: "%zz"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.expected, resolveClusterName(tc.configured, tc.apiServer))
		})
	}
}

const (
	testAPIServer   = "https://api.my-cluster.example.com:6443"
	testClusterName = "my-cluster"
)

// testFixedTime is the canonical fixed time used across all time-sensitive tests.
var testFixedTime = time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)

func setupFixedTime(t *testing.T) {
	t.Helper()
	originalTimeSource := timeSource
	t.Cleanup(func() { timeSource = originalTimeSource })
	timeSource = func() time.Time { return testFixedTime }
}

// newFakeSource creates a Source backed by the fake clientset preloaded with objects.
func newFakeSource(t *testing.T, objects ...runtime.Object) *Source {
	t.Helper()
	return &Source{
		apiServer:   testAPIServer,
		clusterName: testClusterName,
		clientset:   fake.NewClientset(objects...),
	}
}

// newHTTPSource creates a Source whose real clientset talks to an httptest server,
// so that query parameters such as the pagination continue token are observable.
func newHTTPSource(t *testing.T, handler http.Handler) *Source {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)

	return &Source{
		apiServer:   testAPIServer,
		clusterName: testClusterName,
		clientset:   clientset,
	}
}

// writeJSON writes body as a JSON response.
func writeJSON(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	require.NoError(t, json.NewEncoder(w).Encode(body))
}

func newNode(name string) corev1.Node {
	return corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func newNamespace(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

// collectData drains a closed results channel.
func collectData(results <-chan source.Data) []source.Data {
	var items []source.Data
	for d := range results {
		items = append(items, d)
	}
	return items
}
