// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gitlab

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mia-platform/ibdm/internal/settings"
)

func TestNewSource(t *testing.T) {
	t.Parallel()

	t.Run("valid configuration", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t)
		cfg.Connection.Parameters.BaseURL = "https://gitlab.example.com"
		cfg.Webhook = WebhookConfig{Path: "/hooks/gitlab", Token: testSecret(t, testWebhookToken)}

		src, err := NewSource(cfg)
		require.NoError(t, err)
		require.NotNil(t, src)
		assert.Equal(t, apiSettings{Token: testToken, BaseURL: "https://gitlab.example.com"}, src.c.config)
		assert.Equal(t, defaultTimeout, src.c.http.Timeout)
		assert.Equal(t, "/hooks/gitlab", src.webhook.WebhookPath)
		assert.Equal(t, testWebhookToken, src.webhook.WebhookToken)
	})

	t.Run("webhook token not needed to build", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(testConfig(t))
		require.NoError(t, err)

		_, err = src.GetWebhook(t.Context(), nil, nil)
		require.ErrorIs(t, err, ErrWebhookTokenMissing)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.Equal(t, []settings.FieldError{{Path: "/source/webhook/token", Message: "required in run mode"}}, settings.FieldErrors(err))
	})

	t.Run("invalid configuration", func(t *testing.T) {
		t.Parallel()

		src, err := NewSource(DefaultConfig())
		require.ErrorIs(t, err, ErrSourceCreation)
		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		require.ErrorIs(t, err, settings.ErrMissingSetting)
		assert.Equal(t, []settings.FieldError{
			{Path: "/source/connection/authMethod", Message: "must be pat"},
			{Path: "/source/connection/secrets/token", Message: "required"},
		}, settings.FieldErrors(err))
		assert.Nil(t, src)
	})
}

func TestUpdatedAtOrNow(t *testing.T) {
	testCases := map[string]struct {
		item      map[string]any
		checkTime func(t *testing.T, got time.Time)
	}{
		"valid updated_at": {
			item: map[string]any{"updated_at": "2023-11-01T00:00:00Z"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				expected, _ := time.Parse(time.RFC3339, "2023-11-01T00:00:00Z")
				assert.Equal(t, expected.UTC(), got.UTC())
			},
		},
		"invalid updated_at falls back to now": {
			item: map[string]any{"updated_at": "garbage"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				assert.WithinDuration(t, time.Now(), got, 5*time.Second)
			},
		},
		"missing updated_at falls back to now": {
			item: map[string]any{"name": "project"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				assert.WithinDuration(t, time.Now(), got, 5*time.Second)
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			tc.checkTime(t, updatedAtOrNow(tc.item))
		})
	}
}

func TestProjectIDFromItem(t *testing.T) {
	testCases := map[string]struct {
		item      map[string]any
		expectID  string
		expectErr bool
	}{
		"valid numeric id": {
			item:     map[string]any{"id": float64(123)},
			expectID: "123",
		},
		"large numeric id": {
			item:     map[string]any{"id": float64(9876543)},
			expectID: "9876543",
		},
		"missing id": {
			item:      map[string]any{"name": "project"},
			expectErr: true,
		},
		"string id not supported": {
			item:      map[string]any{"id": "abc"},
			expectErr: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			id, err := getIDFromItem(tc.item)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectID, id)
		})
	}
}

func TestPipelineTimeOrNow(t *testing.T) {
	testCases := map[string]struct {
		item      map[string]any
		checkTime func(t *testing.T, got time.Time)
	}{
		"valid finished_at": {
			item: map[string]any{"finished_at": "2024-03-01T10:00:00Z"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				expected, _ := time.Parse(time.RFC3339, "2024-03-01T10:00:00Z")
				assert.Equal(t, expected.UTC(), got.UTC())
			},
		},
		"invalid finished_at falls back to now": {
			item: map[string]any{"finished_at": "garbage", "created_at": "2024-02-01T08:00:00Z"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				assert.WithinDuration(t, time.Now(), got, 5*time.Second)
			},
		},
		"missing finished_at falls back to created_at": {
			item: map[string]any{"created_at": "2024-02-01T08:00:00Z"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				expected, _ := time.Parse(time.RFC3339, "2024-02-01T08:00:00Z")
				assert.Equal(t, expected.UTC(), got.UTC())
			},
		},
		"invalid finished_at and invalid created_at falls back to now": {
			item: map[string]any{"finished_at": "bad", "created_at": "also-bad"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				assert.WithinDuration(t, time.Now(), got, 5*time.Second)
			},
		},
		"missing both falls back to now": {
			item: map[string]any{"status": "success"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				assert.WithinDuration(t, time.Now(), got, 5*time.Second)
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			tc.checkTime(t, pipelineTimeOrNow(tc.item))
		})
	}
}

func TestAccessTokenTimeOrNow(t *testing.T) {
	testCases := map[string]struct {
		item      map[string]any
		checkTime func(t *testing.T, got time.Time)
	}{
		"valid created_at": {
			item: map[string]any{"created_at": "2024-01-15T09:30:00Z"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				expected, _ := time.Parse(time.RFC3339, "2024-01-15T09:30:00Z")
				assert.Equal(t, expected.UTC(), got.UTC())
			},
		},
		"invalid created_at falls back to now": {
			item: map[string]any{"created_at": "not-a-date"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				assert.WithinDuration(t, time.Now(), got, 5*time.Second)
			},
		},
		"missing created_at falls back to now": {
			item: map[string]any{"name": "my-token"},
			checkTime: func(t *testing.T, got time.Time) {
				t.Helper()
				assert.WithinDuration(t, time.Now(), got, 5*time.Second)
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			tc.checkTime(t, accessTokenTimeOrNow(tc.item))
		})
	}
}
