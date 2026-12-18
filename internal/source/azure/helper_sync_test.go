// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	fakeazcore "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	fakearmresourcegraph "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph/fake"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	testTime = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
)

func init() {
	timeProvider = func() time.Time {
		return testTime
	}
}

func fakeResourceGraphTransport(t *testing.T) policy.Transporter {
	t.Helper()
	return fakearmresourcegraph.NewServerTransport(&fakearmresourcegraph.Server{
		Resources: func(_ context.Context, query armresourcegraph.QueryRequest, _ *armresourcegraph.ClientResourcesOptions) (responder fakeazcore.Responder[armresourcegraph.ClientResourcesResponse], errResponder fakeazcore.ErrorResponder) {
			switch resp, err := handleResourceGraphQueryRequest(t, query); {
			case resp != nil:
				responder.SetResponse(http.StatusOK, *resp, nil)
			case err != nil:
				errResponder.SetError(err)
			}

			return responder, errResponder
		},
	})
}

func handleResourceGraphQueryRequest(t *testing.T, query armresourcegraph.QueryRequest) (*armresourcegraph.ClientResourcesResponse, error) {
	t.Helper()
	require.NotNil(t, query.Query)
	require.Equal(t, []*string{to.Ptr("00000000-0000-0000-0000-000000000000")}, query.Subscriptions)

	switch *query.Query {
	case fmt.Sprintf(resourceContainerGraphQueryTemplate, "Microsoft.Resources/subscriptions/resourceGroups"):
		return &armresourcegraph.ClientResourcesResponse{
			QueryResponse: armresourcegraph.QueryResponse{
				TotalRecords:    to.Ptr(int64(0)),
				Data:            resourceGraphResourceGroupsResponse,
				ResultTruncated: to.Ptr(armresourcegraph.ResultTruncatedFalse),
				Count:           to.Ptr(int64(0)),
				SkipToken:       nil,
			},
		}, nil
	case fmt.Sprintf(resourceContainerGraphQueryTemplate, "Microsoft.Resources/subscriptions"):
		return &armresourcegraph.ClientResourcesResponse{
			QueryResponse: armresourcegraph.QueryResponse{
				TotalRecords:    to.Ptr(int64(0)),
				Data:            nil,
				ResultTruncated: to.Ptr(armresourcegraph.ResultTruncatedFalse),
				Count:           to.Ptr(int64(0)),
				SkipToken:       nil,
			},
		}, nil
	case fmt.Sprintf(resourceGraphQueryTemplate, "Microsoft.Compute/virtualMachines"):
		if query.Options != nil && query.Options.SkipToken != nil && *query.Options.SkipToken == "skip-token-1" {
			return &armresourcegraph.ClientResourcesResponse{
				QueryResponse: armresourcegraph.QueryResponse{
					TotalRecords:    to.Ptr(int64(2)),
					Data:            resourceGraphVirtualMachinesResponseTwo,
					ResultTruncated: to.Ptr(armresourcegraph.ResultTruncatedFalse),
					Count:           to.Ptr(int64(1)),
					SkipToken:       nil,
				},
			}, nil
		}

		return &armresourcegraph.ClientResourcesResponse{
			QueryResponse: armresourcegraph.QueryResponse{
				TotalRecords:    to.Ptr(int64(2)),
				Data:            resourceGraphVirtualMachinesResponseOne,
				ResultTruncated: to.Ptr(armresourcegraph.ResultTruncatedTrue),
				Count:           to.Ptr(int64(1)),
				SkipToken:       to.Ptr("skip-token-1"),
			},
		}, nil
	case fmt.Sprintf(resourceGraphQueryTemplate, managedClustersType):
		return &armresourcegraph.ClientResourcesResponse{
			QueryResponse: armresourcegraph.QueryResponse{
				TotalRecords:    to.Ptr(int64(2)),
				Data:            resourceGraphManagedClustersResponse,
				ResultTruncated: to.Ptr(armresourcegraph.ResultTruncatedFalse),
				Count:           to.Ptr(int64(2)),
				SkipToken:       nil,
			},
		}, nil
	// the query is built from the Azure provider type alone: there is deliberately no branch for
	// the functionapps sub-type key, so a query issued for it fails the test on the default case
	case fmt.Sprintf(resourceGraphQueryTemplate, websitesType):
		return &armresourcegraph.ClientResourcesResponse{
			QueryResponse: armresourcegraph.QueryResponse{
				TotalRecords:    to.Ptr(int64(2)),
				Data:            resourceGraphWebsitesResponse,
				ResultTruncated: to.Ptr(armresourcegraph.ResultTruncatedFalse),
				Count:           to.Ptr(int64(2)),
				SkipToken:       nil,
			},
		}, nil
	case fmt.Sprintf(resourceGraphQueryTemplate, "Microsoft.Resources/malformedResources"):
		return &armresourcegraph.ClientResourcesResponse{
			QueryResponse: armresourcegraph.QueryResponse{
				TotalRecords:    to.Ptr(int64(3)),
				Data:            resourceGraphMalformedResponse,
				ResultTruncated: to.Ptr(armresourcegraph.ResultTruncatedFalse),
				Count:           to.Ptr(int64(3)),
				SkipToken:       nil,
			},
		}, nil
	case fmt.Sprintf(resourceGraphQueryTemplate, "Microsoft.Resources/errorResources"):
		return nil, assert.AnError
	}

	return nil, fmt.Errorf("unknown query: %s", *query.Query)
}

var (
	// resourceGraphManagedClustersResponse mixes the camelCase resourceGroups literal Resource Graph
	// really returns with an entirely lowercase row, because the normalization must be case blind.
	resourceGraphManagedClustersResponse = []any{
		map[string]any{
			"id":   graphManagedClusterID,
			"name": "my-cluster",
			"type": "microsoft.containerservice/managedclusters",
		},
		map[string]any{
			"id":   "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg/providers/microsoft.containerservice/managedclusters/my-other-cluster",
			"name": "my-other-cluster",
			"type": "microsoft.containerservice/managedclusters",
		},
	}

	// resourceGraphWebsitesResponse holds one App Service site carrying the functionapp kind token
	// and one that does not, so that one query exercises both the emission of a sub-type and its
	// absence.
	resourceGraphWebsitesResponse = []any{
		map[string]any{
			"id":   azureFunctionAppID,
			"kind": functionAppKindValue,
			"name": "my-function",
			"type": "microsoft.web/sites",
		},
		map[string]any{
			"id":   azureWebsiteID,
			"kind": webAppKindValue,
			"name": "my-site",
			"type": "microsoft.web/sites",
		},
	}

	// resourceGraphMalformedResponse holds rows whose id cannot be normalized: the items must still
	// be emitted with their original value.
	resourceGraphMalformedResponse = []any{
		map[string]any{
			"id":   "not-an-id",
			"name": "no-id-resource",
		},
		map[string]any{
			"id":   42,
			"name": "numeric-id-resource",
		},
		map[string]any{
			"name": "missing-id-resource",
		},
	}

	resourceGraphResourceGroupsResponse = []any{
		map[string]any{
			"extendedLocation": nil,
			"id":               "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/name",
			"identity":         nil,
			"kind":             "",
			"location":         "region",
			"managedBy":        "",
			"name":             "name",
			"plan":             nil,
			"properties": map[string]any{
				"provisioningState": "Succeeded",
			},
			"sku":  nil,
			"tags": map[string]any{},
			"type": "microsoft.resources/subscriptions/resourcegroups",
		},
	}

	resourceGraphVirtualMachinesResponseOne = []any{
		map[string]any{
			"extendedLocation": nil,
			"id":               "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/name/providers/Microsoft.Compute/virtualMachines/vm-name",
			"identity":         nil,
			"kind":             "",
			"location":         "northeurope",
			"managedBy":        "",
			"name":             "vm-name",
			"plan":             nil,
			"properties": map[string]any{
				"additionalCapabilities": map[string]any{},
				"diagnosticsProfile":     map[string]any{},
				"extended":               map[string]any{},
				"hardwareProfile":        map[string]any{},
				"networkProfile":         map[string]any{},
				"osProfile":              map[string]any{},
				"provisioningState":      "Succeeded",
				"storageProfile":         map[string]any{},
				"timeCreated":            "2020-01-01T00:00:00.0000000Z",
				"vmId":                   "00000000-0000-0000-0000-000000000000",
			},
			"sku":  nil,
			"tags": nil,
			"type": "microsoft.compute/virtualmachines",
		},
	}

	resourceGraphVirtualMachinesResponseTwo = []any{
		map[string]any{
			"extendedLocation": nil,
			"id":               "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/name/providers/Microsoft.Compute/virtualMachines/vm-name2",
			"identity":         nil,
			"kind":             "",
			"location":         "northeurope",
			"managedBy":        "",
			"name":             "vm-name2",
			"plan":             nil,
			"properties": map[string]any{
				"additionalCapabilities": map[string]any{},
				"diagnosticsProfile":     map[string]any{},
				"extended":               map[string]any{},
				"hardwareProfile":        map[string]any{},
				"networkProfile":         map[string]any{},
				"osProfile":              map[string]any{},
				"provisioningState":      "Succeeded",
				"storageProfile":         map[string]any{},
				"timeCreated":            "2020-01-01T00:00:00.0000000Z",
				"vmId":                   "00000000-0000-0000-0000-000000000001",
			},
			"sku":  nil,
			"tags": nil,
			"type": "microsoft.compute/virtualmachines",
		},
	}
)
