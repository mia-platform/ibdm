// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDurationUnmarshalJSON(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input     string
		expected  time.Duration
		expectErr bool
	}{
		"seconds":           {input: `"30s"`, expected: 30 * time.Second},
		"compound":          {input: `"1m30s"`, expected: 90 * time.Second},
		"fraction":          {input: `"1.5h"`, expected: 90 * time.Minute},
		"milliseconds":      {input: `"250ms"`, expected: 250 * time.Millisecond},
		"number":            {input: `30`, expectErr: true},
		"no unit":           {input: `"30"`, expectErr: true},
		"negative":          {input: `"-5s"`, expectErr: true},
		"not a duration":    {input: `"soon"`, expectErr: true},
		"object":            {input: `{}`, expectErr: true},
		"zero with unit ok": {input: `"0s"`, expected: 0},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var duration Duration
			err := json.Unmarshal([]byte(tc.input), &duration)
			if tc.expectErr {
				require.ErrorIs(t, err, ErrInvalidSetting)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, duration.Std())
		})
	}
}

func TestDurationMarshalJSON(t *testing.T) {
	t.Parallel()

	type holder struct {
		Timeout Duration `json:"timeout"`
	}

	data, err := json.Marshal(holder{Timeout: Duration(90 * time.Second)})
	require.NoError(t, err)
	assert.JSONEq(t, `{"timeout":"1m30s"}`, string(data))

	var decoded holder
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, 90*time.Second, decoded.Timeout.Std())
	assert.Equal(t, "1m30s", decoded.Timeout.String())
}
