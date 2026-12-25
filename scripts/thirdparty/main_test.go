package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func put(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

// packageOf is what `go list` reports of a package in a module.
func packageOf(t *testing.T, module, version, root, dir string) listed {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"Dir":    dir,
		"Module": map[string]any{"Path": module, "Version": version, "Dir": root},
	})
	require.NoError(t, err)
	var p listed
	require.NoError(t, json.Unmarshal(b, &p))
	return p
}

func TestCollectTakesTheTextsOfLinkedPackages(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "LICENSE"), "outer")
	put(t, filepath.Join(root, "license.go"), "package outer")
	put(t, filepath.Join(root, "linked", "LICENSE.txt"), "adapted")
	put(t, filepath.Join(root, "linked", "deep", "deep.go"), "package deep")
	put(t, filepath.Join(root, "other", "LICENSE"), "not linked")

	got, err := collect([]listed{
		packageOf(t, "example.com/lib", "v1.0.0", root, filepath.Join(root, "linked", "deep")),
		packageOf(t, ownModules+"/host", "", root, root),
		{Dir: "/goroot/src/fmt"},
	}, "")
	require.NoError(t, err)
	require.Len(t, got, 1, "this repository and the standard library are left out")
	assert.Equal(t, component{name: "example.com/lib", version: "v1.0.0", texts: []licenseText{
		{"LICENSE", "outer"}, {"linked/LICENSE.txt", "adapted"},
	}}, got[0])
}

func TestCollectFailsForALibraryWithoutAText(t *testing.T) {
	root, added := t.TempDir(), t.TempDir()
	packages := []listed{packageOf(t, "example.com/bare", "v0.0.1", root, root)}

	_, err := collect(packages, added)
	require.ErrorContains(t, err, "example.com/bare v0.0.1")

	put(t, filepath.Join(added, "example.com", "bare", "LICENSE"), "added")
	got, err := collect(packages, added)
	require.NoError(t, err)
	assert.Equal(t, []licenseText{{"LICENSE", "added"}}, got[0].texts)
}

func TestHoldsComparesWithTheBinary(t *testing.T) {
	binary, err := os.Executable()
	require.NoError(t, err)

	err = holds(nil, binary)
	require.ErrorContains(t, err, "github.com/stretchr/testify", "this test binary is built from it")

	require.Error(t, holds(nil, filepath.Join(t.TempDir(), "missing")))
}

func TestWriteKeepsOneLineEnd(t *testing.T) {
	var b bytes.Buffer
	write(&b, nil, []component{{name: "example.com/lib", version: "v1.0.0", texts: []licenseText{{"LICENSE", "one\r\ntwo\r\n"}}}})
	assert.Contains(t, b.String(), "--- LICENSE\n\none\ntwo\n")
	assert.Contains(t, b.String(), "The license of the program itself is in LICENSE.")
	assert.NotContains(t, b.String(), "\r")
}

func TestWriteStartsWithTheLicenseOfTheProgram(t *testing.T) {
	var b bytes.Buffer
	write(&b, []component{{name: "The program", texts: []licenseText{{"LICENSE", "its terms\n"}}}}, nil)
	assert.True(t, strings.HasPrefix(b.String(), "The program\n\nits terms\n"), b.String())
	assert.Contains(t, b.String(), "The license of the program itself is above.")
}
