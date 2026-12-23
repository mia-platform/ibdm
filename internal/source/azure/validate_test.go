// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"crypto/x509"
	"encoding/pem"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestValidateCredentials(t *testing.T) {
	t.Parallel()

	certificate := testCertificateAndKey(t)
	servicePrincipal := CredentialsParameters{TenantID: testTenantID, ClientID: testClientID}
	otherParameters := CredentialsParameters{TenantID: testTenantID, ClientID: testClientID, TokenFile: testTokenFile, ResourceID: testResourceID}
	everySecret := CredentialsSecrets{ClientSecret: secretRef(t, testClientSecret), Certificate: secretRef(t, certificate)}

	testCases := map[string]struct {
		connection      CredentialsConnection
		expectedMissing []string
		expectedInvalid []string
	}{
		"unknown method": {
			connection:      CredentialsConnection{AuthMethod: "azure-cli"},
			expectedInvalid: []string{"/source/connections/credentials/authMethod: must be one of default, client-secret, client-certificate, workload-identity or managed-identity"},
		},
		"empty method": {
			connection:      CredentialsConnection{},
			expectedInvalid: []string{"/source/connections/credentials/authMethod: must be one of default, client-secret, client-certificate, workload-identity or managed-identity"},
		},
		"default with the fields of the other methods": {
			connection: CredentialsConnection{AuthMethod: AuthMethodDefault, Parameters: otherParameters, Secrets: everySecret},
			expectedInvalid: []string{
				"/source/connections/credentials/parameters/tenant-id: not allowed",
				"/source/connections/credentials/parameters/client-id: not allowed",
				"/source/connections/credentials/parameters/token-file: not allowed",
				"/source/connections/credentials/parameters/resource-id: not allowed",
				"/source/connections/credentials/secrets/client-secret: not allowed",
				"/source/connections/credentials/secrets/certificate: not allowed",
			},
		},
		"client-secret without its fields": {
			connection: CredentialsConnection{AuthMethod: AuthMethodClientSecret},
			expectedMissing: []string{
				"/source/connections/credentials/parameters/tenant-id: required",
				"/source/connections/credentials/parameters/client-id: required",
				"/source/connections/credentials/secrets/client-secret: required",
			},
		},
		"client-secret with an invalid tenant": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodClientSecret,
				Parameters: CredentialsParameters{TenantID: "my tenant/", ClientID: testClientID},
				Secrets:    CredentialsSecrets{ClientSecret: secretRef(t, testClientSecret)},
			},
			expectedInvalid: []string{"/source/connections/credentials/parameters/tenant-id: not a valid tenant ID"},
		},
		"client-secret with the fields of the other methods": {
			connection: CredentialsConnection{AuthMethod: AuthMethodClientSecret, Parameters: otherParameters, Secrets: everySecret},
			expectedInvalid: []string{
				"/source/connections/credentials/parameters/token-file: not allowed",
				"/source/connections/credentials/parameters/resource-id: not allowed",
				"/source/connections/credentials/secrets/certificate: not allowed",
			},
		},
		"client-certificate without its fields": {
			connection: CredentialsConnection{AuthMethod: AuthMethodClientCertificate},
			expectedMissing: []string{
				"/source/connections/credentials/parameters/tenant-id: required",
				"/source/connections/credentials/parameters/client-id: required",
				"/source/connections/credentials/secrets/certificate: required",
			},
		},
		"client-certificate with an invalid certificate": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodClientCertificate,
				Parameters: servicePrincipal,
				Secrets:    CredentialsSecrets{Certificate: secretRef(t, "my-certificate")},
			},
			expectedInvalid: []string{"/source/connections/credentials/secrets/certificate: must hold a PEM certificate"},
		},
		"client-certificate with the fields of the other methods": {
			connection: CredentialsConnection{AuthMethod: AuthMethodClientCertificate, Parameters: otherParameters, Secrets: everySecret},
			expectedInvalid: []string{
				"/source/connections/credentials/parameters/token-file: not allowed",
				"/source/connections/credentials/parameters/resource-id: not allowed",
				"/source/connections/credentials/secrets/client-secret: not allowed",
			},
		},
		"workload-identity without its fields": {
			connection: CredentialsConnection{AuthMethod: AuthMethodWorkloadIdentity},
			expectedMissing: []string{
				"/source/connections/credentials/parameters/tenant-id: required",
				"/source/connections/credentials/parameters/client-id: required",
				"/source/connections/credentials/parameters/token-file: required",
			},
		},
		"workload-identity with a relative token file": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodWorkloadIdentity,
				Parameters: CredentialsParameters{TenantID: testTenantID, ClientID: testClientID, TokenFile: "tokens/my-token"},
			},
			expectedInvalid: []string{"/source/connections/credentials/parameters/token-file: must be an absolute path"},
		},
		"workload-identity with the fields of the other methods": {
			connection: CredentialsConnection{AuthMethod: AuthMethodWorkloadIdentity, Parameters: otherParameters, Secrets: everySecret},
			expectedInvalid: []string{
				"/source/connections/credentials/parameters/resource-id: not allowed",
				"/source/connections/credentials/secrets/client-secret: not allowed",
				"/source/connections/credentials/secrets/certificate: not allowed",
			},
		},
		"managed-identity with both identities": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodManagedIdentity,
				Parameters: CredentialsParameters{ClientID: testClientID, ResourceID: testResourceID},
			},
			expectedInvalid: []string{"/source/connections/credentials/parameters/resource-id: not allowed with client-id"},
		},
		"managed-identity with the fields of the other methods": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodManagedIdentity,
				Parameters: CredentialsParameters{TenantID: testTenantID, TokenFile: testTokenFile},
				Secrets:    everySecret,
			},
			expectedInvalid: []string{
				"/source/connections/credentials/parameters/tenant-id: not allowed",
				"/source/connections/credentials/parameters/token-file: not allowed",
				"/source/connections/credentials/secrets/client-secret: not allowed",
				"/source/connections/credentials/secrets/certificate: not allowed",
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := credentialsConfig(t, tc.connection).Validate(settings.ModeNone)
			assertFieldErrors(t, err, tc.expectedMissing, tc.expectedInvalid)
			assert.NotContains(t, err.Error(), testClientSecret, "a secret is never quoted")
			assert.NotContains(t, err.Error(), "PRIVATE KEY", "a key is never quoted")
		})
	}
}

func TestValidateRunConnections(t *testing.T) {
	t.Parallel()

	eventHub := func(method string, parameters EventHubParameters, connectionString string) EventHubConnection {
		connection := EventHubConnection{AuthMethod: method, Parameters: parameters}
		if connectionString != "" {
			connection.Secrets.ConnectionString = secretRef(t, connectionString)
		}
		return connection
	}
	checkpointStore := func(method string, parameters CheckpointStoreParameters, connectionString string) CheckpointStoreConnection {
		connection := CheckpointStoreConnection{AuthMethod: method, Parameters: parameters}
		if connectionString != "" {
			connection.Secrets.ConnectionString = secretRef(t, connectionString)
		}
		return connection
	}

	testCases := map[string]struct {
		eventHub        *EventHubConnection
		checkpointStore *CheckpointStoreConnection
		expectedMissing []string
		expectedInvalid []string
	}{
		"Event Hub without a method": {
			eventHub:        &EventHubConnection{Parameters: EventHubParameters{Name: testEventHub}},
			expectedMissing: []string{"/source/connections/eventHub/authMethod: required"},
		},
		"Event Hub with an unknown method": {
			eventHub:        &EventHubConnection{AuthMethod: AuthMethodDefault},
			expectedInvalid: []string{"/source/connections/eventHub/authMethod: must be one of connection-string or azure-identity"},
		},
		"Event Hub connection-string without its secret": {
			eventHub:        new(eventHub(AuthMethodConnectionString, EventHubParameters{Namespace: testNamespace}, "")),
			expectedMissing: []string{"/source/connections/eventHub/secrets/connection-string: required"},
			expectedInvalid: []string{"/source/connections/eventHub/parameters/namespace: not allowed"},
		},
		"Event Hub connection string that cannot be read": {
			eventHub:        new(eventHub(AuthMethodConnectionString, EventHubParameters{}, "Endpoint=sb://my-namespace.servicebus.windows.net/;SharedAccessKeyName=my-policy")),
			expectedInvalid: []string{"/source/connections/eventHub/secrets/connection-string: not a valid connection string"},
		},
		"Event Hub connection string with an empty EntityPath": {
			eventHub:        new(eventHub(AuthMethodConnectionString, EventHubParameters{}, testNamespaceConnectionString+";EntityPath=")),
			expectedInvalid: []string{"/source/connections/eventHub/secrets/connection-string: not a valid connection string"},
		},
		"Event Hub name missing from both": {
			eventHub:        new(eventHub(AuthMethodConnectionString, EventHubParameters{}, testNamespaceConnectionString)),
			expectedMissing: []string{"/source/connections/eventHub/parameters/name: required when the connection string has no EntityPath"},
		},
		"Event Hub name in both": {
			eventHub:        new(eventHub(AuthMethodConnectionString, EventHubParameters{Name: testEventHub}, testEventHubConnectionString)),
			expectedInvalid: []string{"/source/connections/eventHub/parameters/name: not allowed when the connection string has an EntityPath"},
		},
		"Event Hub azure-identity without its parameters": {
			eventHub: new(eventHub(AuthMethodAzureIdentity, EventHubParameters{}, testEventHubConnectionString)),
			expectedMissing: []string{
				"/source/connections/eventHub/parameters/name: required",
				"/source/connections/eventHub/parameters/namespace: required",
			},
			expectedInvalid: []string{"/source/connections/eventHub/secrets/connection-string: not allowed"},
		},
		"checkpoint store without a method": {
			checkpointStore: &CheckpointStoreConnection{Parameters: CheckpointStoreParameters{Container: testContainer}},
			expectedMissing: []string{"/source/connections/checkpointStore/authMethod: required"},
		},
		"checkpoint store with an unknown method": {
			checkpointStore: &CheckpointStoreConnection{AuthMethod: AuthMethodManagedIdentity},
			expectedInvalid: []string{"/source/connections/checkpointStore/authMethod: must be one of connection-string or azure-identity"},
		},
		"checkpoint store connection-string without its fields": {
			checkpointStore: new(checkpointStore(AuthMethodConnectionString, CheckpointStoreParameters{AccountName: testAccountName}, "")),
			expectedMissing: []string{
				"/source/connections/checkpointStore/secrets/connection-string: required",
				"/source/connections/checkpointStore/parameters/container: required",
			},
			expectedInvalid: []string{"/source/connections/checkpointStore/parameters/account-name: not allowed"},
		},
		"checkpoint store connection string that cannot be read": {
			checkpointStore: new(checkpointStore(AuthMethodConnectionString, CheckpointStoreParameters{Container: testContainer}, "AccountName=mystorage;AccountKey=not-a-real-key")),
			expectedInvalid: []string{"/source/connections/checkpointStore/secrets/connection-string: not a valid connection string"},
		},
		"checkpoint store azure-identity without its parameters": {
			checkpointStore: new(checkpointStore(AuthMethodAzureIdentity, CheckpointStoreParameters{}, testBlobConnectionString)),
			expectedMissing: []string{
				"/source/connections/checkpointStore/parameters/account-name: required",
				"/source/connections/checkpointStore/parameters/container: required",
			},
			expectedInvalid: []string{"/source/connections/checkpointStore/secrets/connection-string: not allowed"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := runConfig(t)
			if tc.eventHub != nil {
				cfg.Connections.EventHub = *tc.eventHub
			}
			if tc.checkpointStore != nil {
				cfg.Connections.CheckpointStore = *tc.checkpointStore
			}
			for _, mode := range allModes {
				err := cfg.Validate(mode)
				assertFieldErrors(t, err, tc.expectedMissing, tc.expectedInvalid)
				assert.NotContains(t, err.Error(), "not-a-real", "a connection string is never quoted")
			}
		})
	}
}

func TestValidateSettings(t *testing.T) {
	t.Parallel()

	cfg := runConfig(t)
	cfg.SubscriptionID = ""
	cfg.EventHub.ConsumerGroup = ""
	assertFieldErrors(t, cfg.Validate(settings.ModeNone), []string{
		"/source/subscriptionId: required",
		"/source/eventHub/consumerGroup: required",
	}, nil)
}

func TestCertificateProblem(t *testing.T) {
	t.Parallel()

	rsaKey := testRSAKey(t)
	certificate := testCertificate(t, rsaKey)
	key := testPrivateKey(t, rsaKey)
	ecKey := testECKey(t)
	pkcs1Key := string(pem.EncodeToMemory(&pem.Block{Type: pemRSAPrivateKey, Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}))
	encryptedKey := strings.ReplaceAll(key, pemPrivateKey, "ENCRYPTED "+pemPrivateKey)
	brokenCertificate := string(pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: []byte("my-certificate")}))
	brokenKey := string(pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: []byte("my-key")}))

	testCases := map[string]struct {
		content         string
		expectedMessage string
	}{
		"certificate and PKCS #8 key":       {content: certificate + key},
		"key first":                         {content: key + certificate},
		"certificate and PKCS #1 key":       {content: certificate + pkcs1Key},
		"certificate chain":                 {content: certificate + testCertificate(t, testRSAKey(t)) + key},
		"not PEM":                           {content: "my-certificate", expectedMessage: msgCertificate},
		"key only":                          {content: key, expectedMessage: msgCertificate},
		"certificate that cannot be parsed": {content: brokenCertificate + key, expectedMessage: msgCertificate},
		"certificate only":                  {content: certificate, expectedMessage: msgPrivateKey},
		"encrypted key":                     {content: certificate + encryptedKey, expectedMessage: msgPrivateKey},
		"two keys":                          {content: certificate + key + key, expectedMessage: msgPrivateKey},
		"key that cannot be parsed":         {content: certificate + brokenKey, expectedMessage: msgPrivateKey},
		"elliptic curve key":                {content: testCertificate(t, ecKey) + testPrivateKey(t, ecKey), expectedMessage: msgCertificateKey},
		"key of another certificate":        {content: testCertificate(t, testRSAKey(t)) + key, expectedMessage: msgCertificateKey},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.expectedMessage, certificateProblem([]byte(tc.content)))
		})
	}
}

// assertFieldErrors checks that err joins exactly one field error per expected message, matching
// settings.ErrMissingSetting for expectedMissing and settings.ErrInvalidSetting for
// expectedInvalid.
func assertFieldErrors(t *testing.T, err error, expectedMissing, expectedInvalid []string) {
	t.Helper()

	require.Error(t, err)
	joined, ok := err.(interface{ Unwrap() []error })
	require.True(t, ok, "Validate joins its errors")

	joinedErrs := joined.Unwrap()
	messages := make([]string, 0, len(joinedErrs))
	for _, fieldErr := range joinedErrs {
		var field settings.FieldError
		require.ErrorAs(t, fieldErr, &field)
		messages = append(messages, field.Error())
		if slices.Contains(expectedMissing, field.Error()) {
			assert.ErrorIs(t, fieldErr, settings.ErrMissingSetting, field.Error())
		} else {
			assert.ErrorIs(t, fieldErr, settings.ErrInvalidSetting, field.Error())
		}
	}
	assert.ElementsMatch(t, append(slices.Clone(expectedMissing), expectedInvalid...), messages)
}
