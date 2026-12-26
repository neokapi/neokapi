# ghcr.io/neokapi/bowrain-keycloak: the official Keycloak image with the
# Bowrain login theme and the two Bowrain realms. It serves development, the
# e2e stack and self-hosting; hosted production signs in through Cognito.
#
# The realm files take their secrets and SMTP relay from the environment
# through Keycloak's own import placeholders (`${VAR:default}`), so nothing
# rewrites them at start-up. See bowrain/web/docs/docs/server/configuration.md
# for the variables.
#
# The theme JAR is pre-built (keycloakify requires Maven):
#   make -C bowrain keycloak-theme
#   docker build -f bowrain/docker/keycloak/Dockerfile .

FROM quay.io/keycloak/keycloak:26.8.4-2@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165

COPY bowrain/apps/keycloak-theme/dist_keycloak/keycloak-theme-for-kc-all-other-versions.jar /opt/keycloak/providers/keycloak-theme.jar

# Pre-build with the runtime flags so Keycloak skips the Quarkus rebuild at
# start-up.
RUN /opt/keycloak/bin/kc.sh build --health-enabled=true --db=postgres

# Both realms: bowrain (product) and bowrain-admin (ctrl control plane). The
# server's /api/admin/* routes fail closed when the admin realm is missing.
COPY bowrain/docker/keycloak/realm.json bowrain/docker/keycloak/bowrain-admin-realm.json /opt/keycloak/data/import/

# Gives the bowrain-admin seed password and the bowrain-svc client secret a
# random value when unset, then runs the stock kc.sh.
COPY --chmod=0755 bowrain/docker/keycloak/docker-entrypoint.sh /opt/keycloak/docker-entrypoint.sh

ENV KC_HEALTH_ENABLED=true

ENTRYPOINT ["/opt/keycloak/docker-entrypoint.sh"]
CMD ["start", "--optimized", "--import-realm"]
