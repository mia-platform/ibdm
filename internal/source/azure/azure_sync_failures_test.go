// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	fakeazcore "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	fakearmresourcegraph "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph/fake"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/source"
)

const (
	virtualMachinesType = "Microsoft.Compute/virtualMachines"
	resourceGroupsType  = "Microsoft.Resources/resourceGroups"

	// secondPage is the skip token of the second page of virtual machines.
	secondPage = "skip-token-1"

	resourceTypeLog = "error querying resource type, skipping its remaining resources"
)

// fakeGraphFailure replaces the answer of the fake Resource Graph to one page of one type.
type fakeGraphFailure struct {
	// status and code build an error answer of the API.
	status int
	code   string
	// err is returned as is, in place of an answer.
	err error
}

// failureKey identifies a page of a resource type: the first page has an empty skip token.
func failureKey(resType, skipToken string) string {
	return resType + "|" + skipToken
}

// newFakeGraphSource returns a Source whose Resource Graph answers as the one of the sync tests,
// except for the pages listed in failures. The virtual machines are read over two pages, vm-name
// on the first and vm-name2 on the second.
func newFakeGraphSource(t *testing.T, failures map[string]fakeGraphFailure) *Source {
	t.Helper()

	queries := map[string]string{
		*resourceGraphQuery(virtualMachinesType): virtualMachinesType,
		*resourceGraphQuery(resourceGroupsType):  resourceGroupsType,
		*resourceGraphQuery(managedClustersType): managedClustersType,
	}

	transport := fakearmresourcegraph.NewServerTransport(&fakearmresourcegraph.Server{
		Resources: func(_ context.Context, query armresourcegraph.QueryRequest, _ *armresourcegraph.ClientResourcesOptions) (responder fakeazcore.Responder[armresourcegraph.ClientResourcesResponse], errResponder fakeazcore.ErrorResponder) {
			skipToken := ""
			if query.Options != nil && query.Options.SkipToken != nil {
				skipToken = *query.Options.SkipToken
			}
			if failure, ok := failures[failureKey(queries[*query.Query], skipToken)]; ok {
				if failure.err != nil {
					errResponder.SetError(failure.err)
				} else {
					errResponder.SetResponseError(failure.status, failure.code)
				}
				return responder, errResponder
			}

			resp, err := handleResourceGraphQueryRequest(t, query)
			if err != nil {
				errResponder.SetError(err)
				return responder, errResponder
			}
			responder.SetResponse(http.StatusOK, *resp, nil)
			return responder, errResponder
		},
	})

	return &Source{
		sourceSettings: sourceSettings{
			SubscriptionID: testSubscriptionID,
			clientOptions: &arm.ClientOptions{
				ClientOptions: policy.ClientOptions{
					Transport: transport,
				},
			},
			azureCredentials: &fakeazcore.TokenCredential{},
		},
	}
}

// resourceNames returns the name of every resource in items.
func resourceNames(items []source.Data) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, fmt.Sprint(item.Values["name"]))
	}
	return names
}

// drain closes results and returns what was written on it.
func drain(results chan source.Data) []source.Data {
	close(results)
	items := make([]source.Data, 0, len(results))
	for item := range results {
		items = append(items, item)
	}
	return items
}

// lockedBuffer is a bytes.Buffer safe for concurrent writes and reads.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// withCapturedLogs returns ctx carrying a logger whose JSON records are written to the returned
// buffer.
func withCapturedLogs(ctx context.Context) (context.Context, *lockedBuffer) {
	out := &lockedBuffer{}
	return logger.WithContext(ctx, logger.NewLogger(out)), out
}

// errorRecords returns every Error record in out.
func errorRecords(t *testing.T, out *lockedBuffer) []map[string]any {
	t.Helper()

	var records []map[string]any
	for line := range strings.Lines(out.String()) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record))
		if record["@level"] == "error" {
			records = append(records, record)
		}
	}
	return records
}

// errorMessages returns the message of every Error record in out.
func errorMessages(t *testing.T, out *lockedBuffer) []string {
	t.Helper()

	records := errorRecords(t, out)
	messages := make([]string, 0, len(records))
	for _, record := range records {
		messages = append(messages, record["@message"].(string))
	}
	return messages
}

var threeResourceTypes = map[string]source.MappingExtras{
	virtualMachinesType: nil,
	resourceGroupsType:  nil,
	managedClustersType: nil,
}

func TestStartSyncProcessFailedResourceTypes(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		failures      map[string]fakeGraphFailure
		expectedItems []string
		expectedErrs  []string
		expectedTypes []string
	}{
		"no failure": {
			expectedItems: []string{"vm-name", "vm-name2", "my-cluster", "my-other-cluster", "name"},
		},
		"a failed first page skips the type and the next types run": {
			failures: map[string]fakeGraphFailure{
				failureKey(virtualMachinesType, ""): {status: http.StatusForbidden, code: "AuthorizationFailed"},
			},
			expectedItems: []string{"my-cluster", "my-other-cluster", "name"},
			expectedErrs:  []string{"resource type " + virtualMachinesType + ": ", "AuthorizationFailed"},
			expectedTypes: []string{virtualMachinesType},
		},
		"a failed later page ends the type and keeps the earlier pages": {
			failures: map[string]fakeGraphFailure{
				failureKey(virtualMachinesType, secondPage): {status: http.StatusInternalServerError, code: "InternalServerError"},
			},
			expectedItems: []string{"vm-name", "my-cluster", "my-other-cluster", "name"},
			expectedErrs:  []string{"resource type " + virtualMachinesType + ": ", "InternalServerError"},
			expectedTypes: []string{virtualMachinesType},
		},
		"a timed out query is a failure": {
			failures: map[string]fakeGraphFailure{
				failureKey(managedClustersType, ""): {err: fmt.Errorf("query timed out: %w", context.DeadlineExceeded)},
			},
			expectedItems: []string{"vm-name", "vm-name2", "name"},
			expectedErrs:  []string{"resource type " + managedClustersType + ": query timed out"},
			expectedTypes: []string{managedClustersType},
		},
		"every failure is reported": {
			failures: map[string]fakeGraphFailure{
				failureKey(virtualMachinesType, ""): {status: http.StatusForbidden, code: "AuthorizationFailed"},
				failureKey(resourceGroupsType, ""):  {status: http.StatusBadRequest, code: "BadRequest"},
			},
			expectedItems: []string{"my-cluster", "my-other-cluster"},
			expectedErrs: []string{
				"resource type " + virtualMachinesType + ": ",
				"AuthorizationFailed",
				"resource type " + resourceGroupsType + ": ",
				"BadRequest",
			},
			expectedTypes: []string{virtualMachinesType, resourceGroupsType},
		},
	}

	for name, test := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			azureSource := newFakeGraphSource(t, test.failures)
			ctx, logs := withCapturedLogs(t.Context())

			results := make(chan source.Data, 20)
			err := azureSource.StartSyncProcess(ctx, threeResourceTypes, results)
			items := drain(results)

			assert.Equal(t, test.expectedItems, resourceNames(items))
			assert.Nil(t, azureSource.syncContext.Load(), "the sync leaves no cancel function behind")

			records := errorRecords(t, logs)
			loggedTypes := make([]string, 0, len(records))
			for _, record := range records {
				assert.Equal(t, resourceTypeLog, record["@message"])
				loggedTypes = append(loggedTypes, record["type"].(string))
			}
			if len(test.expectedTypes) == 0 {
				assert.Empty(t, loggedTypes, "a successful sync logs no error")
			} else {
				assert.Equal(t, test.expectedTypes, loggedTypes, "one Error log per failed type")
			}

			if len(test.expectedErrs) == 0 {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrAzureSource)
			for _, expected := range test.expectedErrs {
				assert.ErrorContains(t, err, expected)
			}
			assert.Equal(t, len(test.expectedTypes), strings.Count(err.Error(), "resource type "), "one entry per failed type")
		})
	}
}

func TestStartSyncProcessUnknownErrorWrapsTheCause(t *testing.T) {
	t.Parallel()

	azureSource := newFakeGraphSource(t, map[string]fakeGraphFailure{
		failureKey(resourceGroupsType, ""): {err: assert.AnError},
	})
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data, 20)
	err := azureSource.StartSyncProcess(ctx, map[string]source.MappingExtras{resourceGroupsType: nil}, results)
	items := drain(results)

	require.ErrorIs(t, err, ErrAzureSource)
	require.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, items)
	assert.Equal(t, []string{resourceTypeLog}, errorMessages(t, logs))
}

func TestStartSyncProcessCancelledBeforeStart(t *testing.T) {
	t.Parallel()

	azureSource := newFakeGraphSource(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data, 20)
	err := azureSource.StartSyncProcess(ctx, threeResourceTypes, results)

	require.NoError(t, err, "a cancelled sync is not a failure")
	assert.Empty(t, results)
	assert.Empty(t, errorMessages(t, logs), "a query cut by the cancellation is not logged")
}

func TestStartSyncProcessStopsWhenNobodyReads(t *testing.T) {
	t.Parallel()

	azureSource := newFakeGraphSource(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, logs := withCapturedLogs(ctx)

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- azureSource.StartSyncProcess(ctx, threeResourceTypes, results)
	}()

	// Receiving the first virtual machine proves the first page was read: the next step is
	// reading the second page and sending its virtual machine, and nobody reads it.
	select {
	case data := <-results:
		require.Equal(t, "vm-name", data.Values["name"])
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the first virtual machine never arrived")
	}

	// The margin only lets the sync read the second page and reach the blocked send before the
	// context is cancelled.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err, "a cancelled sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
	assert.Empty(t, errorMessages(t, logs))
	assert.Nil(t, azureSource.syncContext.Load(), "the sync leaves no cancel function behind")
}

func TestCloseStopsASyncPastItsFirstResourceType(t *testing.T) {
	t.Parallel()

	azureSource := newFakeGraphSource(t, nil)
	ctx, logs := withCapturedLogs(t.Context())

	results := make(chan source.Data)
	done := make(chan error, 1)
	go func() {
		done <- azureSource.StartSyncProcess(ctx, threeResourceTypes, results)
	}()

	// The virtual machines are the first type: reading every one of them proves the sync moved
	// to the managed clusters, and nobody reads them.
	for _, expected := range []string{"vm-name", "vm-name2", "my-cluster"} {
		select {
		case data := <-results:
			require.Equal(t, expected, data.Values["name"])
		case <-time.After(5 * time.Second):
			require.FailNow(t, "a resource never arrived", expected)
		}
	}

	require.NoError(t, azureSource.Close(t.Context(), time.Second))

	select {
	case err := <-done:
		assert.NoError(t, err, "a closed sync is not a failure")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the sync did not stop")
	}
	assert.Empty(t, errorMessages(t, logs))
}
