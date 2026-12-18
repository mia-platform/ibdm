// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"

	"github.com/caarlos0/env/v11"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

var (
	// ErrMissingEnvVariable reports missing mandatory environment variables.
	ErrMissingEnvVariable = errors.New("missing environment variable")
	// ErrInvalidEnvVariable reports malformed environment variable values.
	ErrInvalidEnvVariable = errors.New("invalid environment value")
)

// envConfig holds the Kubernetes settings read from the environment.
type envConfig struct {
	APIServer          string `env:"K8S_API_SERVER"`
	BearerToken        string `env:"K8S_BEARER_TOKEN"`
	CACert             string `env:"K8S_CA_CERT"`
	InsecureSkipVerify bool   `env:"K8S_INSECURE_SKIP_VERIFY"`
	ClusterName        string `env:"K8S_CLUSTER_NAME"`
	KubeconfigPath     string `env:"K8S_KUBECONFIG_PATH"`
	KubeconfigContext  string `env:"K8S_KUBECONFIG_CONTEXT"`
}

// NewSourceFromEnv constructs a Source from the K8S_* environment variables and builds the
// Kubernetes clients. It returns ErrK8sSource if the variables are missing or invalid or the
// clients cannot be created.
func NewSourceFromEnv() (*Source, error) {
	cfg, err := settingsFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrK8sSource, err)
	}
	return newSource(cfg)
}

// settingsFromEnv parses the K8S_* environment variables, validates them and returns the settings
// of the source. The connection mode follows from the variables set: K8S_API_SERVER and
// K8S_BEARER_TOKEN for token mode, K8S_KUBECONFIG_PATH for kubeconfig mode.
func settingsFromEnv() (sourceSettings, error) {
	cfg, err := loadEnvConfig()
	if err != nil {
		return sourceSettings{}, err
	}

	restConfig, err := buildEnvRestConfig(cfg)
	if err != nil {
		return sourceSettings{}, err
	}
	return sourceSettings{restConfig: restConfig, clusterName: cfg.ClusterName}, nil
}

// loadEnvConfig parses the K8S_* environment variables into an envConfig and validates it.
func loadEnvConfig() (envConfig, error) {
	cfg, err := env.ParseAs[envConfig]()
	if err != nil {
		return envConfig{}, err
	}
	if err := cfg.validate(); err != nil {
		return envConfig{}, err
	}
	return cfg, nil
}

// buildEnvRestConfig creates the client configuration for the selected connection mode. Token mode
// builds the configuration directly, with K8S_CA_CERT decoded from base64; kubeconfig mode loads it
// from the configured file honouring the optional context override, and falls back to the
// in-cluster configuration when the file holds no configuration and ibdm runs in a pod.
func buildEnvRestConfig(cfg envConfig) (*rest.Config, error) {
	if cfg.hasKubeconfigMode() {
		return buildEnvKubeconfigRestConfig(cfg)
	}

	caData, err := base64.StdEncoding.DecodeString(cfg.CACert)
	if err != nil {
		return nil, fmt.Errorf("%w: K8S_CA_CERT must be a base64 encoded PEM bundle", ErrInvalidEnvVariable)
	}

	return &rest.Config{
		Host:        cfg.APIServer,
		BearerToken: cfg.BearerToken,
		Timeout:     requestTimeout,
		TLSClientConfig: rest.TLSClientConfig{
			CAData:   caData,
			Insecure: cfg.InsecureSkipVerify,
		},
	}, nil
}

func buildEnvKubeconfigRestConfig(cfg envConfig) (*rest.Config, error) {
	loadingRules := &clientcmd.ClientConfigLoadingRules{ExplicitPath: cfg.KubeconfigPath}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: cfg.KubeconfigContext}

	restConfig, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("%w: loading kubeconfig: %w", ErrInvalidEnvVariable, err)
	}

	restConfig.Timeout = requestTimeout
	return restConfig, nil
}

// hasTokenMode reports whether any of the token mode settings is present.
func (c envConfig) hasTokenMode() bool {
	return c.APIServer != "" || c.BearerToken != "" || c.CACert != "" || c.InsecureSkipVerify
}

// hasKubeconfigMode reports whether any of the kubeconfig mode settings is present.
func (c envConfig) hasKubeconfigMode() bool {
	return c.KubeconfigPath != "" || c.KubeconfigContext != ""
}

// validate checks that the connection configuration is internally consistent:
// exactly one of token mode or kubeconfig mode must be configured.
func (c envConfig) validate() error {
	hasToken := c.hasTokenMode()
	hasKubeconfig := c.hasKubeconfigMode()

	switch {
	case !hasToken && !hasKubeconfig:
		return fmt.Errorf("%w: one of K8S_API_SERVER/K8S_BEARER_TOKEN or K8S_KUBECONFIG_PATH must be set",
			ErrMissingEnvVariable)
	case hasToken && hasKubeconfig:
		return fmt.Errorf("%w: K8S_API_SERVER/K8S_BEARER_TOKEN and K8S_KUBECONFIG_PATH are mutually exclusive",
			ErrInvalidEnvVariable)
	case hasKubeconfig:
		return c.validateKubeconfigMode()
	default:
		return c.validateTokenMode()
	}
}

func (c envConfig) validateKubeconfigMode() error {
	if c.KubeconfigPath == "" {
		return fmt.Errorf("%w: K8S_KUBECONFIG_PATH must be set when K8S_KUBECONFIG_CONTEXT is used", ErrMissingEnvVariable)
	}
	return nil
}

func (c envConfig) validateTokenMode() error {
	if c.APIServer == "" || c.BearerToken == "" {
		return fmt.Errorf("%w: K8S_API_SERVER and K8S_BEARER_TOKEN must both be set for token mode", ErrMissingEnvVariable)
	}

	parsed, err := url.Parse(c.APIServer)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return fmt.Errorf("%w: K8S_API_SERVER must be an http(s) URL", ErrInvalidEnvVariable)
	}

	if c.CACert != "" && c.InsecureSkipVerify {
		return fmt.Errorf("%w: K8S_CA_CERT and K8S_INSECURE_SKIP_VERIFY are mutually exclusive", ErrInvalidEnvVariable)
	}

	if c.CACert != "" {
		if _, err := base64.StdEncoding.DecodeString(c.CACert); err != nil {
			return fmt.Errorf("%w: K8S_CA_CERT must be a base64 encoded PEM bundle", ErrInvalidEnvVariable)
		}
	}

	return nil
}
