package store

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// addressConfigKeys lists the config keys that hold the address of the server a
// connector contacts.
var addressConfigKeys = []string{"repo", "url"}

// loginConfigKeys names, per connector type, the config keys that take what a
// person may have written into the address.
var loginConfigKeys = map[string][]string{
	"wordpress": {"username", "password"},
	"forge":     {"token"},
}

// SecretNeededError refuses a config that goes to another server, or is of
// another type, than the one its stored secrets were given for. Fields are the
// secrets to give again.
type SecretNeededError struct{ Fields []string }

func (e *SecretNeededError) Error() string {
	return "the connector goes to another address now, and a stored secret is not sent there. Fill in " + quotedFields(e.Fields) + " again"
}

// UnreadableSecretError is the answer for a connector with a stored secret that
// does not open with the server's key. Fields are the secrets to give again.
type UnreadableSecretError struct{ Fields []string }

func (e *UnreadableSecretError) Error() string {
	return "the server's key can't open a secret this connector has stored. Fill in " + quotedFields(e.Fields) + " again"
}

// CheckAddressLogin refuses a config whose address holds a user name or a
// password. An address is shown to members of the workspace, so a
// credential belongs in a field of its own, which is sealed.
func CheckAddressLogin(connectorType string, config map[string]string) error {
	for _, k := range addressConfigKeys {
		u, err := url.Parse(config[k])
		if err != nil || u.User == nil {
			continue
		}
		msg := fmt.Sprintf("'%s' contains a user name or a password. Leave them out of the address", k)
		if fields := loginConfigKeys[connectorType]; len(fields) > 0 && config["auth"] != "app" {
			msg += " and fill in " + quotedFields(fields)
		}
		return errors.New(msg)
	}
	return nil
}

func quotedFields(fields []string) string {
	return "'" + strings.Join(fields, "' and '") + "'"
}

// publicAddress is address without its user name and password. It is empty for
// text that is no address with a host.
func publicAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.User == nil {
		return address
	}
	u.User = nil
	return u.String()
}

// sameServer reports whether every address in config is on the server, by
// scheme, host and port, that stored names for it.
func sameServer(config, stored map[string]string) bool {
	for _, k := range addressConfigKeys {
		if config[k] == "" {
			continue
		}
		server := addressServer(config[k])
		if server == "" || server != addressServer(stored[k]) {
			return false
		}
	}
	return true
}

// addressServer is the scheme, host and port of address, written one way. It is
// empty for text that is no address with a host.
func addressServer(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}
