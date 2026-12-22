// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package p4samd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublicRepositoryURL(t *testing.T) {
	t.Parallel()

	assert.Nil(t, publicRepositoryURL(nil))

	for raw, expected := range map[string]string{
		"https://git.example.com/a.git":                      "https://git.example.com/a.git",
		"https://user:hidden@git.example.com:8443/a%2Fb.git": "https://git.example.com:8443/a%2Fb.git",
		"https://git.example.com/a.git?private_token=hidden": "https://git.example.com/a.git",
		"https://git.example.com/a.git#access_token=hidden":  "https://git.example.com/a.git",
		"ssh://git@git.example.com/a.git":                    "ssh://git.example.com/a.git",
		"oauth2:hidden@git.example.com/a.git":                "",
		"https:/user:hidden@git.example.com/a.git":           "",
		"user@git.example.com/a.git":                         "",
		"https://git.example.com/%zz":                        "",
	} {
		clean := publicRepositoryURL(&raw)
		if expected == "" {
			assert.Nil(t, clean, raw)
			continue
		}
		require.NotNil(t, clean, raw)
		assert.Equal(t, expected, *clean)
	}
}

func TestReleaseNames(t *testing.T) {
	t.Parallel()

	for raw, expected := range map[string]string{
		`{"releaseVersions":[{"id":"1","name":"1.0"},{"id":"2","name":""}]}`: `["1.0"]`,
		`{"releaseVersions":null}`: `[]`,
		`{}`:                       `[]`,
	} {
		var item risk
		require.NoError(t, json.Unmarshal([]byte(raw), &item))
		names, err := json.Marshal(item.ReleaseVersions)
		require.NoError(t, err)
		assert.JSONEq(t, expected, string(names), raw)
	}

	var item risk
	require.Error(t, json.Unmarshal([]byte(`{"releaseVersions":"1.0"}`), &item))
}
