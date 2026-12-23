// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

// Mode is the way ibdm runs an integration. The rules a configuration must follow can depend on it:
// a webhook secret, for example, is needed to run but not to sync.
type Mode string

const (
	// ModeNone selects no mode: only the rules common to every mode apply.
	ModeNone Mode = ""
	// ModeSync is a full synchronisation of the integration, run once.
	ModeSync Mode = "sync"
	// ModeRun is the long-running process that receives webhooks or reads an event stream.
	ModeRun Mode = "run"
)

// Valid reports whether m is ModeNone, ModeSync or ModeRun.
func (m Mode) Valid() bool {
	switch m {
	case ModeNone, ModeSync, ModeRun:
		return true
	default:
		return false
	}
}
