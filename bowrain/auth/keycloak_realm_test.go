package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKeycloakRealms_RegisterTheActionsTheyNeed reads the realm files that the
// Keycloak image and the local stacks import. A file with a requiredActions
// list replaces Keycloak's own list, and Keycloak skips a step that is not in
// it without an error. With verifyEmail on and no VERIFY_EMAIL step, nobody
// gets the email, and the server refuses the address as not verified.
func TestKeycloakRealms_RegisterTheActionsTheyNeed(t *testing.T) {
	type action struct {
		Alias      string `json:"alias"`
		ProviderID string `json:"providerId"`
		Enabled    bool   `json:"enabled"`
		Default    bool   `json:"defaultAction"`
		Priority   int    `json:"priority"`
	}
	type realm struct {
		VerifyEmail      bool     `json:"verifyEmail"`
		RegistrationFlow string   `json:"registrationFlow"`
		RequiredActions  []action `json:"requiredActions"`
	}
	read := func(t *testing.T, name string) (realm, map[string]action) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "docker", "keycloak", name))
		require.NoError(t, err)
		var r realm
		require.NoError(t, json.Unmarshal(data, &r))
		actions := make(map[string]action, len(r.RequiredActions))
		for _, a := range r.RequiredActions {
			assert.Equal(t, a.Alias, a.ProviderID)
			actions[a.ProviderID] = a
		}
		return r, actions
	}

	for _, name := range []string{"realm.json", "bowrain-admin-realm.json"} {
		t.Run(name, func(t *testing.T) {
			r, actions := read(t, name)
			require.True(t, r.VerifyEmail, "the server signs in confirmed addresses only")
			if r.RequiredActions == nil {
				return // Keycloak registers its own list, which has the step.
			}
			assert.True(t, actions["VERIFY_EMAIL"].Enabled, "no step sends the confirmation email")
		})
	}

	t.Run("a new account gets its passkey before the email", func(t *testing.T) {
		r, actions := read(t, "realm.json")
		require.Equal(t, "passkey registration", r.RegistrationFlow)
		passkey := actions["webauthn-register-passwordless"]
		assert.True(t, passkey.Enabled)
		assert.True(t, passkey.Default, "the registration form asks for no other credential")
		// Somebody who leaves before the email arrives can then sign in with
		// the passkey and gets the email again.
		assert.Less(t, passkey.Priority, actions["VERIFY_EMAIL"].Priority)
	})
}
