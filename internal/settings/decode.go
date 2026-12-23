// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

var errTrailingData = errors.New("unexpected data after the JSON value")

// DecodeStrict decodes the single JSON value in data into v, rejecting object keys that v does not
// declare and any data after the value. Values already set in v are kept for the keys data does
// not contain, so v can be pre-filled with defaults. Errors match ErrInvalidConfiguration.
func DecodeStrict(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(v); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidConfiguration, err)
	}

	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %w", ErrInvalidConfiguration, errTrailingData)
	}
	return nil
}
