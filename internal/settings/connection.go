// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

// ConnectionMetadata is the descriptive part of a connection as a connection registry stores it.
// ibdm accepts it, so that a connection can be copied into the document as it is, and ignores it:
// the template is recognised from the source type and the authentication method, never from its
// identifier. A source embeds it in the connection type of its configuration.
type ConnectionMetadata struct {
	// ID is the identifier of the connection in the registry.
	ID string `json:"id,omitempty"`
	// Name is the name of the connection.
	Name string `json:"name,omitempty"`
	// Title is the display name of the connection.
	Title string `json:"title,omitempty"`
	// Description describes the connection.
	Description string `json:"description,omitempty"`
	// Template is the identifier of the template the connection was created from.
	Template string `json:"template,omitempty"`
}
