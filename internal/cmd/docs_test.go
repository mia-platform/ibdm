// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// repositoryFileURLPrefix is the prefix of the URL of a file of the repository on the branch the
// v1 releases are tagged from.
const repositoryFileURLPrefix = "https://github.com/mia-platform/ibdm/blob/v1/main/"

// TestUpgradePageExists checks that the page the missing-document error links to exists in the
// repository and is about the release the error names.
func TestUpgradePageExists(t *testing.T) {
	t.Parallel()

	require.True(t, strings.HasPrefix(upgradePageURL, repositoryFileURLPrefix), "the upgrade page must be a file of the repository")
	page := filepath.Join("..", "..", filepath.FromSlash(strings.TrimPrefix(upgradePageURL, repositoryFileURLPrefix)))

	content, err := os.ReadFile(page)
	require.NoError(t, err, "the missing-document error links to %s", page)
	title, _, _ := strings.Cut(string(content), "\n")
	assert.Contains(t, title, documentSinceVersion, "the title of %s must name the release", page)
}
