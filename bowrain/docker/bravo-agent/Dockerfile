# @bravo agent container — ZeroClaw gateway with MCP integration.
#
# Build: docker build -t ghcr.io/neokapi/bravo-agent:latest -f bowrain/docker/bravo-agent/Dockerfile .

# Prep stage: busybox + config template.
FROM busybox:musl@sha256:d08c8fa1bd2ff48a2e28bab531d5076edf66eed42730a526557206210ebe529c AS prep
COPY bowrain/docker/bravo-agent/config.toml.template /bravo/config.toml.template
COPY bowrain/docker/bravo-agent/entrypoint.sh /bravo/entrypoint.sh
RUN chmod +x /bravo/entrypoint.sh

# The upstream image: ZeroClaw's binaries and data on a distroless base that
# is only as current as its last release.
FROM ghcr.io/zeroclaw-labs/zeroclaw:latest@sha256:9df537506fc82bea83c5c1a69caa85d465d08f1d90a0469ba759c4df169c0ce1 AS upstream

# Final: ZeroClaw + busybox + config template, on a current distroless base,
# so the C library and the other base packages carry their security fixes.
# The paths, environment and user are those of the upstream image.
FROM gcr.io/distroless/cc-debian13@sha256:d3060f1f46d2e4b2e11b5dfc1244df4402ec9f3e3cc2ecca5eae6bd1ee76890a
COPY --from=upstream /usr/local/bin/zeroclaw /usr/local/bin/zeroclaw
COPY --from=upstream /usr/local/bin/zerocode /usr/local/bin/zerocode
COPY --from=upstream /usr/share/zeroclawlabs/ /usr/share/zeroclawlabs/
COPY --from=upstream --chown=65534:65534 /zeroclaw-data/ /zeroclaw-data/
ENV LANG=C.UTF-8 \
    HOME=/zeroclaw-data \
    ZEROCLAW_DATA_DIR=/zeroclaw-data/data \
    SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
WORKDIR /zeroclaw-data
USER 65534:65534
COPY --from=prep /bin/busybox /bravo/busybox
COPY --from=prep /bravo/ /bravo/
# Bake workspace identity + scoping files into the image.
COPY bowrain/docker/bravo-agent/workspace/SOUL.md /zeroclaw-data/workspace/SOUL.md
COPY bowrain/docker/bravo-agent/workspace/IDENTITY.md /zeroclaw-data/workspace/IDENTITY.md
COPY bowrain/docker/bravo-agent/workspace/MEMORY.md /zeroclaw-data/workspace/MEMORY.md

ENV ZEROCLAW_GATEWAY_PORT=42617
EXPOSE 42617

ENTRYPOINT ["/bravo/busybox", "sh", "/bravo/entrypoint.sh"]
CMD ["zeroclaw", "gateway", "start", "--host", "0.0.0.0"]
