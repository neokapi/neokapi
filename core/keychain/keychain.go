// Package keychain is the one door to the operating system's keychain. Every
// secret kapi keeps there (provider keys, venue tokens) goes through Set, Get
// and Delete here.
//
// In a test binary the door opens onto an in-memory keyring instead
// (keyring.MockInit), so no test reads or writes the developer's real
// keychain, whether or not it remembered to ask.
//
// The system has one keychain per person, and $KAPI_CONFIG_DIR gives kapi a
// configuration of its own. So with that variable set, every secret is stored
// under a name that belongs to that directory (serviceName), and two
// configurations on one machine never read, replace or delete each other's.
package keychain

import (
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/zalando/go-keyring"

	"github.com/neokapi/neokapi/core/dataroot"
)

// ErrNotFound is the keyring's answer for a secret it does not hold.
var ErrNotFound = keyring.ErrNotFound

// A test binary gets the in-memory keyring before any test runs. Installed on
// first use instead, it would replace a keyring a test had already filled,
// whenever that first use came after the test's own setup, which made the
// outcome depend on which test, or which background goroutine, reached the
// keychain first.
func init() {
	if dataroot.UnderTest() {
		installTestKeyring()
	}
}

// installTestKeyring puts an empty in-memory keyring in front of the library:
// at package load in a test binary, and on every Reset. It is the one way the
// test keyring is made.
func installTestKeyring() {
	keyring.MockInit()
}

// Reset empties the in-memory keyring a test binary uses, so a test starts
// with no secrets. It is the only way a test prepares the keyring; outside a
// test binary it panics, since the real keychain is never emptied.
func Reset() {
	if !dataroot.UnderTest() {
		panic("keychain: Reset is for test binaries only")
	}
	installTestKeyring()
}

// KeepInMemory puts an empty in-memory keyring in front of the library for the
// rest of the process. A tool that runs an app on throwaway data calls it
// before anything else, such as the recording bridge of Kapi Desktop, so a
// secret saved there never reaches the person's keychain and is gone when the
// process ends. The released programs never call it.
func KeepInMemory() {
	keyring.MockInit()
}

// configDirEnv names the directory that holds the whole kapi configuration in
// place of the person's own.
const configDirEnv = "KAPI_CONFIG_DIR"

// serviceName is the name service's secrets are stored under: service itself,
// and with $KAPI_CONFIG_DIR set, service with a short hash of that directory's
// path. The hash keeps the name within the length a keychain accepts, however
// long the path. The path is normalised, so every way to write one directory
// gives one name, also before the directory exists.
func serviceName(service string) string {
	dir := os.Getenv(configDirEnv)
	if dir == "" {
		return service
	}
	sum := sha256.Sum256([]byte(dataroot.NormalizePath(dir)))
	return service + "@" + hex.EncodeToString(sum[:8])
}

// Set stores a secret for service and user.
func Set(service, user, secret string) error {
	return keyring.Set(serviceName(service), user, secret)
}

// Get reads the secret stored for service and user.
func Get(service, user string) (string, error) {
	return keyring.Get(serviceName(service), user)
}

// Delete removes the secret stored for service and user.
func Delete(service, user string) error {
	return keyring.Delete(serviceName(service), user)
}
