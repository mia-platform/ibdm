// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/source"
)

func TestStorageAccountsMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "storageaccounts", "storageaccounts", map[string]azureRenderCase{
		"geo-redundant account": {
			fixture: "storageaccount.json",
			title:   "storage001",
			spec: map[string]any{
				"name": "storage001", "id": normalizedResourceID("Microsoft.Storage/storageAccounts", "storage001"),
				"provisioningState": "succeeded", "allowBlobPublicAccess": true, "publicNetworkAccess": "enabled",
				"isHnsEnabled": true, "primaryLocation": "westeurope", "statusOfPrimaryLocation": "available",
				"secondaryLocation": "northeurope", "statusOfSecondaryLocation": "available",
				"tags": map[string]any{"team": "my-team"},
			},
		},
		"locally redundant account without the optional settings": {
			fixture: "storageaccount-minimal.json",
			title:   "storage002",
			spec: map[string]any{
				"name": "storage002", "id": normalizedResourceID("Microsoft.Storage/storageAccounts", "storage002"),
				"provisioningState": "succeeded", "allowBlobPublicAccess": false, "publicNetworkAccess": "disabled",
				"isHnsEnabled": false, "primaryLocation": "westeurope", "statusOfPrimaryLocation": "unavailable",
				"secondaryLocation": "", "statusOfSecondaryLocation": "",
				"tags": map[string]any{},
			},
		},
	})
}

func TestPostgreSQLServersMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "postgresqldbs", "postgresqldbs", map[string]azureRenderCase{
		"flexible server": {
			fixture: "postgresqlserver.json",
			title:   "my-postgres",
			spec: map[string]any{
				"name": "my-postgres", "id": normalizedResourceID("Microsoft.DBforPostgreSQL/flexibleServers", "my-postgres"),
				"location": "westeurope", "state": "ready", "version": "16", "minorVersion": "4",
				"fullyQualifiedDomainName": "my-postgres.postgres.database.azure.com", "publicNetworkAccess": "disabled",
				"tags": map[string]any{},
			},
		},
	})
}

func TestKeyVaultsMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "keyvaults", "keyvaults", map[string]azureRenderCase{
		"vault enabled for disk encryption": {
			fixture: "keyvault.json",
			title:   "my-vault",
			spec: map[string]any{
				"name": "my-vault", "id": normalizedResourceID("Microsoft.KeyVault/vaults", "my-vault"),
				"enableRbacAuthorization": true, "enableSoftDelete": true, "enabledForDeployment": false,
				"enabledForDiskEncryption": true, "provisioningState": "Succeeded", "publicNetworkAccess": "Enabled",
				"tenantId": "00000000-0000-0000-0000-000000000002", "vaultUri": "https://my-vault.vault.azure.net/",
				"tags": map[string]any{"team": "my-team"},
			},
		},
		"vault without the disk encryption setting": {
			fixture: "keyvault-minimal.json",
			title:   "my-other-vault",
			spec: map[string]any{
				"name": "my-other-vault", "id": normalizedResourceID("Microsoft.KeyVault/vaults", "my-other-vault"),
				"enableRbacAuthorization": false, "enableSoftDelete": true, "enabledForDeployment": true,
				"enabledForDiskEncryption": false, "provisioningState": "Succeeded", "publicNetworkAccess": "Disabled",
				"tenantId": "00000000-0000-0000-0000-000000000002", "vaultUri": "https://my-other-vault.vault.azure.net/",
				"tags": map[string]any{},
			},
		},
	})
}

func TestCognitiveAccountsMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "cognitiveaccounts", "cognitiveaccounts", map[string]azureRenderCase{
		"openai account without tags": {
			fixture: "cognitiveaccount.json",
			title:   "my-openai",
			spec: map[string]any{
				"name": "my-openai", "id": normalizedResourceID("Microsoft.CognitiveServices/accounts", "my-openai"),
				"location": "swedencentral", "provisioningState": "succeeded", "kind": "OpenAI",
				"endpoint": "https://my-openai.openai.azure.com/", "tags": map[string]any{},
			},
		},
	})
}

func TestAPIManagementServicesMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "apim_services", "apimservices", map[string]azureRenderCase{
		"service with every field": {
			fixture: "apim-service.json",
			title:   "my-apim",
			spec: map[string]any{
				"name": "my-apim", "id": normalizedResourceID("Microsoft.ApiManagement/service", "my-apim"),
				"apiVersionConstraintMinApiVersion": "2021-08-01",
				"certificates":                      []any{map[string]any{"storeName": "Root", "encodedCertificate": nil}},
				"configurationApi":                  map[string]any{"legacyApi": "Disabled"},
				"createdAtUtc":                      time.Date(2025, time.January, 10, 9, 0, 0, 123456700, time.UTC),
				"customProperties":                  map[string]any{"Microsoft.WindowsAzure.ApiManagement.Gateway.Security.Protocols.Tls10": "False"},
				"dataApiUrl":                        "https://my-apim.data.azure-api.net",
				"developerPortalStatus":             "Enabled",
				"developerPortalUrl":                "https://my-apim.developer.azure-api.net",
				"disableGateway":                    false,
				"gatewayRegionalUrl":                "https://my-apim-westeurope-01.regional.azure-api.net",
				"gatewayUrl":                        "https://my-apim.azure-api.net",
				"legacyPortalStatus":                "Disabled",
				"managementApiUrl":                  "https://my-apim.management.azure-api.net",
				"notificationSenderEmail":           "apimgmt-noreply@example.com",
				"platformVersion":                   "stv2",
				"portalUrl":                         "https://my-apim.portal.azure-api.net",
				"provisioningState":                 "Succeeded",
				"publicIPAddresses":                 []any{"203.0.113.30"},
				"publicNetworkAccess":               "Enabled",
				"publisherEmail":                    "my-team@example.com",
				"publisherName":                     "My Team",
				"scmUrl":                            "https://my-apim.scm.azure-api.net",
				"tags":                              map[string]any{"team": "my-team"},
			},
		},
		"service with every field but the minimum api version": {
			fixture: "apim-service-unconstrained.json",
			title:   "my-unconstrained-apim",
			spec: map[string]any{
				"name": "my-unconstrained-apim", "id": normalizedResourceID("Microsoft.ApiManagement/service", "my-unconstrained-apim"),
				"apiVersionConstraintMinApiVersion": "",
				"certificates":                      []any{map[string]any{"storeName": "Root", "encodedCertificate": nil}},
				"configurationApi":                  map[string]any{"legacyApi": "Disabled"},
				"createdAtUtc":                      time.Date(2025, time.January, 10, 9, 0, 0, 123456700, time.UTC),
				"customProperties":                  map[string]any{"Microsoft.WindowsAzure.ApiManagement.Gateway.Security.Protocols.Tls10": "False"},
				"dataApiUrl":                        "https://my-apim.data.azure-api.net",
				"developerPortalStatus":             "Enabled",
				"developerPortalUrl":                "https://my-apim.developer.azure-api.net",
				"disableGateway":                    false,
				"gatewayRegionalUrl":                "https://my-apim-westeurope-01.regional.azure-api.net",
				"gatewayUrl":                        "https://my-apim.azure-api.net",
				"legacyPortalStatus":                "Disabled",
				"managementApiUrl":                  "https://my-apim.management.azure-api.net",
				"notificationSenderEmail":           "apimgmt-noreply@example.com",
				"platformVersion":                   "stv2",
				"portalUrl":                         "https://my-apim.portal.azure-api.net",
				"provisioningState":                 "Succeeded",
				"publicIPAddresses":                 []any{"203.0.113.30"},
				"publicNetworkAccess":               "Enabled",
				"publisherEmail":                    "my-team@example.com",
				"publisherName":                     "My Team",
				"scmUrl":                            "https://my-apim.scm.azure-api.net",
				"tags":                              map[string]any{"team": "my-team"},
			},
		},
		"consumption service without the optional fields": {
			fixture: "apim-service-minimal.json",
			title:   "my-consumption-apim",
			spec: map[string]any{
				"name": "my-consumption-apim", "id": normalizedResourceID("Microsoft.ApiManagement/service", "my-consumption-apim"),
				"apiVersionConstraintMinApiVersion": "",
				"certificates":                      []any{},
				"configurationApi":                  map[string]any{},
				"createdAtUtc":                      time.Date(2025, time.February, 1, 0, 0, 0, 0, time.UTC),
				"customProperties":                  map[string]any{},
				"dataApiUrl":                        "",
				"developerPortalStatus":             "Disabled",
				"developerPortalUrl":                "",
				"disableGateway":                    false,
				"gatewayRegionalUrl":                "",
				"gatewayUrl":                        "https://my-consumption-apim.azure-api.net",
				"legacyPortalStatus":                "Disabled",
				"managementApiUrl":                  "",
				"notificationSenderEmail":           "apimgmt-noreply@example.com",
				"platformVersion":                   "mtv1",
				"portalUrl":                         "",
				"provisioningState":                 "Succeeded",
				"publicIPAddresses":                 nil,
				"publicNetworkAccess":               "Enabled",
				"publisherEmail":                    "my-team@example.com",
				"publisherName":                     "My Team",
				"scmUrl":                            "",
				"tags":                              map[string]any{},
			},
		},
	})
}

func TestAPIManagementServicesMappingPublisherName(t *testing.T) {
	t.Parallel()

	m, mapping := loadAzureMapper(t, "apim_services")

	for _, publisherName := range []string{"Payments: core", "[legacy] team", "Team # old", "true", "1.10"} {
		t.Run(publisherName, func(t *testing.T) {
			t.Parallel()

			values := readAzureFixture(t, "apim-service.json")
			values["properties"].(map[string]any)["publisherName"] = publisherName
			normalizeResourceValues(logger.NewLogger(io.Discard), values, mapping.Type)
			data := resourceDataToEmit(mapping.Type, values, configuredTypes(mapping.Type), source.DataOperationUpsert, time.Time{})
			require.Len(t, data, 1)

			output, _, err := m.ApplyTemplates(data[0].Values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Equal(t, azureHash(normalizedResourceID("Microsoft.ApiManagement/service", "my-apim")), output.Identifier)
			require.Equal(t, publisherName, output.Spec["publisherName"])
		})
	}
}

func TestNotificationHubsNamespacesMapping(t *testing.T) {
	t.Parallel()

	assertAzureMapping(t, "notificationhubs_namespaces", "notificationhubsnamespaces", map[string]azureRenderCase{
		"active namespace": {
			fixture: "notificationhubnamespace.json",
			title:   "my-hub-namespace",
			spec: map[string]any{
				"name": "my-hub-namespace", "id": normalizedResourceID("Microsoft.NotificationHubs/namespaces", "my-hub-namespace"),
				"createdAt": time.Date(2025, time.April, 1, 8, 0, 0, 0, time.UTC), "critical": false, "enabled": true,
				"provisioningState": "Succeeded", "serviceBusEndpoint": "https://my-hub-namespace.servicebus.windows.net:443/",
				"status": "Active", "updatedAt": time.Date(2025, time.April, 2, 8, 0, 0, 0, time.UTC),
				"tags": map[string]any{"team": "my-team"},
			},
		},
	})
}

func TestNotificationHubsMapping(t *testing.T) {
	t.Parallel()

	namespaceID := normalizedResourceID("Microsoft.NotificationHubs/namespaces", "my-hub-namespace")
	hubID := func(name string) string { return namespaceID + "/notificationhubs/" + name }
	// the namespace URN is the one the namespaces mapping writes for the namespace
	partOfNamespace := func(name string) []mapper.ExtraMappedData {
		return []mapper.ExtraMappedData{azureRelationship(azureURN("NotificationHub", azureHash(hubID(name))), relationshipPartOf, azureURN("NotificationHubsNamespace", azureHash(namespaceID)))}
	}

	assertAzureMapping(t, "notificationhubs_notificationhubs", "notificationhubs", map[string]azureRenderCase{
		"hub with its name": {
			fixture: "notificationhub.json",
			title:   "my-hub-namespace/my-hub",
			spec: map[string]any{
				"name": "my-hub-namespace/my-hub", "id": hubID("my-hub"), "dailyMaxActiveDevices": 0,
				"hubName": "my-hub", "registrationTtl": "10675199.02:48:05.4775807", "tags": map[string]any{},
			},
			extras:    partOfNamespace("my-hub"),
			cascading: partOfNamespace("my-hub"),
		},
		"hub without its name": {
			fixture: "notificationhub-minimal.json",
			title:   "my-hub-namespace/my-other-hub",
			spec: map[string]any{
				"name": "my-hub-namespace/my-other-hub", "id": hubID("my-other-hub"), "dailyMaxActiveDevices": 100,
				"hubName": "", "registrationTtl": "90.00:00:00", "tags": map[string]any{},
			},
			extras:    partOfNamespace("my-other-hub"),
			cascading: partOfNamespace("my-other-hub"),
		},
	})
}
