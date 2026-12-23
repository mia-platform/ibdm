// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package nexus

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
)

// contextPathServer returns a Nexus instance served under the /nexus context path, with one
// docker component. A request outside the context path fails the test.
func contextPathServer(t *testing.T) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("/nexus/service/rest/v1/repositories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "docker-hosted", "format": "docker", "type": "hosted"}})
	})
	mux.HandleFunc("/nexus/service/rest/v1/components", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(componentsPageResponse{Items: []map[string]any{{
			"id":         "comp1",
			"repository": "docker-hosted",
			"format":     "docker",
			"name":       "my-image",
			"version":    "1.0.0",
			"assets":     []any{map[string]any{"id": "asset1", "path": "v2/my-image/manifests/1.0.0"}},
		}}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		assert.Fail(t, "request outside the context path", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// syncedHosts runs a sync of the docker images of src and returns the host every item carries.
func syncedHosts(t *testing.T, src *Source) []any {
	t.Helper()

	ch := make(chan source.Data, 10)
	var data []source.Data
	done := make(chan struct{})
	go func() {
		defer close(done)
		data = collectData(t, ch)
	}()

	err := src.StartSyncProcess(t.Context(), map[string]source.MappingExtras{dockerImageType: {}}, ch)
	close(ch)
	<-done
	require.NoError(t, err)

	hosts := make([]any, 0, len(data))
	for _, d := range data {
		hosts = append(hosts, d.Values["host"])
	}
	return hosts
}

func TestContextPathKeptInItems(t *testing.T) {
	t.Parallel()

	server := contextPathServer(t)
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	expectedHost := serverURL.Host + "/nexus"

	cfg := testConfig(t)
	cfg.Connection.Parameters.URL = server.URL + "/nexus/"
	require.NoError(t, cfg.Validate(settings.ModeSync))
	src, err := NewSource(cfg)
	require.NoError(t, err)

	assert.Equal(t, expectedHost, src.api.URLHost)
	assert.Equal(t, server.URL+"/nexus", src.client.baseURL.String())
	assert.Equal(t, []any{expectedHost}, syncedHosts(t, src), "items carry the host and the context path")
}
