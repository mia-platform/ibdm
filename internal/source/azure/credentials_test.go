// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"crypto"
	"crypto/x509"
	"errors"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	fakeazcore "github.com/Azure/azure-sdk-for-go/sdk/azcore/fake"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

var errFakeCredential = errors.New("fake credential not created")

// credentialCall is a call of one of the credential constructors.
type credentialCall struct {
	constructor  string
	tenantID     string
	clientID     string
	clientSecret string
	certificates []*x509.Certificate
	key          crypto.PrivateKey
	workload     *azidentity.WorkloadIdentityCredentialOptions
	managed      *azidentity.ManagedIdentityCredentialOptions
}

// credentialRecorder records the calls of its credential constructors and returns its credential,
// or err when set.
type credentialRecorder struct {
	credential azcore.TokenCredential
	err        error
	calls      []credentialCall
}

func (r *credentialRecorder) record(call credentialCall) (azcore.TokenCredential, error) {
	r.calls = append(r.calls, call)
	if r.err != nil {
		return nil, r.err
	}
	return r.credential, nil
}

func (r *credentialRecorder) constructors() credentialConstructors {
	return credentialConstructors{
		newDefault: func(options *azidentity.DefaultAzureCredentialOptions) (azcore.TokenCredential, error) {
			if options != nil {
				return nil, errors.New("the default credential chain gets no options")
			}
			return r.record(credentialCall{constructor: AuthMethodDefault})
		},
		newClientSecret: func(tenantID, clientID, clientSecret string, options *azidentity.ClientSecretCredentialOptions) (azcore.TokenCredential, error) {
			if options != nil {
				return nil, errors.New("the client secret credential gets no options")
			}
			return r.record(credentialCall{constructor: AuthMethodClientSecret, tenantID: tenantID, clientID: clientID, clientSecret: clientSecret})
		},
		newClientCertificate: func(tenantID, clientID string, certs []*x509.Certificate, key crypto.PrivateKey, options *azidentity.ClientCertificateCredentialOptions) (azcore.TokenCredential, error) {
			if options != nil {
				return nil, errors.New("the client certificate credential gets no options")
			}
			return r.record(credentialCall{constructor: AuthMethodClientCertificate, tenantID: tenantID, clientID: clientID, certificates: certs, key: key})
		},
		newWorkloadIdentity: func(options *azidentity.WorkloadIdentityCredentialOptions) (azcore.TokenCredential, error) {
			return r.record(credentialCall{constructor: AuthMethodWorkloadIdentity, workload: options})
		},
		newManagedIdentity: func(options *azidentity.ManagedIdentityCredentialOptions) (azcore.TokenCredential, error) {
			return r.record(credentialCall{constructor: AuthMethodManagedIdentity, managed: options})
		},
	}
}

func TestCredentialOfEachMethod(t *testing.T) {
	t.Parallel()

	certificate := testCertificateAndKey(t)
	certificates, key, err := azidentity.ParseCertificates([]byte(certificate), nil)
	require.NoError(t, err)

	testCases := map[string]struct {
		connection   CredentialsConnection
		expectedCall credentialCall
	}{
		"default": {
			connection:   CredentialsConnection{AuthMethod: AuthMethodDefault},
			expectedCall: credentialCall{constructor: AuthMethodDefault},
		},
		"client-secret": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodClientSecret,
				Parameters: CredentialsParameters{TenantID: testTenantID, ClientID: testClientID},
				Secrets:    CredentialsSecrets{ClientSecret: secretRef(t, testClientSecret)},
			},
			expectedCall: credentialCall{constructor: AuthMethodClientSecret, tenantID: testTenantID, clientID: testClientID, clientSecret: testClientSecret},
		},
		"client-certificate": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodClientCertificate,
				Parameters: CredentialsParameters{TenantID: testTenantID, ClientID: testClientID},
				Secrets:    CredentialsSecrets{Certificate: secretRef(t, certificate)},
			},
			expectedCall: credentialCall{constructor: AuthMethodClientCertificate, tenantID: testTenantID, clientID: testClientID, certificates: certificates, key: key},
		},
		"workload-identity": {
			connection: CredentialsConnection{
				AuthMethod: AuthMethodWorkloadIdentity,
				Parameters: CredentialsParameters{TenantID: testTenantID, ClientID: testClientID, TokenFile: testTokenFile},
			},
			expectedCall: credentialCall{constructor: AuthMethodWorkloadIdentity, workload: &azidentity.WorkloadIdentityCredentialOptions{
				TenantID:      testTenantID,
				ClientID:      testClientID,
				TokenFilePath: testTokenFile,
			}},
		},
		"system-assigned managed-identity": {
			connection:   CredentialsConnection{AuthMethod: AuthMethodManagedIdentity},
			expectedCall: credentialCall{constructor: AuthMethodManagedIdentity, managed: &azidentity.ManagedIdentityCredentialOptions{}},
		},
		"managed-identity with a client id": {
			connection: CredentialsConnection{AuthMethod: AuthMethodManagedIdentity, Parameters: CredentialsParameters{ClientID: testClientID}},
			expectedCall: credentialCall{constructor: AuthMethodManagedIdentity, managed: &azidentity.ManagedIdentityCredentialOptions{
				ID: azidentity.ClientID(testClientID),
			}},
		},
		"managed-identity with a resource id": {
			connection: CredentialsConnection{AuthMethod: AuthMethodManagedIdentity, Parameters: CredentialsParameters{ResourceID: testResourceID}},
			expectedCall: credentialCall{constructor: AuthMethodManagedIdentity, managed: &azidentity.ManagedIdentityCredentialOptions{
				ID: azidentity.ResourceID(testResourceID),
			}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := credentialsConfig(t, tc.connection)
			require.NoError(t, cfg.Validate(settings.ModeNone))
			recorder := &credentialRecorder{credential: &fakeazcore.TokenCredential{}}

			src, err := newSource(cfg.resolve(), recorder.constructors(), sdkClientConstructors())
			require.NoError(t, err)
			assert.Equal(t, []credentialCall{tc.expectedCall}, recorder.calls, "one credential, of the method")
			assert.Same(t, recorder.credential, src.azureCredentials, "the source uses the credential")
		})
	}
}

func TestCredentialFailure(t *testing.T) {
	t.Parallel()

	recorder := &credentialRecorder{err: errFakeCredential}
	src, err := newSource(runConfig(t).resolve(), recorder.constructors(), sdkClientConstructors())
	require.ErrorIs(t, err, ErrAzureSource)
	require.ErrorIs(t, err, errFakeCredential)
	assert.Nil(t, src)
}

func TestCredentialWithAnInvalidCertificate(t *testing.T) {
	t.Parallel()

	recorder := &credentialRecorder{credential: &fakeazcore.TokenCredential{}}
	creds := credentials{method: AuthMethodClientCertificate, tenantID: testTenantID, clientID: testClientID, certificate: []byte("my-certificate")}
	_, err := creds.newTokenCredential(recorder.constructors())
	require.ErrorIs(t, err, errInvalidCertificate)
	assert.Empty(t, recorder.calls)
}

// TestAzureIdentityAcceptsTheOptions creates real credentials of every method from valid inputs:
// creating a credential reads its inputs and sends no request.
func TestAzureIdentityAcceptsTheOptions(t *testing.T) {
	t.Parallel()

	testCases := map[string]credentials{
		"client-secret":      {method: AuthMethodClientSecret, tenantID: testTenantID, clientID: testClientID, clientSecret: testClientSecret},
		"client-certificate": {method: AuthMethodClientCertificate, tenantID: testTenantID, clientID: testClientID, certificate: []byte(testCertificateAndKey(t))},
		"workload-identity":  {method: AuthMethodWorkloadIdentity, tenantID: testTenantID, clientID: testClientID, tokenFile: testTokenFile},
		"managed-identity":   {method: AuthMethodManagedIdentity, resourceID: testResourceID},
	}

	for name, creds := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			credential, err := creds.newTokenCredential(sdkCredentialConstructors())
			require.NoError(t, err)
			assert.NotNil(t, credential)
		})
	}
}

// clientCall is a call of one of the Event Hub and Blob Storage client constructors.
type clientCall struct {
	constructor      string
	connectionString string
	address          string
	eventHub         string
	consumerGroup    string
	credential       azcore.TokenCredential
}

// clientRecorder records the calls of its client constructors and creates the clients with the
// Azure SDK, which sends no request.
type clientRecorder struct {
	calls []clientCall
}

func (r *clientRecorder) constructors() clientConstructors {
	sdk := sdkClientConstructors()
	return clientConstructors{
		consumerFromConnectionString: func(connectionString, eventHub, consumerGroup string, options *azeventhubs.ConsumerClientOptions) (*azeventhubs.ConsumerClient, error) {
			r.calls = append(r.calls, clientCall{constructor: "consumerFromConnectionString", connectionString: connectionString, eventHub: eventHub, consumerGroup: consumerGroup})
			return sdk.consumerFromConnectionString(connectionString, eventHub, consumerGroup, options)
		},
		consumer: func(fullyQualifiedNamespace, eventHub, consumerGroup string, credential azcore.TokenCredential, options *azeventhubs.ConsumerClientOptions) (*azeventhubs.ConsumerClient, error) {
			r.calls = append(r.calls, clientCall{constructor: "consumer", address: fullyQualifiedNamespace, eventHub: eventHub, consumerGroup: consumerGroup, credential: credential})
			return sdk.consumer(fullyQualifiedNamespace, eventHub, consumerGroup, credential, options)
		},
		blobFromConnectionString: func(connectionString string, options *azblob.ClientOptions) (*azblob.Client, error) {
			r.calls = append(r.calls, clientCall{constructor: "blobFromConnectionString", connectionString: connectionString})
			return sdk.blobFromConnectionString(connectionString, options)
		},
		blob: func(serviceURL string, credential azcore.TokenCredential, options *azblob.ClientOptions) (*azblob.Client, error) {
			r.calls = append(r.calls, clientCall{constructor: "blob", address: serviceURL, credential: credential})
			return sdk.blob(serviceURL, credential, options)
		},
	}
}

func TestRunClientsOfEachMethod(t *testing.T) {
	t.Parallel()

	credential := &fakeazcore.TokenCredential{}
	testCases := map[string]struct {
		eventHub        EventHubConnection
		checkpointStore CheckpointStoreConnection
		expectedCalls   []clientCall
	}{
		"connection strings": {
			eventHub: EventHubConnection{
				AuthMethod: AuthMethodConnectionString,
				Parameters: EventHubParameters{Name: testEventHub},
				Secrets:    EventHubSecrets{ConnectionString: secretRef(t, testNamespaceConnectionString)},
			},
			checkpointStore: CheckpointStoreConnection{
				AuthMethod: AuthMethodConnectionString,
				Parameters: CheckpointStoreParameters{Container: testContainer},
				Secrets:    CheckpointStoreSecrets{ConnectionString: secretRef(t, testBlobConnectionString)},
			},
			expectedCalls: []clientCall{
				{constructor: "consumerFromConnectionString", connectionString: testNamespaceConnectionString, eventHub: testEventHub, consumerGroup: DefaultConsumerGroup},
				{constructor: "blobFromConnectionString", connectionString: testBlobConnectionString},
			},
		},
		"azure identity": {
			eventHub: EventHubConnection{
				AuthMethod: AuthMethodAzureIdentity,
				Parameters: EventHubParameters{Name: testEventHub, Namespace: testNamespace},
			},
			checkpointStore: CheckpointStoreConnection{
				AuthMethod: AuthMethodAzureIdentity,
				Parameters: CheckpointStoreParameters{Container: testContainer, AccountName: testAccountName},
			},
			expectedCalls: []clientCall{
				{constructor: "consumer", address: "my-namespace.servicebus.windows.net", eventHub: testEventHub, consumerGroup: DefaultConsumerGroup, credential: credential},
				{constructor: "blob", address: "https://mystorage.blob.core.windows.net/", credential: credential},
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg := runConfig(t)
			cfg.Connections.EventHub = tc.eventHub
			cfg.Connections.CheckpointStore = tc.checkpointStore
			require.NoError(t, cfg.Validate(settings.ModeRun))
			clients := &clientRecorder{}

			src, err := newSource(cfg.resolve(), (&credentialRecorder{credential: credential}).constructors(), clients.constructors())
			require.NoError(t, err)
			client, processor, err := src.setupEventStreamProcessors()
			require.NoError(t, err)
			require.NotNil(t, processor)
			require.NoError(t, client.Close(t.Context()))
			assert.Equal(t, tc.expectedCalls, clients.calls)
		})
	}
}
