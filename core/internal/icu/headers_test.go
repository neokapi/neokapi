//go:build cgo

package icu_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/zip"
)

// A local build resolves headers that a consumer may never receive.
func TestSQLiteExtensionHeaderInModule(t *testing.T) {
	files, err := zip.CheckDir(".")
	require.NoError(t, err)
	require.Contains(t, files.Valid, "sqlite3-binding.h")
}
