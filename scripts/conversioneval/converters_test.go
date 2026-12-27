package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Reading the version starts kapi, and every kapi command stores the list of
// installed plugins in the cache directory, so this call is isolated too.
func TestKapiVersionRunsIsolated(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kapi")
	script := "#!/bin/sh\necho \"$1 $KAPI_NO_PROJECT $KAPI_PLUGINS_DIR_ONLY $XDG_CACHE_HOME $KAPI_DATA_DIR\"\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))
	callers := t.TempDir()
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(callers, "cache"))
	t.Setenv("KAPI_DATA_DIR", filepath.Join(callers, "kapi"))

	got := kapiVersion(t.Context(), bin)
	assert.Contains(t, got, "version 1 1 ")
	assert.NotContains(t, got, callers)
}
