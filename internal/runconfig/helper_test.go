// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mia-platform/secret-go/secret"

	"github.com/mia-platform/ibdm/internal/settings"
)

const (
	exampleName     = "example"
	exampleSyncName = "example-sync"
)

// exampleConfig is the configuration of the example integration, shaped as a source block: a
// connection and the connector settings next to it.
type exampleConfig struct {
	Connection   exampleConnection `json:"connection"`
	Organization string            `json:"organization,omitempty"`
	HTTPTimeout  settings.Duration `json:"httpTimeout"`
	PageSize     int               `json:"pageSize"`
	Webhook      exampleWebhook    `json:"webhook"`
}

type exampleConnection struct {
	AuthMethod string            `json:"authMethod"`
	Parameters exampleParameters `json:"parameters"`
	Secrets    exampleSecrets    `json:"secrets"`
}

type exampleParameters struct {
	BaseURL string `json:"base-url"`
}

type exampleSecrets struct {
	Token secret.Ref `json:"token"`
}

type exampleWebhook struct {
	Path   string     `json:"path"`
	Secret secret.Ref `json:"secret"`
}

const exampleSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "type": {"const": "example"},
    "connection": {
      "type": "object",
      "properties": {
        "authMethod": {"enum": ["pat"]},
        "parameters": {
          "type": "object",
          "properties": {
            "base-url": {"$ref": "urn:ibdm:config:v1#/$defs/httpUrl", "default": "https://example.com"}
          },
          "additionalProperties": false
        },
        "secrets": {
          "type": "object",
          "properties": {
            "token": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}
          },
          "required": ["token"],
          "additionalProperties": false
        }
      },
      "required": ["authMethod", "secrets"],
      "additionalProperties": false
    },
    "organization": {"type": "string", "minLength": 1},
    "httpTimeout": {"$ref": "urn:ibdm:config:v1#/$defs/duration", "default": "30s"},
    "pageSize": {"type": "integer", "minimum": 1, "maximum": 100, "default": 100},
    "webhook": {
      "type": "object",
      "properties": {
        "path": {"type": "string", "pattern": "^/", "default": "/example/webhook"},
        "secret": {"$ref": "urn:ibdm:config:v1#/$defs/secret"}
      },
      "additionalProperties": false
    }
  },
  "required": ["type", "connection"],
  "additionalProperties": false
}`

const exampleSyncSchema = `{
  "type": "object",
  "properties": {
    "type": {"const": "example-sync"},
    "pageSize": {"type": "integer", "minimum": 1, "default": 10}
  },
  "required": ["type"],
  "additionalProperties": false
}`

type exampleSyncConfig struct {
	PageSize int `json:"pageSize"`
}

var (
	errExampleOrganization = errors.New("organization is required")
	errExampleWebhook      = errors.New("webhook.secret is required in run mode")
	errExampleSyncTimeout  = errors.New("httpTimeout must be at least 1s to sync")
)

// exampleIntegration returns an integration that supports both modes: organization is required
// in every mode, webhook.secret to run, and an httpTimeout of at least one second to sync.
func exampleIntegration() Integration {
	return Integration{
		Name:         exampleName,
		Description:  "An example integration",
		SupportsSync: true,
		SupportsRun:  true,
		Schema:       []byte(exampleSchema),
		NewConfig: func() any {
			return &exampleConfig{
				Connection:  exampleConnection{Parameters: exampleParameters{BaseURL: "https://example.com"}},
				HTTPTimeout: settings.Duration(30 * time.Second),
				PageSize:    100,
				Webhook:     exampleWebhook{Path: "/example/webhook"},
			}
		},
		Validate: func(cfg any, mode settings.Mode) error {
			config, ok := cfg.(*exampleConfig)
			if !ok {
				return fmt.Errorf("unexpected configuration %T", cfg)
			}
			if config.Organization == "" {
				return fmt.Errorf("%w: %w", settings.ErrMissingSetting, errExampleOrganization)
			}
			var failures []error
			if mode == settings.ModeRun && config.Webhook.Secret.IsZero() {
				failures = append(failures, fmt.Errorf("%w: %w", settings.ErrMissingSetting, errExampleWebhook))
			}
			if mode == settings.ModeSync && config.HTTPTimeout.Std() < time.Second {
				failures = append(failures, fmt.Errorf("%w: %w", settings.ErrInvalidSetting, errExampleSyncTimeout))
			}
			return errors.Join(failures...)
		},
		New: func(context.Context, any) (any, error) {
			return struct{}{}, nil
		},
	}
}

// exampleSyncIntegration returns an integration that supports sync only and has no rules.
func exampleSyncIntegration() Integration {
	return Integration{
		Name:         exampleSyncName,
		Description:  "An example integration that only syncs",
		SupportsSync: true,
		Schema:       []byte(exampleSyncSchema),
		NewConfig: func() any {
			return &exampleSyncConfig{PageSize: 10}
		},
	}
}

// testIntegrations returns the integrations the tests load documents with.
func testIntegrations() []Integration {
	return []Integration{exampleSyncIntegration(), exampleIntegration()}
}
