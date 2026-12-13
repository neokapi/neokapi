package backend

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/host/venue/config"
)

// The server the sign-in screen offers when the person has not chosen one.
// An organisation that runs its own server presets it in one of three places,
// and the first that names a server wins:
//
//  1. a managed preference: on macOS, the ServerURL key of the app's defaults
//     domain, delivered by a device-management profile;
//  2. the BOWRAIN_SERVER_URL environment variable;
//  3. the server_url key of config.json in the app's configuration directory.
//
// Without any of them the default is Bowrain Cloud.

// managedPreferenceDomain is the defaults domain a management profile writes,
// the app's bundle identifier.
const managedPreferenceDomain = "io.github.neokapi.bowrain"

// managedServerURLKey is the key in managedPreferenceDomain that names the
// server.
const managedServerURLKey = "ServerURL"

// desktopConfigFileName is the app's own configuration file, beside its other
// state in desktopConfigDir.
const desktopConfigFileName = "config.json"

// desktopConfigFile is the shape of config.json.
type desktopConfigFile struct {
	ServerURL string `json:"server_url"`
}

// managedServerURL reads the managed preference. Tests replace it.
var managedServerURL = func() string {
	return managedPreference(managedPreferenceDomain, managedServerURLKey)
}

// configFileServerURL reads server_url from config.json, or "" when the file
// is absent or names no server.
func configFileServerURL() string {
	path := filepath.Join(desktopConfigDir(), desktopConfigFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Info("bowrain: cannot read the desktop config file", "path", path, "error", err)
		}
		return ""
	}
	var cfg desktopConfigFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		slog.Info("bowrain: the desktop config file is not valid JSON", "path", path, "error", err)
		return ""
	}
	return cfg.ServerURL
}

// presetServerURL returns the first server the managed preference, the
// environment and the config file name, normalised, or "" when none does.
func presetServerURL() string {
	for _, source := range []func() string{
		managedServerURL,
		func() string { return os.Getenv("BOWRAIN_SERVER_URL") },
		configFileServerURL,
	} {
		if v := strings.TrimSpace(source()); v != "" {
			return config.NormalizeServerURL(v)
		}
	}
	return ""
}
