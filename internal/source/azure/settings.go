// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azeventhubs/v2/checkpoints"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
)

// sourceSettings are the settings the source works with, and the clients options and credential
// built from them.
type sourceSettings struct {
	SubscriptionID string

	// EventHubConnectionString, when set, connects to the Event Hub instead of
	// EventHubNamespace with the credential.
	EventHubConnectionString string
	EventHubNamespace        string
	EventHubName             string
	EventHubConsumerGroup    string

	// CheckpointConnectionString, when set, connects to the checkpoint store instead of
	// CheckpointStorageAccount with the credential.
	CheckpointConnectionString string
	CheckpointStorageAccount   string
	CheckpointContainerName    string

	// credentials tell how the credential of the source is created.
	credentials credentials
	// syncError, when set, is the error a sync returns before creating its client: a setting it
	// needs is missing. It names the setting the way the configuration was given.
	syncError error
	// streamError, when set, is the error the event stream returns before creating its clients: a
	// setting it needs is missing or invalid. It names the setting the way the configuration was
	// given.
	streamError error

	azureCredentials        azcore.TokenCredential
	clients                 clientConstructors
	clientOptions           *arm.ClientOptions
	consumerClientOptions   *azeventhubs.ConsumerClientOptions
	checkpointClientOptions *azblob.ClientOptions
}

// clientConstructors create the Event Hub and Blob Storage clients of the event stream, with the
// signatures of the functions of the Azure SDK.
type clientConstructors struct {
	consumerFromConnectionString func(connectionString, eventHub, consumerGroup string, options *azeventhubs.ConsumerClientOptions) (*azeventhubs.ConsumerClient, error)
	consumer                     func(fullyQualifiedNamespace, eventHub, consumerGroup string, credential azcore.TokenCredential, options *azeventhubs.ConsumerClientOptions) (*azeventhubs.ConsumerClient, error)
	blobFromConnectionString     func(connectionString string, options *azblob.ClientOptions) (*azblob.Client, error)
	blob                         func(serviceURL string, credential azcore.TokenCredential, options *azblob.ClientOptions) (*azblob.Client, error)
}

// sdkClientConstructors returns the client constructors of the Azure SDK.
func sdkClientConstructors() clientConstructors {
	return clientConstructors{
		consumerFromConnectionString: azeventhubs.NewConsumerClientFromConnectionString,
		consumer:                     azeventhubs.NewConsumerClient,
		blobFromConnectionString:     azblob.NewClientFromConnectionString,
		blob:                         azblob.NewClient,
	}
}

func (c sourceSettings) checkpointServiceURL() string {
	if strings.Contains(c.CheckpointStorageAccount, ".blob.core.windows.net") {
		return c.CheckpointStorageAccount
	}

	return fmt.Sprintf("https://%s.blob.core.windows.net/", c.CheckpointStorageAccount)
}

func (c sourceSettings) eventHubFullyQualifiedNamespace() string {
	if strings.Contains(c.EventHubNamespace, ".servicebus.windows.net") {
		return c.EventHubNamespace
	}

	return c.EventHubNamespace + ".servicebus.windows.net"
}

func (c sourceSettings) setupEventStreamProcessors() (*azeventhubs.ConsumerClient, *azeventhubs.Processor, error) {
	eventHubClient, err := c.newEventHubClient(c.azureCredentials)
	if err != nil {
		return nil, nil, err
	}

	checkpointClient, err := c.newCheckpointClient(c.azureCredentials)
	if err != nil {
		return nil, nil, err
	}

	processor, err := azeventhubs.NewProcessor(eventHubClient, checkpointClient, nil)
	if err != nil {
		return nil, nil, err
	}

	return eventHubClient, processor, nil
}

func (c sourceSettings) newCheckpointClient(credentials azcore.TokenCredential) (azeventhubs.CheckpointStore, error) {
	var storageAccountClient *azblob.Client
	if c.CheckpointConnectionString != "" {
		client, err := c.clients.blobFromConnectionString(c.CheckpointConnectionString, c.checkpointClientOptions)
		if err != nil {
			return nil, err
		}
		storageAccountClient = client
	} else {
		client, err := c.clients.blob(c.checkpointServiceURL(), credentials, c.checkpointClientOptions)
		if err != nil {
			return nil, err
		}
		storageAccountClient = client
	}

	containerClient := storageAccountClient.ServiceClient().NewContainerClient(c.CheckpointContainerName)
	return checkpoints.NewBlobStore(containerClient, nil)
}

func (c sourceSettings) newEventHubClient(credentials azcore.TokenCredential) (*azeventhubs.ConsumerClient, error) {
	if c.EventHubConnectionString != "" {
		return c.clients.consumerFromConnectionString(
			c.EventHubConnectionString,
			c.EventHubName,
			c.EventHubConsumerGroup,
			c.consumerClientOptions,
		)
	}

	return c.clients.consumer(
		c.eventHubFullyQualifiedNamespace(),
		c.EventHubName,
		c.EventHubConsumerGroup,
		credentials,
		c.consumerClientOptions,
	)
}

func (c sourceSettings) azureGraphClient() (*armresourcegraph.Client, error) {
	return armresourcegraph.NewClient(c.azureCredentials, c.clientOptions)
}

func (c sourceSettings) azureClient() (*armresources.Client, error) {
	return armresources.NewClient(c.SubscriptionID, c.azureCredentials, c.clientOptions)
}
