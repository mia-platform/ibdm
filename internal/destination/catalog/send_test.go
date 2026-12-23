// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mia-platform/ibdm/internal/destination"
	"github.com/mia-platform/ibdm/internal/info"
)

func TestSendData(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		endpoint      string
		data          *destination.Data
		expectedBody  map[string]any
		expectedError error
	}{
		"successful send": {
			endpoint: "/valid-endpoint",
			data: &destination.Data{
				APIVersion: "v1",
				ItemFamily: "family",
				Name:       "test-data",
				Data: map[string]any{
					"key": "value",
				},
			},
			expectedBody: map[string]any{
				"apiVersion": "v1",
				"itemFamily": "family",
				"name":       "test-data",
				"operation":  "upsert",
				"data": map[string]any{
					"key": "value",
				},
			},
		},
		"failed send": {
			endpoint: "/invalid-endpoint",
			data: &destination.Data{
				APIVersion: "v1",
			},
			expectedError: &CatalogError{err: errors.New("error message")},
		},
		"unauthorized send": {
			endpoint: "/unauthorized-endpoint",
			data: &destination.Data{
				APIVersion: "v1",
			},
			expectedError: &CatalogError{err: errors.New("invalid credentials")},
		},
		"forbidden send": {
			endpoint: "/forbidden-endpoint",
			data: &destination.Data{
				APIVersion: "v1",
			},
			expectedError: &CatalogError{err: errors.New("insufficient permissions")},
		},
		"not found send": {
			endpoint: "/not-found-endpoint",
			data: &destination.Data{
				APIVersion: "v1",
			},
			expectedError: &CatalogError{err: errors.New("integration registration not found")},
		},
		"invalid error response": {
			endpoint: "/invalid-error-response",
			data: &destination.Data{
				APIVersion: "v1",
			},
			expectedError: &CatalogError{err: errors.New("unexpected error")},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Body != nil {
					defer r.Body.Close()
				}

				if r.Method != http.MethodPost {
					http.Error(w, "invalid method", http.StatusMethodNotAllowed)
					return
				}

				// check headers
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Equal(t, info.AppName+"/"+info.Version, r.Header.Get("User-Agent"))
				// with no authentication configured the destination must not send an
				// Authorization header (unauthenticated fallback).
				assert.Empty(t, r.Header.Get("Authorization"))

				switch r.RequestURI {
				case "/valid-endpoint":
					decodedBody := make(map[string]any)
					decoder := json.NewDecoder(r.Body)
					err := decoder.Decode(&decodedBody)
					assert.NoError(t, err)
					assert.Equal(t, tc.expectedBody, decodedBody)
					w.WriteHeader(http.StatusNoContent)
					return
				case "/not-found-endpoint":
					http.NotFound(w, r)
				case "/invalid-error-response":
					http.Error(w, "unexpected error", http.StatusBadGateway)
				case "/unauthorized-endpoint":
					http.Error(w, "unauthorized", http.StatusUnauthorized)
				case "/forbidden-endpoint":
					http.Error(w, "forbidden", http.StatusForbidden)
				default:
					errCode := http.StatusInternalServerError
					w.WriteHeader(errCode)

					encoder := json.NewEncoder(w)
					err := encoder.Encode(map[string]any{
						"statusCode": errCode,
						"error":      http.StatusText(errCode),
						"message":    "error message",
					})
					assert.NoError(t, err)
					return
				}
			}))
			defer testServer.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
			defer cancel()

			dest := &catalogDestination{
				CatalogEndpoint: testServer.URL + tc.endpoint,
			}

			err := dest.SendData(ctx, tc.data)
			if tc.expectedError != nil {
				assert.ErrorIs(t, err, tc.expectedError)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestDeleteData(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		endpoint      string
		data          *destination.Data
		expectedBody  map[string]any
		expectedError error
	}{
		"successful delete": {
			endpoint: "/valid-endpoint",
			data: &destination.Data{
				APIVersion: "v1",
				ItemFamily: "family",
				Name:       "test-data",
			},
			expectedBody: map[string]any{
				"apiVersion": "v1",
				"itemFamily": "family",
				"name":       "test-data",
				"operation":  "delete",
			},
		},
		"failed delete": {
			endpoint: "/invalid-endpoint",
			data: &destination.Data{
				APIVersion: "v1",
			},
			expectedError: &CatalogError{err: errors.New("error message")},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Body != nil {
					defer r.Body.Close()
				}

				if r.Method != http.MethodPost {
					http.Error(w, "invalid method", http.StatusMethodNotAllowed)
					return
				}

				// check headers
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Equal(t, info.AppName+"/"+info.Version, r.Header.Get("User-Agent"))

				switch r.RequestURI {
				case "/valid-endpoint":
					decodedBody := make(map[string]any)
					decoder := json.NewDecoder(r.Body)
					err := decoder.Decode(&decodedBody)
					assert.NoError(t, err)
					assert.Equal(t, tc.expectedBody, decodedBody)
					w.WriteHeader(http.StatusNoContent)
					return
				default:
					errCode := http.StatusInternalServerError
					w.WriteHeader(errCode)

					encoder := json.NewEncoder(w)
					err := encoder.Encode(map[string]any{
						"statusCode": errCode,
						"error":      http.StatusText(errCode),
						"message":    "error message",
					})
					assert.NoError(t, err)
					return
				}
			}))
			defer testServer.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
			defer cancel()

			dest := &catalogDestination{
				CatalogEndpoint: testServer.URL + tc.endpoint,
			}

			err := dest.DeleteData(ctx, tc.data)
			if tc.expectedError != nil {
				assert.ErrorIs(t, err, tc.expectedError)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestContextCancelled(t *testing.T) {
	t.Parallel()

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	dest := &catalogDestination{
		CatalogEndpoint: testServer.URL,
	}

	err := dest.SendData(ctx, &destination.Data{})
	assert.NoError(t, err)
}
