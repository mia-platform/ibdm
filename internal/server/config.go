// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package server

import (
	"errors"
	"fmt"

	"github.com/mia-platform/ibdm/internal/settings"
)

// Defaults of Config.
const (
	// DefaultHost is the address the server listens on by default: every interface.
	DefaultHost = "0.0.0.0"
	// DefaultPort is the TCP port the server listens on by default.
	DefaultPort = 3000
	// DefaultMaxBodySize is the largest request body accepted by default, in bytes: 4 MiB.
	DefaultMaxBodySize = 4 << 20
)

// maxPort is the highest TCP port.
const maxPort = 65535

// JSON Pointers of the server block in the configuration document, named by Validate.
const (
	portPath        = "/server/port"
	maxBodySizePath = "/server/maxBodySize"
)

// Config is the configuration of the HTTP server of run mode, which receives webhooks and answers
// health checks. It is the server block of the configuration document.
type Config struct {
	// Host is the address the server listens on.
	Host string `json:"host"`
	// Port is the TCP port the server listens on; 0 lets the system choose a free port.
	Port int `json:"port"`
	// MaxBodySize is the largest request body accepted, in bytes; larger bodies are answered 413.
	MaxBodySize int64 `json:"maxBodySize"`
	// DisableStartupMessage logs the addresses the server listens on at debug level instead of
	// info level.
	DisableStartupMessage bool `json:"disableStartupMessage"`
}

// DefaultConfig returns the defaults of Config.
func DefaultConfig() Config {
	return Config{
		Host:                  DefaultHost,
		Port:                  DefaultPort,
		MaxBodySize:           DefaultMaxBodySize,
		DisableStartupMessage: true,
	}
}

// Validate checks the values of the configuration. Every error matches
// settings.ErrInvalidSetting and carries a settings.FieldError naming the field.
func (c Config) Validate() error {
	var errs []error
	if c.Port < 0 || c.Port > maxPort {
		errs = append(errs, invalidSetting(portPath, "must be between 1 and 65535"))
	}
	if c.MaxBodySize <= 0 {
		errs = append(errs, invalidSetting(maxBodySizePath, "must be a positive number of bytes"))
	}
	return errors.Join(errs...)
}

// invalidSetting returns an error matching settings.ErrInvalidSetting about the field at path.
func invalidSetting(path, message string) error {
	return fmt.Errorf("%w: %w", settings.ErrInvalidSetting, settings.FieldError{Path: path, Message: message})
}
