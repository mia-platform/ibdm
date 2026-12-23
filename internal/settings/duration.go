// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var errDurationNotString = errors.New("a duration must be a string such as \"30s\" or \"1m30s\"")

// Duration is a time.Duration written in JSON as a string in Go syntax, such as "30s", "1m30s"
// or "250ms".
type Duration time.Duration

// Std returns d as a time.Duration.
func (d Duration) Std() time.Duration {
	return time.Duration(d)
}

// String returns d in Go syntax, as time.Duration.String does.
func (d Duration) String() string {
	return time.Duration(d).String()
}

// MarshalJSON writes d as a JSON string in Go syntax.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

// UnmarshalJSON reads a JSON string in Go syntax. Negative durations are rejected.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSetting, errDurationNotString)
	}

	parsed, err := time.ParseDuration(text)
	if err != nil {
		return fmt.Errorf("%w: %q is not a duration such as \"30s\" or \"1m30s\"", ErrInvalidSetting, text)
	}
	if parsed < 0 {
		return fmt.Errorf("%w: duration %q is negative", ErrInvalidSetting, text)
	}

	*d = Duration(parsed)
	return nil
}
