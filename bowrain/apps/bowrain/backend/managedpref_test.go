package backend

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const plistDoc = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>ServerURL</key><string>%s</string><key>Other</key><integer>1</integer></dict></plist>
`

// writePlist writes a plist naming server, in the binary form a profile
// installs on macOS.
func writePlist(t *testing.T, path, server string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf(plistDoc, server)), 0o644))
	if runtime.GOOS == "darwin" {
		require.NoError(t, exec.Command("/usr/bin/plutil", "-convert", "binary1", path).Run())
	}
}

// onMac is want on macOS and "" elsewhere, where no profile is ever read.
func onMac(want string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	return want
}

// managedDir points the reader at an empty managed-preferences directory.
func managedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	prev := managedPreferencesDir
	managedPreferencesDir = dir
	t.Cleanup(func() { managedPreferencesDir = prev })
	return dir
}

func TestManagedPreferenceReadsTheDeviceProfile(t *testing.T) {
	dir := managedDir(t)
	writePlist(t, filepath.Join(dir, managedPreferenceDomain+".plist"), "https://bowrain.device.example")

	assert.Equal(t, onMac("https://bowrain.device.example"), managedPreference(managedPreferenceDomain, managedServerURLKey))
}

func TestManagedPreferenceUserProfileWins(t *testing.T) {
	dir := managedDir(t)
	u, err := user.Current()
	require.NoError(t, err)
	writePlist(t, filepath.Join(dir, managedPreferenceDomain+".plist"), "https://bowrain.device.example")
	writePlist(t, filepath.Join(dir, u.Username, managedPreferenceDomain+".plist"), "https://bowrain.user.example")

	assert.Equal(t, onMac("https://bowrain.user.example"), managedPreference(managedPreferenceDomain, managedServerURLKey))
}

func TestManagedPreferenceAbsentOrNotAString(t *testing.T) {
	dir := managedDir(t)
	assert.Empty(t, managedPreference(managedPreferenceDomain, managedServerURLKey), "no profile")

	writePlist(t, filepath.Join(dir, managedPreferenceDomain+".plist"), "https://bowrain.device.example")
	assert.Empty(t, managedPreference(managedPreferenceDomain, "Other"), "an integer is not a server")
	assert.Empty(t, managedPreference(managedPreferenceDomain, "Missing"), "a key the profile does not set")
}
