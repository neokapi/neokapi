//go:build e2e

package e2e

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/dataroot"
)

// publishedKapi builds kapi with the version of a release.
func publishedKapi(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "kapi")
	cmd := exec.Command("go", "build", "-tags", "fts5",
		"-ldflags", "-X github.com/neokapi/neokapi/core/version.Version=9.9.9", "-o", bin, "./cmd/kapi")
	cmd.Dir = filepath.Join(findRoot(), "kapi")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return bin
}

// machine is a throwaway home whose data root is the platform's default place.
type machine struct {
	home string
	env  []string
}

func newMachine(t *testing.T) machine {
	t.Helper()
	home := t.TempDir()
	return machine{home: home, env: append(append(os.Environ(), isoEnv...),
		"HOME="+home, "USERPROFILE="+home, "LOCALAPPDATA=",
		"KAPI_DATA_DIR=", "XDG_DATA_HOME=", "KAPI_ALLOW_DEV_BUILD=")}
}

func (m machine) run(bin string, env []string, args ...string) (string, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = append(append([]string{}, m.env...), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// dataRoot is the one data root under the home, found by its workspaces.
func (m machine) dataRoot(t *testing.T) string {
	t.Helper()
	var root string
	require.NoError(t, filepath.WalkDir(m.home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == dataroot.WorkspacesDirName {
			root = filepath.Dir(p)
		}
		return err
	}))
	require.NotEmpty(t, root, "no workspace under %s", m.home)
	return root
}

// snapshot is every entry under dir with its size, time and digest.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[p] = fmt.Sprint(info.Mode(), info.Size(), info.ModTime().UnixNano())
		if d.Type().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[p] += fmt.Sprintf(" %x", sha256.Sum256(data))
		}
		return nil
	}))
	return out
}

// kapiBin has no version, so it is a development build. It stops at a
// workspace a published kapi made and changes no byte of it, it opens one of
// its own, and a workspace it made becomes a person's when a published kapi
// uses it.
func TestADevelopmentBuildKeepsOutOfAPersonsWorkspace(t *testing.T) {
	published := publishedKapi(t)
	project := t.TempDir()
	recipe := filepath.Join(project, "kapi.yaml")
	page := filepath.Join(project, "page.md")
	require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: Harbour\ncollections:\n  - path: \"*.md\"\n"), 0o644))
	require.NoError(t, os.WriteFile(page, []byte("# Harbour\n\nThe Quickcast ferry leaves at noon.\n"), 0o644))
	note := []string{"context", "note", "-p", recipe, "--term", "Quickcast", "--instead-of", "Quick cast", "--seen-in", page}
	log := []string{"context", "log", "-p", recipe}

	person := newMachine(t)
	out, err := person.run(published, nil, note...)
	require.NoError(t, err, out)
	root := person.dataRoot(t)
	before := snapshot(t, root)

	for _, args := range [][]string{
		note, log, {"status", "-p", recipe}, {"up", "-p", recipe}, {"check", "-p", recipe, page},
		{"mcp", "-p", recipe}, {"init", "--dir", t.TempDir(), "--name", "Other"},
	} {
		out, err := person.run(kapiBin, nil, args...)
		require.Errorf(t, err, "kapi %s", strings.Join(args, " "))
		assert.Containsf(t, out, "KAPI_ALLOW_DEV_BUILD=1", "kapi %s", strings.Join(args, " "))
		assert.Containsf(t, out, "KAPI_DATA_DIR", "kapi %s", strings.Join(args, " "))
	}
	for _, args := range [][]string{{"--version"}, {"--help"}, {"check", page}} {
		out, err := person.run(kapiBin, nil, args...)
		require.NoErrorf(t, err, "kapi %s: %s", strings.Join(args, " "), out)
	}
	out, err = person.run(kapiBin, []string{"KAPI_DATA_DIR=" + t.TempDir()}, note...)
	require.NoError(t, err, out)
	assert.Equal(t, before, snapshot(t, root), "the person's workspace changed")

	out, err = person.run(kapiBin, []string{"KAPI_ALLOW_DEV_BUILD=1"}, log...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "Quickcast")
	assert.NoFileExists(t, filepath.Join(root, dataroot.DevBuildMark))

	fresh := newMachine(t)
	out, err = fresh.run(kapiBin, nil, note...)
	require.NoError(t, err, out)
	mark := filepath.Join(fresh.dataRoot(t), dataroot.DevBuildMark)
	assert.FileExists(t, mark)
	out, err = fresh.run(kapiBin, nil, log...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "Quickcast")
	out, err = fresh.run(published, nil, log...)
	require.NoError(t, err, out)
	assert.NoFileExists(t, mark)
	_, err = fresh.run(kapiBin, nil, log...)
	require.Error(t, err)
}
