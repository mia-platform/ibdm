// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package azure

import (
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

// errInvalidCertificate reports a certificate the credential cannot be created with. The
// certificate is checked by Config.Validate first, so it only reports a configuration that was
// not validated.
var errInvalidCertificate = errors.New("cannot read the client certificate and its private key")

// Types of the PEM blocks of a client certificate that ParseCertificates reads.
const (
	pemCertificate      = "CERTIFICATE"
	pemPrivateKey       = "PRIVATE KEY"
	pemRSAPrivateKey    = "RSA PRIVATE KEY"
	expectedPrivateKeys = 1
)

// credentials tell how the credential of the source is created. The zero value, as
// AuthMethodDefault, uses the default credential chain of the Azure SDK.
type credentials struct {
	// method is the authentication method of the credentials connection; empty is
	// AuthMethodDefault.
	method string
	// tenantID and clientID are the service principal or the workload identity; clientID is also
	// the optional user-assigned identity of AuthMethodManagedIdentity.
	tenantID string
	clientID string
	// clientSecret is the secret of AuthMethodClientSecret.
	clientSecret string
	// certificate is the PEM certificate and private key of AuthMethodClientCertificate.
	certificate []byte
	// tokenFile is the federated token file of AuthMethodWorkloadIdentity.
	tokenFile string
	// resourceID is the optional user-assigned identity of AuthMethodManagedIdentity.
	resourceID string
}

// String returns the authentication method only, so that a secret never reaches a log or an
// error.
func (c credentials) String() string {
	return "credentials(" + c.method + ")"
}

// GoString returns the same as String.
func (c credentials) GoString() string {
	return c.String()
}

// credentialConstructors create the credential of each authentication method, as the functions
// of azidentity with the same name.
type credentialConstructors struct {
	newDefault           func(options *azidentity.DefaultAzureCredentialOptions) (azcore.TokenCredential, error)
	newClientSecret      func(tenantID, clientID, clientSecret string, options *azidentity.ClientSecretCredentialOptions) (azcore.TokenCredential, error)
	newClientCertificate func(tenantID, clientID string, certs []*x509.Certificate, key crypto.PrivateKey, options *azidentity.ClientCertificateCredentialOptions) (azcore.TokenCredential, error)
	newWorkloadIdentity  func(options *azidentity.WorkloadIdentityCredentialOptions) (azcore.TokenCredential, error)
	newManagedIdentity   func(options *azidentity.ManagedIdentityCredentialOptions) (azcore.TokenCredential, error)
}

// sdkCredentialConstructors returns the credential constructors of azidentity.
func sdkCredentialConstructors() credentialConstructors {
	return credentialConstructors{
		newDefault: func(options *azidentity.DefaultAzureCredentialOptions) (azcore.TokenCredential, error) {
			return tokenCredential(azidentity.NewDefaultAzureCredential(options))
		},
		newClientSecret: func(tenantID, clientID, clientSecret string, options *azidentity.ClientSecretCredentialOptions) (azcore.TokenCredential, error) {
			return tokenCredential(azidentity.NewClientSecretCredential(tenantID, clientID, clientSecret, options))
		},
		newClientCertificate: func(tenantID, clientID string, certs []*x509.Certificate, key crypto.PrivateKey, options *azidentity.ClientCertificateCredentialOptions) (azcore.TokenCredential, error) {
			return tokenCredential(azidentity.NewClientCertificateCredential(tenantID, clientID, certs, key, options))
		},
		newWorkloadIdentity: func(options *azidentity.WorkloadIdentityCredentialOptions) (azcore.TokenCredential, error) {
			return tokenCredential(azidentity.NewWorkloadIdentityCredential(options))
		},
		newManagedIdentity: func(options *azidentity.ManagedIdentityCredentialOptions) (azcore.TokenCredential, error) {
			return tokenCredential(azidentity.NewManagedIdentityCredential(options))
		},
	}
}

// tokenCredential returns credential as an azcore.TokenCredential, or a nil interface when err is
// set, so that a failed constructor never yields a non-nil interface holding a nil pointer.
func tokenCredential[C azcore.TokenCredential](credential C, err error) (azcore.TokenCredential, error) {
	if err != nil {
		return nil, err
	}
	return credential, nil
}

// newTokenCredential creates the credential of the authentication method with constructors. The
// ids, token file and certificate go to the constructor explicitly, so that, except for
// AuthMethodDefault, the Azure SDK reads none of the AZURE_CLIENT_ID, AZURE_TENANT_ID and
// AZURE_FEDERATED_TOKEN_FILE variables.
func (c credentials) newTokenCredential(constructors credentialConstructors) (azcore.TokenCredential, error) {
	switch c.method {
	case AuthMethodClientSecret:
		return constructors.newClientSecret(c.tenantID, c.clientID, c.clientSecret, nil)
	case AuthMethodClientCertificate:
		certs, key, err := azidentity.ParseCertificates(c.certificate, nil)
		if err != nil {
			return nil, errInvalidCertificate
		}
		return constructors.newClientCertificate(c.tenantID, c.clientID, certs, key, nil)
	case AuthMethodWorkloadIdentity:
		return constructors.newWorkloadIdentity(&azidentity.WorkloadIdentityCredentialOptions{
			TenantID:      c.tenantID,
			ClientID:      c.clientID,
			TokenFilePath: c.tokenFile,
		})
	case AuthMethodManagedIdentity:
		options := &azidentity.ManagedIdentityCredentialOptions{}
		switch {
		case c.clientID != "":
			options.ID = azidentity.ClientID(c.clientID)
		case c.resourceID != "":
			options.ID = azidentity.ResourceID(c.resourceID)
		}
		return constructors.newManagedIdentity(options)
	default:
		return constructors.newDefault(nil)
	}
}

// validTenantID reports whether tenantID has only the characters azidentity accepts in a tenant:
// ASCII letters, digits, '-' and '.'.
func validTenantID(tenantID string) bool {
	if tenantID == "" {
		return false
	}
	for _, r := range tenantID {
		switch {
		case '0' <= r && r <= '9', 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

// certificateProblem returns what is wrong with content as the PEM certificate and unencrypted
// private key of a service principal, or the empty string. It reads content with
// azidentity.ParseCertificates, as the credential does, and checks that the key is an RSA key
// matching one of the certificates, which the credential requires. The messages never quote the
// content.
func certificateProblem(content []byte) string {
	blocks := pemBlocks(content)
	if countCertificates(blocks) == 0 {
		return msgCertificate
	}
	if countBlocks(blocks, pemPrivateKey, pemRSAPrivateKey) != expectedPrivateKeys {
		return msgPrivateKey
	}

	certs, key, err := azidentity.ParseCertificates(content, nil)
	if err != nil {
		return msgPrivateKey
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return msgCertificateKey
	}
	for _, cert := range certs {
		if public, ok := cert.PublicKey.(*rsa.PublicKey); ok && rsaKey.PublicKey.Equal(public) {
			return ""
		}
	}
	return msgCertificateKey
}

// pemBlocks returns the PEM blocks of content.
func pemBlocks(content []byte) []*pem.Block {
	var blocks []*pem.Block
	for {
		block, rest := pem.Decode(content)
		if block == nil {
			return blocks
		}
		blocks = append(blocks, block)
		content = rest
	}
}

// countCertificates returns how many CERTIFICATE blocks of blocks hold a certificate, or 0 when
// one of them does not.
func countCertificates(blocks []*pem.Block) int {
	count := 0
	for _, block := range blocks {
		if block.Type != pemCertificate {
			continue
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return 0
		}
		count++
	}
	return count
}

// countBlocks returns how many blocks of blocks have one of types.
func countBlocks(blocks []*pem.Block, types ...string) int {
	count := 0
	for _, block := range blocks {
		for _, blockType := range types {
			if block.Type == blockType {
				count++
			}
		}
	}
	return count
}
