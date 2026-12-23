// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The fake Catalog serves the token endpoint of the client credentials flow and accepts items on
// the publish path followed by the client id: the Catalog destination posts every upsert and delete
// to the endpoint of the destination block with auth.clientId appended, after requesting a token
// from the /oauth/token path on the host of the endpoint.
const (
	// catalogPublishPath is the path of the endpoint of the destination block.
	catalogPublishPath = "/api/publish"
	// catalogClientID is the client id of the destination block.
	catalogClientID = "my-connector"
	// catalogPath is the path the fake Catalog accepts items on.
	catalogPath = catalogPublishPath + "/" + catalogClientID
	// catalogTokenPath is the token endpoint the destination derives from the endpoint.
	catalogTokenPath = "/oauth/token"
	// catalogClientSecretVariable is the variable that holds the client secret.
	catalogClientSecretVariable = "CATALOG_CLIENT_SECRET"
	// catalogClientSecret is the fictional client secret the fake accepts.
	catalogClientSecret = "my-connector-secret"
	// catalogAccessToken is the fictional access token the fake issues and requires on items.
	catalogAccessToken = "my-catalog-access-token"
	// catalogTokenLifetime is the lifetime of the access token, in seconds.
	catalogTokenLifetime = 3600
	// catalogACLContextHeader is the header that carries the tenant selector of the destination
	// block.
	catalogACLContextHeader = "X-Mia-Acl-Context"
)

// catalogFailure makes the fake Catalog answer status to the items match selects.
type catalogFailure struct {
	match  func(item map[string]any) bool
	status int
}

// fakeCatalog records every item the Catalog destination of ibdm sends. It answers 204, the only
// status the destination treats as success, unless a failure matches the item.
type fakeCatalog struct {
	server *httptest.Server

	mu    sync.Mutex
	items []map[string]any
	// aclContexts holds the values of the tenant selector header of every item, in the order of
	// items: nil for an item sent without the header.
	aclContexts [][]string
	failures    []catalogFailure
	unexpected  []string
	// gate, when set, holds every item request until the test opens it; the item is recorded once
	// the request is let through.
	gate *gate
}

// newFakeCatalog starts a fake Catalog. The test cleanup stops it and fails the test if it
// received a request it does not understand.
func newFakeCatalog(t *testing.T) *fakeCatalog {
	t.Helper()

	catalog := startFakeCatalog()
	t.Cleanup(func() {
		catalog.server.Close()
		require.Empty(t, catalog.unexpectedRequests(), "unexpected requests to the fake Catalog")
	})
	return catalog
}

// startFakeCatalog starts a fake Catalog that the caller stops.
func startFakeCatalog() *fakeCatalog {
	catalog := new(fakeCatalog)
	// Assigned before the start, so that the handler can read the URL without a race.
	catalog.server = httptest.NewUnstartedServer(http.HandlerFunc(catalog.handle))
	catalog.server.Start()
	return catalog
}

// endpoint is the endpoint of the destination block for the fake: the publish URL, without the
// client id.
func (c *fakeCatalog) endpoint() string {
	return c.server.URL + catalogPublishPath
}

// itemsURL is the URL the fake accepts items on.
func (c *fakeCatalog) itemsURL() string {
	return c.server.URL + catalogPath
}

// destination returns the destination block that points the Catalog destination of doc at the
// fake, authenticated with the client credentials flow; the client secret is a variable of doc.
func (c *fakeCatalog) destination(doc *configDocument) map[string]any {
	return map[string]any{
		"type":     "catalog",
		"endpoint": c.endpoint(),
		"auth": map[string]any{
			"method":       "clientCredentials",
			"clientId":     catalogClientID,
			"clientSecret": doc.envSecret(catalogClientSecretVariable, catalogClientSecret),
		},
	}
}

// failOn makes the fake answer status, with a JSON error message, to every item match selects.
// Those items are recorded anyway.
func (c *fakeCatalog) failOn(match func(item map[string]any) bool, status int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = append(c.failures, catalogFailure{match: match, status: status})
}

// hold makes the fake hold every item request until the returned gate is opened.
func (c *fakeCatalog) hold(t *testing.T) *gate {
	t.Helper()

	g := newGate(t)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gate = g
	return g
}

// currentGate returns the gate set by hold, or nil.
func (c *fakeCatalog) currentGate() *gate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gate
}

// received returns a copy of the items received so far, in arrival order.
func (c *fakeCatalog) received() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any(nil), c.items...)
}

// waitFor waits until at least count items have arrived, and returns them. Webhook processing
// is asynchronous: ibdm answers the webhook before it sends the items.
func (c *fakeCatalog) waitFor(t *testing.T, count int, timeout time.Duration) []map[string]any {
	t.Helper()

	require.Eventually(t, func() bool {
		return len(c.received()) >= count
	}, timeout, pollInterval, "the fake Catalog did not receive %d items within %s", count, timeout)
	return c.received()
}

// receivedACLContexts returns the values of the tenant selector header of the items received so
// far, one entry per item in arrival order: nil for an item sent without the header.
func (c *fakeCatalog) receivedACLContexts() [][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]string(nil), c.aclContexts...)
}

// unexpectedRequests returns the requests the fake could not record as items.
func (c *fakeCatalog) unexpectedRequests() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.unexpected...)
}

// handle issues a token, or records one item, or the reason the request is neither.
func (c *fakeCatalog) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == catalogTokenPath {
		c.issueToken(w, r)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != catalogPath {
		c.recordUnexpected(r.Method + " " + r.URL.String())
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+catalogAccessToken {
		c.recordUnexpected("item without the access token")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	var item map[string]any
	if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
		c.recordUnexpected("undecodable body: " + err.Error())
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	if g := c.currentGate(); g != nil && !g.hold(r) {
		// the client gave up while the request was held: the item never arrived
		return
	}

	status := c.record(item, r.Header.Values(catalogACLContextHeader))
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A failed write only loses the error message, which the test does not need.
	_ = json.NewEncoder(w).Encode(map[string]string{"message": "fake Catalog failure"})
}

// issueToken answers a token request of the client credentials flow made with the credentials of
// the destination block, or records it as unexpected.
func (c *fakeCatalog) issueToken(w http.ResponseWriter, r *http.Request) {
	clientID, clientSecret, ok := r.BasicAuth()
	if !ok || clientID != catalogClientID || clientSecret != catalogClientSecret || r.PostFormValue("grant_type") != "client_credentials" {
		c.recordUnexpected("token request without the client credentials")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	// A failed write makes the destination fail to authenticate, which the test reports.
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": catalogAccessToken,
		"token_type":   "Bearer",
		"expires_in":   catalogTokenLifetime,
	})
}

// record stores item, with the values of its tenant selector header, and returns the status to
// answer.
func (c *fakeCatalog) record(item map[string]any, aclContext []string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.items = append(c.items, item)
	c.aclContexts = append(c.aclContexts, aclContext)
	for _, failure := range c.failures {
		if failure.match(item) {
			return failure.status
		}
	}
	return http.StatusNoContent
}

// recordUnexpected stores the description of a request the fake does not understand.
func (c *fakeCatalog) recordUnexpected(description string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unexpected = append(c.unexpected, description)
}
