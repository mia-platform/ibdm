// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

// Defaults of the server block.
const (
	defaultServerHost        = "0.0.0.0"
	defaultServerPort        = 3000
	defaultServerMaxBodySize = 4 << 20
)

// Server is the server block: the HTTP server of run mode, which receives webhooks and answers
// health checks.
type Server struct {
	// Host is the address the server listens on.
	Host string `json:"host"`
	// Port is the TCP port the server listens on.
	Port int `json:"port"`
	// MaxBodySize is the largest request body accepted, in bytes; larger bodies are answered 413.
	MaxBodySize int64 `json:"maxBodySize"`
	// DisableStartupMessage hides the banner of the HTTP framework when the server starts.
	DisableStartupMessage bool `json:"disableStartupMessage"`
}

// defaultServer returns the defaults of the server block.
func defaultServer() Server {
	return Server{
		Host:                  defaultServerHost,
		Port:                  defaultServerPort,
		MaxBodySize:           defaultServerMaxBodySize,
		DisableStartupMessage: true,
	}
}
