// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package pipeline

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fakedestination "github.com/mia-platform/ibdm/internal/destination/fake"
	"github.com/mia-platform/ibdm/internal/server"
	"github.com/mia-platform/ibdm/internal/settings"
	"github.com/mia-platform/ibdm/internal/source"
	fakesource "github.com/mia-platform/ibdm/internal/source/fake"
)

func TestNewBuildsTheServerFromItsConfiguration(t *testing.T) {
	t.Parallel()

	t.Run("default configuration", func(t *testing.T) {
		t.Parallel()

		pipeline, err := New(t.Context(), fakesource.NewFakeSyncableSource(t, nil), map[string][]DataMapper{}, fakedestination.NewFakeDestination(t))
		require.NoError(t, err)

		srv, err := pipeline.serverCreator(t.Context())
		require.NoError(t, err)
		assert.NotNil(t, srv)
	})

	t.Run("invalid configuration stops the start", func(t *testing.T) {
		t.Parallel()

		destination := fakedestination.NewFakeDestination(t)
		webhookSource := fakesource.NewFakeUnclosableWebhookSource(t, http.MethodPost, "/webhook", func(context.Context, map[string]source.MappingExtras, chan<- source.Data) error {
			return nil
		})
		cfg := server.DefaultConfig()
		cfg.MaxBodySize = 0
		pipeline, err := New(t.Context(), webhookSource, map[string][]DataMapper{}, destination, WithServerConfig(cfg))
		require.NoError(t, err)

		err = pipeline.Start(t.Context())

		require.ErrorIs(t, err, settings.ErrInvalidSetting)
		assert.Empty(t, destination.SentData)
		assert.Empty(t, destination.DeletedData)
	})
}
