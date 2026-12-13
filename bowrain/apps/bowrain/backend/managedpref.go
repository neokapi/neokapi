package backend

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// managedPreferencesDir is where macOS writes the preferences a
// configuration profile enforces: one plist per domain for the device, and a
// directory per user for those scoped to a user. Only the system writes here,
// so a value a person sets with `defaults write` never appears. Tests replace
// it.
var managedPreferencesDir = "/Library/Managed Preferences"

// managedPreference returns the string a configuration profile enforces for
// key in the defaults domain, or "" when no profile sets it. A user-scoped
// profile wins over a device-scoped one, as it does for CFPreferences. Only
// macOS has managed preferences; elsewhere the answer is always "".
func managedPreference(domain, key string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	var dirs []string
	if u, err := user.Current(); err == nil && u.Username != "" {
		dirs = append(dirs, filepath.Join(managedPreferencesDir, u.Username))
	}
	dirs = append(dirs, managedPreferencesDir)
	for _, dir := range dirs {
		if v := plistString(filepath.Join(dir, domain+".plist"), key); v != "" {
			return v
		}
	}
	return ""
}

// plistString reads one string key from a plist file, binary or XML, with
// plutil. It returns "" when the file or the key is missing, or the value is
// not a string.
func plistString(path, key string) string {
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", key, "raw", "-expect", "string", "-o", "-", path).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
