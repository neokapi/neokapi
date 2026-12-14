package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLineDirectiveFile(t *testing.T) {
	for _, tc := range []struct {
		line, want string
		ok         bool
	}{
		{"//line /a/b/icu.go:1:1", "/a/b/icu.go", true},
		{"//line /a/b/icu.go:12", "/a/b/icu.go", true},
		{"//line /a:b/icu.go:3:7", "/a:b/icu.go", true},
		{"//line icu.go", "", false},
		{"// line /a/icu.go:1", "", false},
		{"x := 1", "", false},
	} {
		got, ok := lineDirectiveFile(tc.line)
		assert.Equal(t, tc.ok, ok, tc.line)
		assert.Equal(t, tc.want, got, tc.line)
	}
}

// A cached cgo output that names a deleted checkout is removed; one that names
// an existing file, and a source outside the cache, are kept.
func TestRemoveStale(t *testing.T) {
	cache := t.TempDir()
	checkout := t.TempDir()
	src := filepath.Join(checkout, "icu.go")
	require.NoError(t, os.WriteFile(src, []byte("package icu\n"), 0o600))
	gone := filepath.Join(t.TempDir(), "deleted", "icu.go")

	write := func(dir, name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		return p
	}
	stale := write(cache, "aa-d", "//line "+gone+":1:1\npackage icu\n")
	fresh := write(cache, "bb-d", "//line "+src+":1:1\npackage icu\n")
	plain := write(checkout, "doc.go", "//line "+gone+":1:1\npackage icu\n")

	removed, err := removeStale(cache, []string{stale, fresh, plain, filepath.Join(cache, "missing-d")})
	require.NoError(t, err)
	assert.Equal(t, []string{stale}, removed)
	assert.NoFileExists(t, stale)
	assert.FileExists(t, fresh)
	assert.FileExists(t, plain)
}
