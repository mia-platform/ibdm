// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"crypto/x509"
	_ "embed"
	"errors"
	"fmt"
	"net/url"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/clientcmd/api"

	"github.com/mia-platform/ibdm/internal/settings"
)

// ConfigSchema is the JSON Schema (draft 2020-12) of the source block of the configuration
// document that selects the Kubernetes integration.
//
//go:embed config.schema.json
var ConfigSchema []byte

// JSON Pointers of the fields of the source block in the configuration document, named by
// Validate.
const (
	connectionPath         = "/source/connection"
	authMethodPath         = connectionPath + "/authMethod"
	apiServerPath          = connectionPath + "/parameters/api-server"
	insecureSkipVerifyPath = connectionPath + "/parameters/insecure-skip-verify"
	contextPath            = connectionPath + "/parameters/context"
	bearerTokenPath        = connectionPath + "/secrets/bearer-token"
	caCertPath             = connectionPath + "/secrets/ca-cert"
	kubeconfigPath         = connectionPath + "/secrets/kubeconfig"
)

// Messages of the errors returned by Validate. They never quote a value of the configuration, nor
// a part of a certificate or of a kubeconfig.
const (
	msgRequired           = "required"
	msgNotAllowed         = "not allowed"
	msgUnknownMethod      = "must be one of " + AuthMethodServiceAccountToken + ", " + AuthMethodKubeconfig + " or " + AuthMethodInCluster
	msgInvalidURL         = "not a valid URL"
	msgURLScheme          = "must use the http or https scheme"
	msgURLHost            = "must include a host"
	msgURLUser            = "must not include user information"
	msgURLQuery           = "must not include a query or a fragment"
	msgCACert             = "must hold a PEM certificate"
	msgInsecureWithCACert = "not allowed with ca-cert"
	msgInvalidKubeconfig  = "not a valid kubeconfig"
	msgKubeconfigPlugin   = "must not use exec or auth-provider credentials"
	msgNoCurrentContext   = "required when the kubeconfig has no current context"
	msgUnknownContext     = "not found in the kubeconfig"
	msgUnknownCurrent     = "current context not found"
	msgUnusableContext    = "not usable with the selected context"
)

// msgInClusterUnavailable is the message of the error returned when the in-cluster configuration
// cannot be read.
const msgInClusterUnavailable = "in-cluster configuration not available"

// Config is the configuration of the Kubernetes source: the fields of the source block of the
// configuration document other than its type.
type Config struct {
	// Connection is the API server of the cluster and the credentials ibdm reads it with. A sync
	// and the watches of run mode both read the cluster through it.
	Connection Connection `json:"connection"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{}
}

// Validate checks that the configuration has every field the source needs and that the API
// server, the certificate authority and the kubeconfig are usable. The parameters and secrets of
// the connection are checked for its authentication method only, and those of the other methods
// are rejected. Every rule applies in every mode, as a sync and the watches of run mode read the
// same cluster, so mode is not used. It reads the secrets, so they must be resolved first. Every
// error matches settings.ErrMissingSetting or settings.ErrInvalidSetting and carries a
// settings.FieldError naming the field.
func (c Config) Validate(_ settings.Mode) error {
	var errs []error
	switch c.Connection.AuthMethod {
	case AuthMethodServiceAccountToken:
		errs = c.validateServiceAccountToken()
	case AuthMethodKubeconfig:
		errs = c.validateKubeconfig()
	case AuthMethodInCluster:
		errs = c.validateInCluster()
	default:
		errs = append(errs, fieldError(settings.ErrInvalidSetting, authMethodPath, msgUnknownMethod))
	}
	return errors.Join(errs...)
}

// validateServiceAccountToken checks the parameters and secrets of AuthMethodServiceAccountToken
// and rejects those of AuthMethodKubeconfig.
func (c Config) validateServiceAccountToken() []error {
	var errs []error
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	if parameters.APIServer == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, apiServerPath, msgRequired))
	} else if message := urlProblem(parameters.APIServer); message != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, apiServerPath, message))
	}
	if parameters.InsecureSkipVerify && !secrets.CACert.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, insecureSkipVerifyPath, msgInsecureWithCACert))
	}
	if parameters.Context != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, contextPath, msgNotAllowed))
	}
	if secrets.BearerToken.Read() == "" {
		errs = append(errs, fieldError(settings.ErrMissingSetting, bearerTokenPath, msgRequired))
	}
	// A ca-cert that is set holds at least one certificate: an empty value, or a file holding no
	// certificate, is an error rather than the system trust store.
	if !secrets.CACert.IsZero() && !x509.NewCertPool().AppendCertsFromPEM([]byte(secrets.CACert.Read())) {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, caCertPath, msgCACert))
	}
	if !secrets.Kubeconfig.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, kubeconfigPath, msgNotAllowed))
	}
	return errs
}

// validateKubeconfig checks the parameters and secrets of AuthMethodKubeconfig, the kubeconfig
// itself included, and rejects those of AuthMethodServiceAccountToken.
func (c Config) validateKubeconfig() []error {
	var errs []error
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	if parameters.APIServer != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, apiServerPath, msgNotAllowed))
	}
	if parameters.InsecureSkipVerify {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, insecureSkipVerifyPath, msgNotAllowed))
	}
	if !secrets.BearerToken.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, bearerTokenPath, msgNotAllowed))
	}
	if !secrets.CACert.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, caCertPath, msgNotAllowed))
	}
	if secrets.Kubeconfig.Read() == "" {
		return append(errs, fieldError(settings.ErrMissingSetting, kubeconfigPath, msgRequired))
	}
	if _, err := kubeconfigRestConfig(secrets.Kubeconfig.Read(), parameters.Context); err != nil {
		errs = append(errs, err)
	}
	return errs
}

// validateInCluster rejects the parameters and secrets of the other methods: AuthMethodInCluster
// takes the API server and the credentials from the pod ibdm runs in.
func (c Config) validateInCluster() []error {
	var errs []error
	parameters := c.Connection.Parameters
	secrets := c.Connection.Secrets

	if parameters.APIServer != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, apiServerPath, msgNotAllowed))
	}
	if parameters.InsecureSkipVerify {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, insecureSkipVerifyPath, msgNotAllowed))
	}
	if parameters.Context != "" {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, contextPath, msgNotAllowed))
	}
	if !secrets.BearerToken.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, bearerTokenPath, msgNotAllowed))
	}
	if !secrets.CACert.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, caCertPath, msgNotAllowed))
	}
	if !secrets.Kubeconfig.IsZero() {
		errs = append(errs, fieldError(settings.ErrInvalidSetting, kubeconfigPath, msgNotAllowed))
	}
	return errs
}

// inClusterConfigFunc returns the client configuration of the cluster the process runs in, as
// rest.InClusterConfig does.
type inClusterConfigFunc func() (*rest.Config, error)

// resolve returns the settings the source works with: the client configuration of the
// authentication method, with the API server as written, and the configured cluster name.
// inClusterConfig gives the client configuration of AuthMethodInCluster and is called for that
// method only. The configuration must be valid and its secrets resolved.
func (c Config) resolve(inClusterConfig inClusterConfigFunc) (sourceSettings, error) {
	parameters := c.Connection.Parameters
	resolved := sourceSettings{clusterName: parameters.ClusterName}

	switch c.Connection.AuthMethod {
	case AuthMethodKubeconfig:
		restConfig, err := kubeconfigRestConfig(c.Connection.Secrets.Kubeconfig.Read(), parameters.Context)
		if err != nil {
			return sourceSettings{}, err
		}
		resolved.restConfig = restConfig
		return resolved, nil
	case AuthMethodInCluster:
		restConfig, err := inClusterConfig()
		if err != nil {
			return sourceSettings{}, inClusterError{cause: err}
		}
		restConfig.Timeout = requestTimeout
		resolved.restConfig = restConfig
		return resolved, nil
	}

	resolved.restConfig = &rest.Config{
		Host:        parameters.APIServer,
		BearerToken: c.Connection.Secrets.BearerToken.Read(),
		Timeout:     requestTimeout,
		TLSClientConfig: rest.TLSClientConfig{
			Insecure: parameters.InsecureSkipVerify,
		},
	}
	if caCert := c.Connection.Secrets.CACert.Read(); caCert != "" {
		resolved.restConfig.CAData = []byte(caCert)
	}
	return resolved, nil
}

// sourceSettings are the settings the source works with.
type sourceSettings struct {
	// restConfig is the client configuration of the cluster. Its Host is the API server, part of
	// the identifier of every item.
	restConfig *rest.Config
	// clusterName is the configured name of the cluster; when empty, the host of the API server is
	// used.
	clusterName string
}

// kubeconfigRestConfig returns the client configuration of the context named contextName of the
// kubeconfig content, or of its current context when contextName is empty. The kubeconfig is
// parsed from memory and never merged with other files, the environment or the in-cluster
// configuration. A kubeconfig with a user that runs a command (exec) or an authentication plugin
// (auth-provider) is refused, whatever context is used: ibdm would run what the document says. The
// error matches settings.ErrMissingSetting or settings.ErrInvalidSetting and never quotes the
// kubeconfig.
func kubeconfigRestConfig(content, contextName string) (*rest.Config, error) {
	kubeconfig, err := clientcmd.Load([]byte(content))
	if err != nil {
		return nil, fieldError(settings.ErrInvalidSetting, kubeconfigPath, msgInvalidKubeconfig)
	}
	if usesPlugin(kubeconfig) {
		return nil, fieldError(settings.ErrInvalidSetting, kubeconfigPath, msgKubeconfigPlugin)
	}

	selected := contextName
	if selected == "" {
		selected = kubeconfig.CurrentContext
	}
	switch _, found := kubeconfig.Contexts[selected]; {
	case selected == "":
		return nil, fieldError(settings.ErrMissingSetting, contextPath, msgNoCurrentContext)
	case !found && contextName != "":
		return nil, fieldError(settings.ErrInvalidSetting, contextPath, msgUnknownContext)
	case !found:
		return nil, fieldError(settings.ErrInvalidSetting, kubeconfigPath, msgUnknownCurrent)
	}

	restConfig, err := clientcmd.NewNonInteractiveClientConfig(*kubeconfig, selected, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, fieldError(settings.ErrInvalidSetting, kubeconfigPath, msgUnusableContext)
	}
	restConfig.Timeout = requestTimeout
	return restConfig, nil
}

// usesPlugin reports whether a user of kubeconfig runs a command (exec) or an authentication
// plugin (auth-provider) to get its credentials.
func usesPlugin(kubeconfig *api.Config) bool {
	for _, user := range kubeconfig.AuthInfos {
		if user != nil && (user.Exec != nil || user.AuthProvider != nil) {
			return true
		}
	}
	return false
}

// urlProblem returns what is wrong with rawURL as the URL of the API server, or the empty string.
// Request paths are appended to it, so it must be an absolute http or https URL with a host,
// without user information, query or fragment. A path, such as the one of a proxy in front of the
// API server, is kept.
func urlProblem(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	switch {
	case err != nil:
		return msgInvalidURL
	case parsed.Scheme != "http" && parsed.Scheme != "https":
		return msgURLScheme
	case parsed.Host == "":
		return msgURLHost
	case parsed.User != nil:
		return msgURLUser
	case parsed.RawQuery != "" || parsed.Fragment != "":
		return msgURLQuery
	}
	return ""
}

// inClusterError reports that the in-cluster configuration cannot be read, as when ibdm does not
// run in a pod. Its message is fixed, as the message of the cause names environment variables and
// files of the pod; the cause stays reachable through errors.Is and errors.As.
type inClusterError struct {
	cause error
}

// Error returns the fixed message of the error.
func (inClusterError) Error() string {
	return msgInClusterUnavailable
}

// Unwrap returns the error returned by the in-cluster configuration.
func (e inClusterError) Unwrap() error {
	return e.cause
}

// fieldError returns an error matching sentinel about the field at path.
func fieldError(sentinel error, path, message string) error {
	return fmt.Errorf("%w: %w", sentinel, settings.FieldError{Path: path, Message: message})
}
