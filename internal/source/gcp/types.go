// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"sync"
	"sync/atomic"

	asset "cloud.google.com/go/asset/apiv1"
	"cloud.google.com/go/pubsub/v2"
)

// pubSubSettings are the settings of the Pub/Sub subscription read in run mode.
type pubSubSettings struct {
	ProjectID      string
	SubscriptionID string
	// streamError, when set, is the error the event stream returns before creating the client: a
	// setting it needs is missing. It names the settings the way the configuration was given.
	streamError error
}

// assetSettings are the settings of the Cloud Asset listing of a sync.
type assetSettings struct {
	Parent string
	// syncError, when set, is the error a sync returns before creating the client: a setting it
	// needs is missing or invalid. It names the setting the way the configuration was given.
	syncError error
}

// Source wires Cloud Asset and Pub/Sub clients to satisfy source interfaces.
type Source struct {
	p *pubSubClient
	a *assetClient
}

// pubSubClient lazily initializes a Pub/Sub client.
type pubSubClient struct {
	settings    pubSubSettings
	credentials credentials
	newClient   newPubSubClientFunc
	tokenSource tokenSourceFunc

	c atomic.Pointer[pubsub.Client]
}

// assetClient lazily initializes a Cloud Asset client.
type assetClient struct {
	settings    assetSettings
	credentials credentials
	newClient   newAssetClientFunc
	tokenSource tokenSourceFunc

	startMutex sync.Mutex
	c          atomic.Pointer[asset.Client]
}
