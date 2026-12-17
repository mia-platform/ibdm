// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package runconfig

// builtinIntegrations returns the integrations ibdm supports, one entry per source package that
// can be configured from a document. The list is written out here rather than filled by the
// sources themselves, so that every integration is visible in one place and tests can use their
// own list.
func builtinIntegrations() []Integration {
	return []Integration{}
}
