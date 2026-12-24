package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/viper"

	"github.com/neokapi/neokapi/core/keychain"
	coreproj "github.com/neokapi/neokapi/core/project"
	hostconfig "github.com/neokapi/neokapi/host/config"
)

// keyringService is the OS keychain service identifier shared with the
// kapi CLI's `cli/credentials` store. Using a single service value means
// users see a single keychain prompt per machine for both kapi (LLM
// provider keys) and the server's tokens.
const keyringService = "kapi"

// keyringAccessKey returns the keychain key for the access token of a
// given server URL. Keys are namespaced with a `kapi-server-auth:`
// prefix so they don't collide with kapi's UUID-keyed provider entries.
func keyringAccessKey(serverURL string) string {
	return "kapi-server-auth:" + serverURL
}

// keyringRefreshKey returns the keychain key for the refresh token.
func keyringRefreshKey(serverURL string) string {
	return "kapi-server-refresh:" + serverURL
}

// StoredAuth is the server sign-in payload: server URL, tokens, expiry,
// and user info. Tokens are kept in the OS keychain; everything else is
// persisted as JSON metadata at the path returned by AuthFilePath().
type StoredAuth struct {
	ServerURL    string     `json:"server_url"`
	AccessToken  string     `json:"-"` // keychain
	RefreshToken string     `json:"-"` // keychain
	Expiry       time.Time  `json:"expiry"`
	User         StoredUser `json:"user"`
}

// StoredUser is the user info stored alongside the auth metadata.
type StoredUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// ConfigApp names the per-machine configuration of the server client: the
// directory under the user config dir that holds auth.json and
// kapi-server.yaml. The kapi config reader derives the override from it, so
// KAPI_SERVER_CONFIG_DIR moves both files.
const ConfigApp = "kapi-server"

// The environment that signs kapi in without a stored login, for CI.
const (
	// ConfigDirEnvVar overrides the directory ConfigApp names.
	ConfigDirEnvVar = "KAPI_SERVER_CONFIG_DIR"
	// TokenEnvVar carries an API token. It is read before any stored login.
	TokenEnvVar = "KAPI_SERVER_TOKEN"
	// ServerURLEnvVar names the server: the one TokenEnvVar signs in to
	// (DefaultServerURL when unset), and the per-machine default a command
	// that contacts a server falls back to.
	ServerURLEnvVar = "KAPI_SERVER_URL"
)

// AuthFilePath returns the path to the auth metadata file. The file
// holds non-secret fields only; access and refresh tokens live in the OS
// keychain.
//
// It lies beside the server client's settings, wherever those are: in
// $KAPI_SERVER_CONFIG_DIR, else beneath $KAPI_CONFIG_DIR, else in the user
// configuration directory. A run with a configuration of its own therefore has
// a sign-in of its own.
func AuthFilePath() string {
	return filepath.Join(filepath.Dir(hostconfig.GlobalConfigFilePath(ConfigApp)), "auth.json")
}

// SaveAuth persists auth credentials. Tokens go to the OS keychain;
// non-secret metadata (server URL, expiry, user info) goes to the
// metadata JSON file.
func SaveAuth(a StoredAuth) error {
	if a.ServerURL == "" {
		return errors.New("save auth: server URL required")
	}

	if a.AccessToken != "" {
		if err := keychain.Set(keyringService, keyringAccessKey(a.ServerURL), a.AccessToken); err != nil {
			return fmt.Errorf("save access token to keychain: %w", err)
		}
	}
	if a.RefreshToken != "" {
		if err := keychain.Set(keyringService, keyringRefreshKey(a.ServerURL), a.RefreshToken); err != nil {
			return fmt.Errorf("save refresh token to keychain: %w", err)
		}
	}

	path := AuthFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create auth dir: %w", err)
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal auth metadata: %w", err)
	}
	return os.WriteFile(path, data, 0o600)
}

// LoadAuth returns auth credentials. Resolution order:
//
//  1. KAPI_SERVER_TOKEN env var (CI/CD bypass). The token signs in to the
//     server KAPI_SERVER_URL names, else the per-machine server.url, else
//     DefaultServerURL (envTokenServer). Requests carry it to that server
//     only (SignInFor).
//  2. Metadata file + tokens from the OS keychain.
func LoadAuth() (*StoredAuth, error) {
	if token := os.Getenv(TokenEnvVar); token != "" {
		server, err := envTokenServer()
		if err != nil {
			return nil, err
		}
		return &StoredAuth{
			// Normalized so the landing host resolves to the app host.
			ServerURL:   NormalizeServerURL(server),
			AccessToken: token,
		}, nil
	}
	data, err := os.ReadFile(AuthFilePath())
	if err != nil {
		return nil, err
	}
	var a StoredAuth
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("parse auth metadata: %w", err)
	}
	if a.ServerURL == "" {
		return nil, errors.New("auth metadata missing server URL")
	}

	access, err := keychain.Get(keyringService, keyringAccessKey(a.ServerURL))
	if err != nil {
		return nil, fmt.Errorf("read access token from keychain: %w", err)
	}
	a.AccessToken = access

	if refresh, err := keychain.Get(keyringService, keyringRefreshKey(a.ServerURL)); err == nil {
		a.RefreshToken = refresh
	}

	return &a, nil
}

// DeleteAuth clears stored credentials for the given server URL: both
// keychain entries and the metadata file. Missing entries are not an
// error.
func DeleteAuth(serverURL string) error {
	if serverURL != "" {
		if err := keychain.Delete(keyringService, keyringAccessKey(serverURL)); err != nil && !errors.Is(err, keychain.ErrNotFound) {
			return fmt.Errorf("delete access token: %w", err)
		}
		if err := keychain.Delete(keyringService, keyringRefreshKey(serverURL)); err != nil && !errors.Is(err, keychain.ErrNotFound) {
			return fmt.Errorf("delete refresh token: %w", err)
		}
	}
	if err := os.Remove(AuthFilePath()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove auth metadata: %w", err)
	}
	return nil
}

// StoredSignIn reports the server the stored sign-in names and who it signs
// in, without reading the OS keychain, so a page can show whether a server is
// signed in to without a keychain prompt. With KAPI_SERVER_TOKEN set, the
// server is KAPI_SERVER_URL and the user is empty. ok is false when
// nothing is stored.
func StoredSignIn() (serverURL string, user StoredUser, ok bool) {
	if os.Getenv(TokenEnvVar) != "" {
		return NormalizeServerURL(os.Getenv(ServerURLEnvVar)), StoredUser{}, true
	}
	data, err := os.ReadFile(AuthFilePath())
	if err != nil {
		return "", StoredUser{}, false
	}
	var a StoredAuth
	if err := json.Unmarshal(data, &a); err != nil || a.ServerURL == "" {
		return "", StoredUser{}, false
	}
	return NormalizeServerURL(a.ServerURL), a.User, true
}

// ErrServerURLConflict is LoadAuth's answer for a CI token when
// KAPI_SERVER_URL and the per-machine server.url name different servers, or
// when a per-machine configuration file exists and cannot be read, so its
// server.url is unknown.
var ErrServerURLConflict = errors.New("the CI token's server is in doubt")

// envTokenServer is the server KAPI_SERVER_TOKEN signs in to: the one
// KAPI_SERVER_URL names, else the per-machine server.url, else
// DefaultServerURL. A KAPI_SERVER_URL that names another server than the
// per-machine server.url is refused, naming both, because either could be
// the one the token was minted for.
func envTokenServer() (string, error) {
	env := NormalizeServerURL(os.Getenv(ServerURLEnvVar))
	configured, err := configuredServerURL()
	if err != nil {
		return "", err
	}
	switch {
	case env != "" && configured != "" && env != configured:
		return "", fmt.Errorf("%w: %s names %s but the per-machine server.url is %s: set one server, so the token goes only to the server it was made for",
			ErrServerURLConflict, ServerURLEnvVar, env, configured)
	case env != "":
		return env, nil
	case configured != "":
		return configured, nil
	}
	return DefaultServerURL, nil
}

// configuredServerURL is the server.url of the per-machine configuration
// files, the server client's own (ConfigApp) before the shared kapi file, as
// the CLI reads them, reduced to the server's origin. The environment is not
// read: KAPI_SERVER_URL is compared with it, not merged into it.
//
// A file that does not exist, or sets no server.url, is skipped. A file that
// exists and cannot be read or parsed, or whose server.url is not an http://
// or https:// address with a host, is an error naming it
// (ErrServerURLConflict): it could mean a self-hosted server, so the token
// goes to no server until the file is fixed.
func configuredServerURL() (string, error) {
	for _, path := range []string{hostconfig.GlobalConfigFilePath(ConfigApp), hostconfig.GlobalConfigFilePath()} {
		if path == "" {
			continue
		}
		v := viper.New()
		v.SetConfigFile(path)
		v.SetConfigType("yaml")
		if err := v.ReadInConfig(); err != nil {
			var notFound viper.ConfigFileNotFoundError
			if errors.Is(err, fs.ErrNotExist) || errors.As(err, &notFound) {
				continue
			}
			return "", fmt.Errorf("%w: the per-machine configuration %s cannot be read (%w): fix or remove it, so the token goes only to the server it was made for",
				ErrServerURLConflict, path, err)
		}
		if !v.IsSet("server.url") {
			continue
		}
		server, ok := configuredServer(v.Get("server.url"))
		if !ok {
			return "", fmt.Errorf("%w: server.url in the per-machine configuration %s is not an http:// or https:// address with a host: fix or remove it, so the token goes only to the server it was made for",
				ErrServerURLConflict, path)
		}
		return server, nil
	}
	return "", nil
}

// configuredServer reduces a configured server.url to its server's origin.
// ok is false unless the value is a non-empty string that parses as an
// http:// or https:// URL with a host.
func configuredServer(value any) (server string, ok bool) {
	raw, isString := value.(string)
	if !isString || raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", false
	}
	return NormalizeServerURL(coreproj.ParseVenueURL(raw).Server), true
}
