// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/destination"
)

const testTenantID = "019f1cb8-0000-7000-8000-000000000001"

func TestACLContextHeaderValue(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		context      ACLContext
		expected     string
		expectedJSON string
	}{
		"organization and tenant": {
			context:      ACLContext{Organization: "my-org", Tenant: "my-tenant"},
			expected:     "eyJvcmdhbml6YXRpb24iOiJteS1vcmciLCJ0ZW5hbnQiOiJteS10ZW5hbnQifQ",
			expectedJSON: `{"organization":"my-org","tenant":"my-tenant"}`,
		},
		"organization only": {
			context:      ACLContext{Organization: "my-org"},
			expectedJSON: `{"organization":"my-org"}`,
		},
		"tenant only": {
			context:      ACLContext{Tenant: testTenantID},
			expected:     "eyJ0ZW5hbnQiOiIwMTlmMWNiOC0wMDAwLTcwMDAtODAwMC0wMDAwMDAwMDAwMDEifQ",
			expectedJSON: `{"tenant":"` + testTenantID + `"}`,
		},
		"names that need escaping": {
			context:      ACLContext{Organization: `my "quoted" org & <co>`, Tenant: "my-tenant-é"},
			expectedJSON: `{"organization":"my \"quoted\" org & <co>","tenant":"my-tenant-é"}`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			value, err := tc.context.headerValue()
			require.NoError(t, err)
			if tc.expected != "" {
				assert.Equal(t, tc.expected, value)
			}
			assert.NotContains(t, value, "=", "the value has no padding")

			decoded, err := base64.RawURLEncoding.DecodeString(value)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedJSON, string(decoded))
		})
	}
}

func TestACLContextHeaderIsSentWithEveryItem(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		context  *ACLContext
		expected []string
	}{
		"with a tenant selector": {
			context:  &ACLContext{Organization: "my-org", Tenant: "my-tenant"},
			expected: []string{"eyJvcmdhbml6YXRpb24iOiJteS1vcmciLCJ0ZW5hbnQiOiJteS10ZW5hbnQifQ"},
		},
		"without a tenant selector": {},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				mu       sync.Mutex
				received [][]string
			)
			testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				received = append(received, r.Header.Values(aclContextHeader))
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer testServer.Close()

			dest, err := NewDestination(Config{Endpoint: testServer.URL, ACLContext: tc.context, Auth: Auth{Method: AuthMethodNone}})
			require.NoError(t, err)

			item := &destination.Data{APIVersion: "v1", ItemFamily: "family", Name: "my-item"}
			require.NoError(t, dest.SendData(t.Context(), item))
			require.NoError(t, dest.DeleteData(t.Context(), item))

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, [][]string{tc.expected, tc.expected}, received)
		})
	}
}
