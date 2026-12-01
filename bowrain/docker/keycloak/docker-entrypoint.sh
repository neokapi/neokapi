#!/bin/bash
# The realm files read every secret and the SMTP relay from the environment
# through Keycloak's import placeholders. Two values have no safe fixed
# default: the bowrain-admin seed user's password and the bowrain-svc client
# secret (a service account that manages users). Keycloak imports a
# placeholder with no value as its literal text, which anyone can read in the
# repository, so this gives each one a random value when it is unset. Set the
# real values afterwards through the Keycloak admin console or kcadm.sh.
set -euo pipefail

random_secret() {
  # cut, not a trailing head: no pipe stage exits early, so no SIGPIPE status
  # aborts the script under pipefail.
  head -c 512 /dev/urandom | tr -dc 'A-Za-z0-9' | cut -c1-48
}

: "${BOWRAIN_ADMIN_INITIAL_PASSWORD:=$(random_secret)}"
: "${BOWRAIN_SVC_CLIENT_SECRET:=$(random_secret)}"
export BOWRAIN_ADMIN_INITIAL_PASSWORD BOWRAIN_SVC_CLIENT_SECRET

exec /opt/keycloak/bin/kc.sh "$@"
