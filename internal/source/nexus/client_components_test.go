// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/urlpath"
)

func TestListComponentsPage(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		handler           http.HandlerFunc
		repository        string
		continuationToken string
		expectErr         bool
		expectItemCount   int
		expectNextToken   string
	}{
		"first page with continuation": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/service/rest/v1/components", r.URL.Path)
				require.Equal(t, "maven-central", r.URL.Query().Get("repository"))
				require.Empty(t, r.URL.Query().Get("continuationToken"))

				w.Header().Set("Content-Type", "application/json")
				token := "next-page-token"
				page := componentsPageResponse{
					Items: []map[string]any{
						{"id": "comp1", "name": "commons-lang3", "version": "3.14.0", "repository": "maven-central", "format": "maven2"},
					},
					ContinuationToken: &token,
				}
				require.NoError(t, json.NewEncoder(w).Encode(page))
			},
			repository:      "maven-central",
			expectItemCount: 1,
			expectNextToken: "next-page-token",
		},
		"last page without continuation": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				page := componentsPageResponse{
					Items:             []map[string]any{{"id": "comp2", "name": "guava", "version": "33.0"}},
					ContinuationToken: nil,
				}
				require.NoError(t, json.NewEncoder(w).Encode(page))
			},
			repository:      "maven-central",
			expectItemCount: 1,
		},
		"page with continuation token in request": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "abc123", r.URL.Query().Get("continuationToken"))
				w.Header().Set("Content-Type", "application/json")
				page := componentsPageResponse{
					Items:             []map[string]any{{"id": "comp3"}},
					ContinuationToken: nil,
				}
				require.NoError(t, json.NewEncoder(w).Encode(page))
			},
			repository:        "maven-central",
			continuationToken: "abc123",
			expectItemCount:   1,
		},
		"server error": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, err := w.Write([]byte("server error"))
				require.NoError(t, err)
			},
			repository: "maven-central",
			expectErr:  true,
		},
		"forbidden": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, err := w.Write([]byte("insufficient permissions"))
				require.NoError(t, err)
			},
			repository: "maven-central",
			expectErr:  true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := testClient(t, tc.handler)

			page, err := c.listComponentsPage(t.Context(), tc.repository, tc.continuationToken)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Len(t, page.Items, tc.expectItemCount)
			if tc.expectNextToken != "" {
				require.NotNil(t, page.ContinuationToken)
				assert.Equal(t, tc.expectNextToken, *page.ContinuationToken)
			} else {
				assert.Nil(t, page.ContinuationToken)
			}
		})
	}
}

func TestListComponentsPagination(t *testing.T) {
	t.Parallel()

	pageCount := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch pageCount {
		case 0:
			require.Empty(t, r.URL.Query().Get("continuationToken"))
			token := "page2"
			page := componentsPageResponse{
				Items:             []map[string]any{{"id": "comp1"}},
				ContinuationToken: &token,
			}
			require.NoError(t, json.NewEncoder(w).Encode(page))
		case 1:
			require.Equal(t, "page2", r.URL.Query().Get("continuationToken"))
			token := "page3"
			page := componentsPageResponse{
				Items:             []map[string]any{{"id": "comp2"}},
				ContinuationToken: &token,
			}
			require.NoError(t, json.NewEncoder(w).Encode(page))
		case 2:
			require.Equal(t, "page3", r.URL.Query().Get("continuationToken"))
			page := componentsPageResponse{
				Items:             []map[string]any{{"id": "comp3"}},
				ContinuationToken: nil,
			}
			require.NoError(t, json.NewEncoder(w).Encode(page))
		default:
			t.Fatal("unexpected page request")
		}

		pageCount++
	})

	c := testClient(t, handler)

	var allItems []map[string]any
	continuationToken := ""
	for {
		page, err := c.listComponentsPage(t.Context(), "maven-central", continuationToken)
		require.NoError(t, err)
		allItems = append(allItems, page.Items...)

		if page.ContinuationToken == nil || *page.ContinuationToken == "" {
			break
		}
		continuationToken = *page.ContinuationToken
	}

	assert.Len(t, allItems, 3)
	assert.Equal(t, "comp1", allItems[0]["id"])
	assert.Equal(t, "comp2", allItems[1]["id"])
	assert.Equal(t, "comp3", allItems[2]["id"])
}

func TestGetComponentPathSegments(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		componentID  string
		expectedPath string
		expectedErr  error
	}{
		"component id is the last segment": {
			componentID:  "bWF2ZW4tcmVsZWFzZXM6MTIz",
			expectedPath: "/service/rest/v1/components/bWF2ZW4tcmVsZWFzZXM6MTIz",
		},
		"parent reference with slash stays in its segment": {
			componentID:  "../../v1/security/users",
			expectedPath: "/service/rest/v1/components/..%2F..%2Fv1%2Fsecurity%2Fusers",
		},
		"escaped parent reference is sent literally": {
			componentID:  "%2e%2e",
			expectedPath: "/service/rest/v1/components/%252e%252e",
		},
		"parent segment is rejected before any request": {
			componentID: "..",
			expectedErr: urlpath.ErrInvalidSegment,
		},
		"empty id is rejected before any request": {
			componentID: "",
			expectedErr: urlpath.ErrInvalidSegment,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var requests atomic.Int32
			var receivedPath atomic.Value
			c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				receivedPath.Store(r.URL.EscapedPath())
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write([]byte(`{"id":"my-component"}`))
				assert.NoError(t, err)
			}))

			_, err := c.getComponent(t.Context(), tc.componentID)
			if tc.expectedErr != nil {
				require.ErrorIs(t, err, tc.expectedErr)
				assert.Zero(t, requests.Load())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectedPath, receivedPath.Load())
		})
	}
}
