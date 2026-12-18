// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	// AuthMethodServiceAccountToken connects to the API server at the api-server parameter with the
	// bearer token of a ServiceAccount.
	AuthMethodServiceAccountToken = "service-account-token"
	// AuthMethodKubeconfig connects with the cluster and the user of a context of a kubeconfig, given
	// as content. Users that run a command (exec) or an authentication plugin (auth-provider) are
	// refused.
	AuthMethodKubeconfig = "kubeconfig"
)

// Connection is where the cluster is and who ibdm reads it as, in the shape of a connection of a
// connection registry: its parameters and secrets use kebab-case names. Each authentication method
// takes its own parameters and secrets.
type Connection struct {
	settings.ConnectionMetadata

	// AuthMethod is the authentication method: AuthMethodServiceAccountToken or
	// AuthMethodKubeconfig.
	AuthMethod string `json:"authMethod"`
	// Parameters are the settings of the connection that are not secret.
	Parameters ConnectionParameters `json:"parameters"`
	// Secrets are the credentials of the connection.
	Secrets ConnectionSecrets `json:"secrets"`
}

// ConnectionParameters are the settings of the connection that are not secret.
type ConnectionParameters struct {
	// ClusterName is the name given to the cluster item. When empty, it is the host of the API
	// server, without scheme and port. It applies to every authentication method.
	ClusterName string `json:"cluster-name,omitempty"`
	// APIServer is the URL of the API server, used as written: it is part of the identifier of
	// every item. Only for AuthMethodServiceAccountToken, which requires it.
	APIServer string `json:"api-server,omitempty"`
	// CACert is the PEM certificate, or bundle of certificates, of the certificate authority of
	// the API server. When empty, the system trust store is used. Only for
	// AuthMethodServiceAccountToken.
	CACert string `json:"ca-cert,omitempty"`
	// InsecureSkipVerify skips the verification of the certificate of the API server. Only for
	// AuthMethodServiceAccountToken, and not together with CACert.
	InsecureSkipVerify bool `json:"insecure-skip-verify,omitempty"`
	// Context is the context of the kubeconfig to use. When empty, the current context of the
	// kubeconfig is used. Only for AuthMethodKubeconfig.
	Context string `json:"context,omitempty"`
}

// ConnectionSecrets are the credentials of the connection. Each authentication method takes
// exactly one of them.
type ConnectionSecrets struct {
	// BearerToken is the token of the ServiceAccount. Only for AuthMethodServiceAccountToken, which
	// requires it.
	BearerToken secret.Ref `json:"bearer-token"`
	// Kubeconfig is the content of the kubeconfig, not its path. Only for AuthMethodKubeconfig,
	// which requires it.
	Kubeconfig secret.Ref `json:"kubeconfig"`
}
