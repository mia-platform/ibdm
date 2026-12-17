// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type decodeTarget struct {
	Name    string        `json:"name"`
	Count   int           `json:"count"`
	Webhook decodeWebhook `json:"webhook"`
}

type decodeWebhook struct {
	Path string `json:"path"`
}

func TestDecodeStrict(t *testing.T) {
	t.Parallel()

	defaults := decodeTarget{Count: 10, Webhook: decodeWebhook{Path: "/example/webhook"}}

	testCases := map[string]struct {
		input     string
		expected  decodeTarget
		expectErr bool
	}{
		"keeps defaults for absent keys": {
			input:    `{"name": "my-org"}`,
			expected: decodeTarget{Name: "my-org", Count: 10, Webhook: decodeWebhook{Path: "/example/webhook"}},
		},
		"overrides nested defaults": {
			input:    `{"webhook": {"path": "/hooks/example"}}`,
			expected: decodeTarget{Count: 10, Webhook: decodeWebhook{Path: "/hooks/example"}},
		},
		"unknown field":        {input: `{"name": "my-org", "nickname": "my-org"}`, expectErr: true},
		"unknown nested field": {input: `{"webhook": {"pth": "/x"}}`, expectErr: true},
		"wrong type":           {input: `{"count": "ten"}`, expectErr: true},
		"trailing value":       {input: `{"name": "my-org"} {}`, expectErr: true},
		"trailing garbage":     {input: `{"name": "my-org"} x`, expectErr: true},
		"empty":                {input: ``, expectErr: true},
		"trailing whitespace":  {input: "{\"name\": \"my-org\"}\n\n", expected: decodeTarget{Name: "my-org", Count: 10, Webhook: decodeWebhook{Path: "/example/webhook"}}},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			target := defaults
			err := DecodeStrict([]byte(tc.input), &target)
			if tc.expectErr {
				require.ErrorIs(t, err, ErrInvalidConfiguration)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, target)
		})
	}
}
