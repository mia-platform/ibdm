// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	fakeazcore "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources/v3"
	fakearmresources "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources/v3/fake"
	"github.com/stretchr/testify/assert"

	"github.com/mia-platform/ibdm/internal/source"
)

func fakeClientTransport(tb testing.TB) policy.Transporter {
	tb.Helper()

	return fakearmresources.NewServerTransport(&fakearmresources.Server{
		GetByID: func(_ context.Context, resourceID, apiVersion string, _ *armresources.ClientGetByIDOptions) (responder fakeazcore.Responder[armresources.ClientGetByIDResponse], errResponder fakeazcore.ErrorResponder) {
			switch resp, err := handleResourcesGetByIDRequest(tb, resourceID, apiVersion); {
			case resp != nil:
				responder.SetResponse(http.StatusOK, *resp, nil)
			case err != nil:
				errResponder.SetError(err)
			}

			return responder, errResponder
		},
	})
}

func handleResourcesGetByIDRequest(tb testing.TB, resourceID, apiVersion string) (resp *armresources.ClientGetByIDResponse, err error) {
	tb.Helper()

	switch resourceID {
	case "subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg":
		assert.Equal(tb, "2021-04-01", apiVersion)
		resp = &armresources.ClientGetByIDResponse{
			GenericResource: armresources.GenericResource{
				ID:   to.Ptr("/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg"),
				Type: to.Ptr("Microsoft.Resources/resourceGroups"),
			},
		}
		return resp, nil
	case "subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Compute/virtualMachines/my-vm":
		assert.Equal(tb, "2021-07-01", apiVersion)
		return nil, assert.AnError
	case managedClusterGetByIDPath:
		assert.Equal(tb, managedClustersAPIVersion, apiVersion)
		// Microsoft.ContainerService builds its own id form and answers with a lowercase
		// resourcegroups literal even though the request carried the camelCase one
		resp = &armresources.ClientGetByIDResponse{
			GenericResource: armresources.GenericResource{
				ID:   to.Ptr(bodyManagedClusterID),
				Type: to.Ptr("microsoft.containerservice/managedclusters"),
			},
		}
		return resp, nil
	case lowerTypeManagedClusterGetByIDPath:
		assert.Equal(tb, managedClustersAPIVersion, apiVersion)
		resp = &armresources.ClientGetByIDResponse{
			GenericResource: armresources.GenericResource{
				ID:   to.Ptr("/" + lowerTypeManagedClusterGetByIDPath),
				Type: to.Ptr("microsoft.containerservice/managedclusters"),
			},
		}
		return resp, nil
	case functionAppGetByIDPath:
		assert.Equal(tb, websitesAPIVersion, apiVersion)
		resp = &armresources.ClientGetByIDResponse{
			GenericResource: armresources.GenericResource{
				ID:   to.Ptr(azureFunctionAppID),
				Kind: to.Ptr(functionAppKindValue),
				Type: to.Ptr(websitesType),
			},
		}
		return resp, nil
	case websiteGetByIDPath:
		assert.Equal(tb, websitesAPIVersion, apiVersion)
		resp = &armresources.ClientGetByIDResponse{
			GenericResource: armresources.GenericResource{
				ID:   to.Ptr(azureWebsiteID),
				Kind: to.Ptr(webAppKindValue),
				Type: to.Ptr(websitesType),
			},
		}
		return resp, nil
	}

	return nil, nil
}

const (
	managedClustersAPIVersion = "2025-10-01"

	// armresources.Client strips the leading slash before calling the server, and
	// arm.ParseResourceID rewrites the resourcegroups literal of the subject to camelCase while
	// leaving the provider and type segments at the casing the subject used, so these are the keys
	// the fake actually receives.
	managedClusterGetByIDPath          = "subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.ContainerService/managedClusters/my-cluster"
	lowerTypeManagedClusterGetByIDPath = "subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/microsoft.containerservice/managedclusters/my-cluster"

	// the same keys for the two App Service sites: their subjects already spell the resource group
	// literal in camelCase, so the fake receives azureFunctionAppID and azureWebsiteID without the
	// leading slash.
	functionAppGetByIDPath = "subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Web/sites/my-function"
	websiteGetByIDPath     = "subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Web/sites/my-site"
)

// streamedFunctionAppValues returns the payload the event handler emits for the App Service site
// carrying the functionapp kind token. It is built on every call because a sub-type receives its
// own copy of the payload of its parent.
func streamedFunctionAppValues() map[string]any {
	return map[string]any{
		"id":   normalizedFunctionAppID,
		"kind": functionAppKindValue,
		"type": websitesType,
	}
}

var (
	// eventDataManagedClusterWriteBody carries a lowercase resourcegroups literal and a canonically
	// cased provider and type.
	eventDataManagedClusterWriteBody = json.RawMessage(`[
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg/providers/Microsoft.ContainerService/managedClusters/my-cluster",
		"time": "2020-01-01T00:00:00.0000000Z"
	}]`)

	// eventDataLowerTypeManagedClusterWriteBody spells the provider and the type in lowercase, a
	// casing the configured key does not use.
	eventDataLowerTypeManagedClusterWriteBody = json.RawMessage(`[
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/microsoft.containerservice/managedclusters/my-cluster",
		"time": "2020-01-01T00:00:00.0000000Z"
	}]`)

	// eventDataManagedClusterDeleteBody spells the resource group literal, the provider and the
	// type in lowercase.
	eventDataManagedClusterDeleteBody = json.RawMessage(`[
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceDeleteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg/providers/microsoft.containerservice/managedclusters/my-cluster",
		"time": "2020-01-01T00:00:00.0000000Z"
	}]`)

	// eventDataFunctionAppWriteBody and eventDataWebsiteWriteBody import the two App Service sites,
	// only the first of which carries the functionapp kind token in the body the resource provider
	// answers with.
	eventDataFunctionAppWriteBody = json.RawMessage(`[
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Web/sites/my-function",
		"time": "2020-01-01T00:00:00.0000000Z"
	}]`)

	eventDataWebsiteWriteBody = json.RawMessage(`[
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Web/sites/my-site",
		"time": "2020-01-01T00:00:00.0000000Z"
	}]`)

	// eventDataFunctionAppDeleteBody carries only the resource id, as every delete event does.
	eventDataFunctionAppDeleteBody = json.RawMessage(`[
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceDeleteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Web/sites/my-function",
		"time": "2020-01-01T00:00:00.0000000Z"
	}]`)

	eventDataResourcesTestBody = json.RawMessage(`[
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceDeleteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
		"time": "2020-01-01T00:00:00.0000000Z",
		"data": {
			"authorization": {},
			"claims": {},
			"correlationId": "00000000-0000-0000-0000-000000000000",
			"httpRequest": {},
			"resourceProvider": "Microsoft.Resources",
			"resourceUri": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
			"operationName": "Microsoft.Resources/subscriptions/resourcegroups/delete",
			"status": "Succeeded",
			"subscriptionId": "00000000-0000-0000-0000-000000000000",
			"tenantId": "00000000-0000-0000-0000-000000000000"
		}
	},
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
		"time": "2020-01-01T00:00:00.0000000Z",
		"data": {
			"authorization": {},
			"claims": {},
			"correlationId": "00000000-0000-0000-0000-000000000000",
			"httpRequest": {},
			"resourceProvider": "Microsoft.Resources",
			"resourceUri": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
			"operationName": "Microsoft.Resources/subscriptions/resourceGroups/write",
			"status": "Succeeded",
			"subscriptionId": "00000000-0000-0000-0000-000000000000",
			"tenantId": "00000000-0000-0000-0000-000000000000"
		}
	},
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteCancel",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
		"time": "2020-01-01T00:00:00.0000000Z",
		"data": {
			"authorization": {},
			"claims": {},
			"correlationId": "00000000-0000-0000-0000-000000000000",
			"httpRequest": {},
			"resourceProvider": "Microsoft.Resources",
			"resourceUri": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
			"operationName": "Microsoft.Resources/subscriptions/resourceGroups/write",
			"status": "Canceled",
			"subscriptionId": "00000000-0000-0000-0000-000000000000",
			"tenantId": "00000000-0000-0000-0000-000000000000"
		}
	},
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Compute/virtualMachines/my-vm",
		"time": "2020-01-01T00:00:00.0000000Z",
		"data": {
			"authorization": {},
			"claims": {},
			"correlationId": "00000000-0000-0000-0000-000000000000",
			"httpRequest": {},
			"resourceProvider": "Microsoft.Resources",
			"resourceUri": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg/providers/Microsoft.Compute/virtualMachines/my-vm",
			"operationName": "Microsoft.Resources/tags/write",
			"status": "Succeeded",
			"subscriptionId": "00000000-0000-0000-0000-000000000000",
			"tenantId": "00000000-0000-0000-0000-000000000000"
		}
	},
	{
		"id": "00000000-0000-0000-0000-000000000000",
		"source": "/subscriptions/00000000-0000-0000-0000-000000000000",
		"specversion": "1.0",
		"type": "Microsoft.Resources.ResourceWriteSuccess",
		"subject": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg/providers/Microsoft.Storage/storageAccounts/account",
		"time": "2020-01-01T00:00:00.0000000Z",
		"data": {
			"authorization": {},
			"claims": {},
			"correlationId": "00000000-0000-0000-0000-000000000000",
			"httpRequest": {},
			"resourceProvider": "Microsoft.Resources",
			"resourceUri": "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg/providers/Microsoft.Storage/storageAccounts/account",
			"operationName": "Microsoft.Resources/tags/write",
			"status": "Succeeded",
			"subscriptionId": "00000000-0000-0000-0000-000000000000",
			"tenantId": "00000000-0000-0000-0000-000000000000"
		}
	}]`)

	eventDataResourcesExpectedData = []source.Data{
		{
			Type:      "Microsoft.Resources/resourceGroups",
			Operation: source.DataOperationDelete,
			Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
			Values: map[string]any{
				// the source lowercases every id so that all the ingestion paths converge
				"id":   "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
				"type": "Microsoft.Resources/resourceGroups",
			},
		},
		{
			Type:      "Microsoft.Resources/resourceGroups",
			Operation: source.DataOperationUpsert,
			Time:      time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
			Values: map[string]any{
				// the source lowercases every id so that all the ingestion paths converge
				"id":   "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg",
				"type": "Microsoft.Resources/resourceGroups",
			},
		},
	}
)
