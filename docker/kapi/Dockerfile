# syntax=docker/dockerfile:1
# Runtime image for the kapi CLI, assembled from the release's prebuilt
# binaries, the same cgo + static-ICU builds the archives ship. ICU is linked
# statically and glibc dynamically. The binaries are built on ubuntu-24.04
# runners, so they need glibc 2.39 or later. Ubuntu 26.04 carries a newer
# glibc, so they run on it; an older one (such as debian:bookworm) fails at
# dynamic link time.
#
# The kapi-bowrain plugin is baked into the default image (there is no separate
# -bowrain variant): a single image serves both standalone kapi runs and
# server-connected projects, so `kapi up` / `kapi push` / `kapi pull` and the
# CI/CD Catalog components work out of the box with no install step. The plugin
# is a separate subprocess dispatched only when a bowrain command runs, so its
# presence costs pure-kapi usage nothing. The kapi binary and the plugin are
# both Apache-2.0. Their license files lie in /usr/share/doc/kapi-cli and beside
# the plugin.
#
# Build context layout (staged by the publish-cli-image job in
# .github/workflows/release.yml):
#   bins/<arch>/{kapi,LICENSE,NOTICE,THIRD_PARTY_LICENSES.txt}   amd64 + arm64
#   plugins/<arch>/bowrain/{kapi-bowrain,manifest.json}
FROM ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd AS kapi
# git: CI jobs commit produced translations back to the repo.
# ca-certificates: TLS to AI/MT providers and the Bowrain server.
# jq + curl: CI components parse `kapi --json` output and call the forge API
# (MR creation, threaded notes) — table stakes for a CI-job image.
RUN apt-get update \
  && apt-get install -y --no-install-recommends ca-certificates git jq curl \
  && rm -rf /var/lib/apt/lists/*
ARG TARGETARCH
COPY bins/${TARGETARCH}/kapi /usr/local/bin/kapi
COPY bins/${TARGETARCH}/LICENSE bins/${TARGETARCH}/NOTICE bins/${TARGETARCH}/THIRD_PARTY_LICENSES.txt /usr/share/doc/kapi-cli/
# The kapi-bowrain plugin, preinstalled in the system plugin root
# (host/pluginhost/discover.go scans /usr/share/kapi/plugins), so
# server-connected projects need zero install steps.
COPY plugins/${TARGETARCH}/bowrain/ /usr/share/kapi/plugins/bowrain/
# No usage data: a container keeps no answer, so an interactive one would show
# the question at every run (web/docs/reference/telemetry.md).
ENV KAPI_TELEMETRY=0
# No ENTRYPOINT, by design: CI executors (GitLab docker executor, GitHub
# job containers) run job scripts through a shell, and an ENTRYPOINT ["kapi"]
# turns that into `kapi sh -c …` → "unknown command sh". This is a CI-first
# image; invoke the binary by name (`docker run … kapi version`), like the
# golang/node tool images.
CMD ["kapi", "--help"]
