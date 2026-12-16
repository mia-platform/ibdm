// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package jira

import (
	"go/build"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTimeZoneDatabaseIsEmbedded checks that the package links the embedded time zone database.
// time.LoadLocation reads the machine's database before the embedded one, so loading a time zone
// on a machine that has one cannot tell them apart: the import itself is checked.
func TestTimeZoneDatabaseIsEmbedded(t *testing.T) {
	t.Parallel()

	pkg, err := build.ImportDir(".", 0)
	require.NoError(t, err)
	assert.Contains(t, pkg.Imports, "time/tzdata", "the time zones load on a machine without a time zone database")
}
