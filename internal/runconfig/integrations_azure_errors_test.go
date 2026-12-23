// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestLoadAzureDocumentErrors(t *testing.T) {
	t.Parallel()

	secretPath := secretFile(t, "client-secret", testTokenValue)
	clientSecret := `{"client-secret": ` + fileSecret(secretPath) + `}`
	servicePrincipal := `{"tenant-id": "` + azureTenantID + `", "client-id": "` + azureClientID + `"}`
	connectionStringPath := secretFile(t, "event-hub-connection-string", azureEventHubConnectionString)
	invalidConnectionStringPath := secretFile(t, "blob-connection-string", "AccountName=mystorage;AccountKey=not-a-real-key")
	credentials := func(connection string) string {
		return `"connections": {"credentials": ` + connection + `}`
	}

	testCases := map[string]struct {
		document           string
		mode               settings.Mode
		expectedViolations []settings.FieldError
	}{
		"unknown credentials method": {
			document: azureDocument(credentials(`{"authMethod": "azure-cli", "parameters": {"tenant-id": "` + azureTenantID + `"}}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/authMethod", Message: "value must be one of 'default', 'client-secret', 'client-certificate', 'workload-identity', 'managed-identity'"},
			},
		},
		"credentials without a method": {
			document: azureDocument(credentials(`{}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/authMethod", Message: "required"},
			},
		},
		"default with the fields of the other methods": {
			document: azureDocument(credentials(`{"authMethod": "default", "parameters": ` + servicePrincipal + `, "secrets": ` + clientSecret + `}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/parameters/client-id", Message: "not allowed"},
				{Path: "/source/connections/credentials/parameters/tenant-id", Message: "not allowed"},
				{Path: "/source/connections/credentials/secrets/client-secret", Message: "not allowed"},
			},
		},
		"client-secret without its secret": {
			document: azureDocument(credentials(`{"authMethod": "client-secret", "parameters": ` + servicePrincipal + `}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/secrets", Message: "required"},
			},
		},
		"client-secret without a tenant": {
			document: azureDocument(credentials(`{"authMethod": "client-secret", "parameters": {"client-id": "` + azureClientID + `"}, "secrets": ` + clientSecret + `}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/parameters/tenant-id", Message: "required"},
			},
		},
		"client-secret with an invalid tenant": {
			document: azureDocument(credentials(`{"authMethod": "client-secret", "parameters": {"tenant-id": "my tenant", "client-id": "` + azureClientID + `"}, "secrets": ` + clientSecret + `}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/parameters/tenant-id", Message: "not a valid tenant ID"},
			},
		},
		"client-certificate with a secret that is not a certificate": {
			document: azureDocument(credentials(`{"authMethod": "client-certificate", "parameters": ` + servicePrincipal + `, "secrets": {"certificate": ` + fileSecret(secretPath) + `}}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/secrets/certificate", Message: "must hold a PEM certificate"},
			},
		},
		"workload-identity without a token file": {
			document: azureDocument(credentials(`{"authMethod": "workload-identity", "parameters": ` + servicePrincipal + `}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/parameters/token-file", Message: "required"},
			},
		},
		"workload-identity with a relative token file": {
			document: azureDocument(credentials(`{"authMethod": "workload-identity", "parameters": {"tenant-id": "` + azureTenantID + `", "client-id": "` + azureClientID + `", "token-file": "tokens/my-token"}}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/parameters/token-file", Message: "must be an absolute path"},
			},
		},
		"managed-identity with both identities": {
			document: azureDocument(credentials(`{"authMethod": "managed-identity", "parameters": {"client-id": "` + azureClientID + `", "resource-id": "` + azureResourceID + `"}}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/parameters/resource-id", Message: "not allowed with client-id"},
			},
		},
		"managed-identity with a token file": {
			document: azureDocument(credentials(`{"authMethod": "managed-identity", "parameters": {"token-file": "` + azureTokenFile + `"}}`)),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/credentials/parameters/token-file", Message: "not allowed"},
			},
		},
		"Event Hub without a method": {
			document: azureDocument(`"connections": {"eventHub": {"parameters": {"name": "my-hub"}}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/eventHub/authMethod", Message: "required"},
			},
		},
		"Event Hub with a method of the credentials": {
			document: azureDocument(`"connections": {"eventHub": {"authMethod": "managed-identity"}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/eventHub/authMethod", Message: "value must be one of 'connection-string', 'azure-identity'"},
			},
		},
		"Event Hub named twice": {
			document: azureDocument(`"connections": {"eventHub": {"authMethod": "connection-string", "parameters": {"name": "my-hub"}, "secrets": {"connection-string": ` + fileSecret(connectionStringPath) + `}}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/eventHub/parameters/name", Message: "not allowed when the connection string has an EntityPath"},
			},
		},
		"Event Hub azure-identity without a namespace": {
			document: azureDocument(`"connections": {"eventHub": {"authMethod": "azure-identity", "parameters": {"name": "my-hub"}}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/eventHub/parameters/namespace", Message: "required"},
			},
		},
		"checkpoint store with a connection string that cannot be read": {
			document: azureDocument(`"connections": {"checkpointStore": {"authMethod": "connection-string", "parameters": {"container": "my-container"}, "secrets": {"connection-string": ` + fileSecret(invalidConnectionStringPath) + `}}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/checkpointStore/secrets/connection-string", Message: "not a valid connection string"},
			},
		},
		"checkpoint store azure-identity with a connection string": {
			document: azureDocument(`"connections": {"checkpointStore": {"authMethod": "azure-identity", "parameters": {"container": "my-container", "account-name": "mystorage"}, "secrets": {"connection-string": ` + fileSecret(connectionStringPath) + `}}}`),
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/checkpointStore/secrets/connection-string", Message: "not allowed"},
			},
		},
		"schema violations of the settings": {
			document: `{"version": 1, "source": {"type": "azure", "subscriptionId": "", "eventHub": {"consumerGroup": "", "name": "my-hub"}}, "destination": {"type": "stdout"}}`,
			expectedViolations: []settings.FieldError{
				{Path: "/source/eventHub/consumerGroup", Message: "must not be empty"},
				{Path: "/source/eventHub/name", Message: "unknown field"},
				{Path: "/source/subscriptionId", Message: "must not be empty"},
			},
		},
		"no subscription": {
			document: `{"version": 1, "source": {"type": "azure"}, "destination": {"type": "stdout"}}`,
			mode:     settings.ModeSync,
			expectedViolations: []settings.FieldError{
				{Path: "/source/subscriptionId", Message: "required"},
			},
		},
		"run mode without the run connections": {
			document: azureDocument(""),
			mode:     settings.ModeRun,
			expectedViolations: []settings.FieldError{
				{Path: "/source/connections/eventHub", Message: "required in run mode"},
				{Path: "/source/connections/checkpointStore", Message: "required in run mode"},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(strings.NewReader(tc.document), LoadOptions{Mode: tc.mode})
			require.ErrorIs(t, err, settings.ErrInvalidConfiguration)
			assert.Equal(t, tc.expectedViolations, settings.FieldErrors(err))
			assert.NotContains(t, err.Error(), testTokenValue, "errors never contain a secret")
			assert.NotContains(t, err.Error(), "not-a-real", "errors never contain a connection string")
			assert.NotContains(t, err.Error(), secretPath, "errors never contain the reference of a secret")
		})
	}
}
