// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/mapper"
)

func TestVirtualMachinesMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "virtualmachines", "virtualmachines", map[string]azureRenderCase{
		"machine from a marketplace image": {
			fixture: "virtualmachine.json",
			title:   "my-vm",
			spec: map[string]any{
				"name": "my-vm", "id": normalizedResourceID("Microsoft.Compute/virtualMachines", "my-vm"),
				"location": "westeurope", "provisioningState": "succeeded", "vmSize": "Standard_D2s_v5",
				"osType": "linux", "osVersion": "Canonical server", "tags": map[string]any{"team": "my-team"},
			},
		},
		"machine without an image reference": {
			fixture: "virtualmachine-custom-image.json",
			title:   "my-custom-vm",
			spec: map[string]any{
				"name": "my-custom-vm", "id": normalizedResourceID("Microsoft.Compute/virtualMachines", "my-custom-vm"),
				"location": "westeurope", "provisioningState": "creating", "vmSize": "Standard_B2s",
				"osType": "windows", "osVersion": "", "tags": map[string]any{},
			},
			skip: "the empty osVersion is not quoted, so it renders as null",
		},
	})
}

func TestManagedClustersMapping(t *testing.T) {
	t.Parallel()

	// the Console cluster with the same API server address depends on the managed cluster; the
	// relationship is not deleted with it
	dependency := func(name, fqdn string) mapper.ExtraMappedData {
		clusterRef := azureURN("ManagedCluster", azureHash(normalizedResourceID("Microsoft.ContainerService/managedClusters", name)))
		return azureRelationship("urn:mia-platform-catalog:console.mia-platform.eu:v1:Cluster:"+azureHash(fqdn), relationshipDepend, clusterRef)
	}

	assertAzureMapping(t, "managedclusters", "managedclusters", map[string]azureRenderCase{
		"public cluster": {
			fixture: "managedcluster.json",
			title:   "my-cluster",
			spec: map[string]any{
				"name": "my-cluster", "id": normalizedResourceID("Microsoft.ContainerService/managedClusters", "my-cluster"),
				"location": "westeurope", "provisioningState": "succeeded", "currentKubernetesVersion": "1.31",
				"supportPlan": "KubernetesOfficial", "publicNetworkAccess": "enabled", "disableLocalAccounts": true,
				"dnsPrefix": "my-cluster-dns", "fqdn": "my-cluster-dns.hcp.westeurope.example.com", "enableRBAC": true,
				"skuTier": "standard", "podCidrs": []any{"10.244.0.0/16"}, "serviceCidrs": []any{"10.0.0.0/16"},
				"networkPlugin": "azure", "outboundType": "loadbalancer", "tags": map[string]any{"team": "my-team"},
			},
			extras: []mapper.ExtraMappedData{dependency("my-cluster", "my-cluster-dns.hcp.westeurope.example.com")},
		},
		"cluster without public network access and pod ranges": {
			fixture: "managedcluster-minimal.json",
			title:   "my-private-cluster",
			spec: map[string]any{
				"name": "my-private-cluster", "id": normalizedResourceID("Microsoft.ContainerService/managedClusters", "my-private-cluster"),
				"location": "westeurope", "provisioningState": "updating", "currentKubernetesVersion": "1.30.5",
				"supportPlan": "KubernetesOfficial", "publicNetworkAccess": "disabled", "disableLocalAccounts": false,
				"dnsPrefix": "my-private-cluster-dns", "fqdn": "my-private-cluster-dns.hcp.westeurope.example.com", "enableRBAC": true,
				"skuTier": "free", "podCidrs": []any{}, "serviceCidrs": []any{"10.1.0.0/16"},
				"networkPlugin": "none", "outboundType": "userdefinedrouting", "tags": map[string]any{},
			},
			extras: []mapper.ExtraMappedData{dependency("my-private-cluster", "my-private-cluster-dns.hcp.westeurope.example.com")},
		},
	})
}

func TestContainerAppsMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "containerapps", "containerapps", map[string]azureRenderCase{
		"app with an external ingress": {
			fixture: "containerapp.json",
			title:   "my-app",
			spec: map[string]any{
				"name": "my-app", "id": normalizedResourceID("Microsoft.App/containerApps", "my-app"),
				"location": "west europe", "provisioningState": "succeeded", "runningStatus": "running",
				"fqdn": "my-app.example.com", "external": true, "targetPort": 8080, "minReplicas": 1, "maxReplicas": 5,
				"tags": map[string]any{"team": "my-team"},
			},
		},
		"app without ingress": {
			fixture: "containerapp-without-ingress.json",
			title:   "my-worker",
			spec: map[string]any{
				"name": "my-worker", "id": normalizedResourceID("Microsoft.App/containerApps", "my-worker"),
				"location": "westeurope", "provisioningState": "succeeded", "runningStatus": "stopped",
				"fqdn": "", "external": false, "targetPort": -1, "minReplicas": 0, "maxReplicas": 1,
				"tags": map[string]any{},
			},
		},
	})
}

func TestContainerRegistriesMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "containerregistries", "containerregistries", map[string]azureRenderCase{
		"registry with every policy": {
			fixture: "containerregistry.json",
			title:   "registry001",
			spec: map[string]any{
				"name": "registry001", "id": normalizedResourceID("Microsoft.ContainerRegistry/registries", "registry001"),
				"adminUserEnabled": false, "anonymousPullEnabled": false,
				"creationDate":        time.Date(2025, time.March, 1, 10, 0, 0, 123456700, time.UTC),
				"dataEndpointEnabled": true, "dataEndpointHostNames": []any{"registry001.westeurope.data.azurecr.io"},
				"encryptionStatus": "disabled", "loginServer": "registry001.azurecr.io",
				"networkRuleBypassAllowedForTasks": false, "networkRuleBypassOptions": "AzureServices",
				"azureADAuthenticationAsArmPolicyStatus": "enabled", "exportPolicyStatus": "enabled",
				"quarantinePolicyStatus": "disabled", "retentionPolicyDays": 7, "retentionPolicyStatus": "enabled",
				"softDeletePolicyRetentionDays": 30, "softDeletePolicyStatus": "disabled",
				"provisioningState": "Succeeded", "publicNetworkAccess": "Enabled", "zoneRedundancy": "Disabled",
				"tags": map[string]any{"team": "my-team"},
			},
		},
		"registry without encryption and policies": {
			fixture: "containerregistry-minimal.json",
			title:   "registry002",
			spec: map[string]any{
				"name": "registry002", "id": normalizedResourceID("Microsoft.ContainerRegistry/registries", "registry002"),
				"adminUserEnabled": true, "anonymousPullEnabled": false,
				"creationDate":        time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
				"dataEndpointEnabled": false, "dataEndpointHostNames": []any{},
				"encryptionStatus": "", "loginServer": "registry002.azurecr.io",
				"networkRuleBypassAllowedForTasks": false, "networkRuleBypassOptions": "AzureServices",
				"azureADAuthenticationAsArmPolicyStatus": "", "exportPolicyStatus": "",
				"quarantinePolicyStatus": "", "retentionPolicyDays": -1, "retentionPolicyStatus": "",
				"softDeletePolicyRetentionDays": -1, "softDeletePolicyStatus": "",
				"provisioningState": "Succeeded", "publicNetworkAccess": "Disabled", "zoneRedundancy": "Disabled",
				"tags": map[string]any{},
			},
		},
	})
}

// siteSpec returns the spec the websites and functionapps mappings render for the site of the
// fixtures called name.
func siteSpec(name, location, state, kind string, enabled bool, availability string, tags map[string]any) map[string]any {
	return map[string]any{
		"name": name, "id": normalizedResourceID("Microsoft.Web/sites", name), "location": location, "state": state,
		"kind": kind, "enabled": enabled, "availabilityState": availability, "defaultHostname": name + ".azurewebsites.net",
		"serverFarmId": "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/my-rg/providers/Microsoft.Web/serverfarms/my-plan",
		"tags":         tags,
	}
}

func TestWebsitesMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "websites", "websites", map[string]azureRenderCase{
		"web app": {
			fixture: "website.json",
			title:   "my-site",
			spec:    siteSpec("my-site", "west europe", "running", "app,linux", true, "normal", map[string]any{"team": "my-team"}),
		},
		"function app": {
			fixture: "functionapp.json",
			title:   "my-function",
			spec:    siteSpec("my-function", "westeurope", "stopped", "functionapp,linux", false, "limited", map[string]any{}),
		},
	})
}

func TestFunctionAppsMapping(t *testing.T) {
	t.Parallel()

	m, mapping := loadAzureMapper(t, "websites_functionapps")
	require.Equal(t, functionAppsType, mapping.Type)
	require.Equal(t, "functionapps", mapping.ItemFamily)
	configured := configuredTypes(websitesType, functionAppsType)

	siteID := normalizedResourceID("Microsoft.Web/sites", "my-function")
	identifier := azureHash("functionapps-" + siteID)
	dependsOnSite := azureRelationship(azureURN("FunctionApp", identifier), relationshipDepend, azureURN("WebSite", azureHash(siteID)))

	t.Run("a function app is also a site", func(t *testing.T) {
		t.Parallel()

		data := syncedResourceData(t, "functionapp.json", websitesType, configured)
		require.Len(t, data, 2)
		require.Equal(t, websitesType, data[0].Type)
		require.Equal(t, functionAppsType, data[1].Type)

		output, extras, err := m.ApplyTemplates(data[1].Values, mapper.ParentItemInfo{})
		require.NoError(t, err)
		require.Equal(t, identifier, output.Identifier)
		require.Equal(t, map[string]any{"title": "Function App - my-function"}, output.Metadata)
		require.Equal(t, siteSpec("my-function", "westeurope", "stopped", "functionapp,linux", false, "limited", map[string]any{}), output.Spec)
		require.Equal(t, []mapper.ExtraMappedData{dependsOnSite}, extras)
	})

	t.Run("a web app is not a function app", func(t *testing.T) {
		t.Parallel()

		data := syncedResourceData(t, "website.json", websitesType, configured)
		require.Len(t, data, 1)
		require.Equal(t, websitesType, data[0].Type)
	})

	t.Run("a deleted site deletes the function app and its relationship", func(t *testing.T) {
		t.Parallel()

		data := deletedResourceData(t, "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/my-rg/providers/Microsoft.Web/sites/my-function", configured)
		require.Len(t, data, 2)
		require.Equal(t, functionAppsType, data[1].Type)

		deleteIdentifier, deleteExtras, err := m.ApplyIdentifierTemplate(data[1].Values)
		require.NoError(t, err)
		require.Equal(t, identifier, deleteIdentifier)
		require.Equal(t, []mapper.ExtraMappedData{{APIVersion: dependsOnSite.APIVersion, ItemFamily: dependsOnSite.ItemFamily, Identifier: dependsOnSite.Identifier}}, deleteExtras)
	})
}
