// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jenkins

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/source"
)

func TestStartSyncProcessIsolatesFailures(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		overrides     map[string]fakeResponse
		types         []string
		expectedTypes map[string]int
		expectedError string
	}{
		"root listing fails": {
			overrides:     map[string]fakeResponse{rootListingPath + "?tree=" + containerTree: failingResponse},
			types:         []string{instanceType, folderType, workflowType, credentialType, pluginType},
			expectedTypes: map[string]int{instanceType: 1, pluginType: 2},
			expectedError: "folder tree",
		},
		"plugins forbidden": {
			overrides:     map[string]fakeResponse{pluginManagerAPIPath: {status: http.StatusForbidden}},
			types:         []string{instanceType, folderType, pluginType},
			expectedTypes: map[string]int{instanceType: 1, folderType: 2},
		},
		"plugins fail": {
			overrides:     map[string]fakeResponse{pluginManagerAPIPath: failingResponse},
			types:         []string{instanceType, folderType, pluginType},
			expectedTypes: map[string]int{instanceType: 1, folderType: 2},
			expectedError: "plugins",
		},
		"instance fails": {
			overrides:     map[string]fakeResponse{rootListingPath + "?tree=" + instanceTree: failingResponse},
			types:         []string{instanceType, folderType},
			expectedTypes: map[string]int{folderType: 2},
			expectedError: "instance",
		},
		"system credentials store fails": {
			overrides:     map[string]fakeResponse{systemStoreAPIPath: failingResponse},
			types:         []string{credentialType, sharedLibraryType},
			expectedTypes: map[string]int{credentialType: 1, sharedLibraryType: 2},
			expectedError: "system credentials store",
		},
		"folder credentials store fails": {
			overrides:     map[string]fakeResponse{myTeamStoreAPIPath: failingResponse},
			types:         []string{credentialType},
			expectedTypes: map[string]int{credentialType: 1},
		},
		"folder listing fails": {
			overrides:     map[string]fakeResponse{myTeamListingPath: failingResponse},
			types:         []string{folderType, multibranchType, workflowType},
			expectedTypes: map[string]int{folderType: 2, multibranchType: 1, workflowType: 1},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			data, _, err := runSync(t, withRoutes(fixtureRoutes(), tc.overrides), tc.types...)
			if tc.expectedError != "" {
				require.ErrorIs(t, err, ErrJenkinsSource)
				assert.ErrorContains(t, err, tc.expectedError)
			} else {
				require.NoError(t, err)
			}

			counts := make(map[string]int)
			for _, d := range data {
				counts[d.Type]++
			}
			assert.Equal(t, tc.expectedTypes, counts)
		})
	}
}

func TestStartSyncProcessReturnsClientTimeouts(t *testing.T) {
	t.Parallel()

	const clientTimeout = 50 * time.Millisecond

	fake := newFakeJenkins(withRoutes(fixtureRoutes(), map[string]fakeResponse{pluginManagerAPIPath: failingResponse}))
	slowInstance := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == rootListingPath && r.URL.Query().Get(treeQueryParam) == instanceTree {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * clientTimeout):
			}
		}
		fake.ServeHTTP(w, r)
	})
	src := newTestSource(t, slowInstance)
	src.client.httpClient.Timeout = clientTimeout

	results := make(chan source.Data, 100)
	err := src.StartSyncProcess(t.Context(), map[string]source.MappingExtras{instanceType: {}, folderType: {}, pluginType: {}}, results)
	close(results)

	require.ErrorIs(t, err, ErrJenkinsSource)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "instance")
	assert.ErrorContains(t, err, "plugins")

	counts := make(map[string]int)
	for _, d := range collectData(t, results) {
		counts[d.Type]++
	}
	assert.Equal(t, map[string]int{folderType: 2}, counts)
}

func TestStartSyncProcessStopsOnCanceledContext(t *testing.T) {
	t.Parallel()

	fake := newFakeJenkins(fixtureRoutes())
	src := newTestSource(t, fake)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	typesToSync := make(map[string]source.MappingExtras)
	for _, dataType := range allTypes {
		typesToSync[dataType] = source.MappingExtras{}
	}

	results := make(chan source.Data)
	require.NoError(t, src.StartSyncProcess(ctx, typesToSync, results))
}

func TestStartSyncProcessStopsWhenResultsAreNotConsumed(t *testing.T) {
	t.Parallel()

	fake := newFakeJenkins(fixtureRoutes())
	src := newTestSource(t, fake)

	ctx, cancel := context.WithCancel(t.Context())
	results := make(chan source.Data)
	done := make(chan error)
	go func() {
		done <- src.StartSyncProcess(ctx, map[string]source.MappingExtras{folderType: {}, credentialType: {}, pluginType: {}}, results)
	}()

	first := <-results
	assert.Equal(t, folderType, first.Type)
	cancel()

	require.NoError(t, <-done)
}
