FROM node:24-slim@sha256:57701ab7c5e907b8a28c043c4ae5dad66156fc2016bc05602f07d688cf2c0202 AS build
WORKDIR /src
ENV CI=true

# Install vite-plus (vp) which the package build scripts call into, and enable
# corepack so the pinned pnpm version is available.
# libatomic1: the Node runtime the vite-plus installer downloads links it, and
# node:24-slim does not ship it.
RUN apt-get update && apt-get install -y --no-install-recommends curl ca-certificates libatomic1 \
    && curl -fsSL https://viteplus.dev/install.sh | bash \
    # Copy through the installer's own symlink rather than a path inside it.
    # ~/.local/share/vite-plus/bin/vp points at current/bin/vp, and current/
    # points at the installed version — so a version bump moves the binary but
    # not this path. Naming a path inside the tree is what broke the build when
    # the installer moved from ~/.vite-plus to ~/.local/share/vite-plus.
    && install -m 0755 /root/.local/share/vite-plus/bin/vp /usr/local/bin/vp \
    && ln -sf vp /usr/local/bin/vpx \
    && corepack enable \
    && rm -rf /var/lib/apt/lists/*

# Populate the pnpm store from the lockfile alone (cached until pnpm-lock.yaml
# changes). The packageManager field in package.json pins the pnpm version.
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
# patchedDependencies in pnpm-workspace.yaml reference patches/*.patch — needed
# by `pnpm fetch` to resolve the patched packages.
COPY patches/ patches/
RUN corepack pnpm fetch

# Workspace manifests for pulse's dependency closure (pulse → @neokapi/ui →
# concept-ui, contract-types, editor, editor-grid, kapi-format, review, status-views,
# ui-primitives → neokapi-i18n); glob workspace members resolve only from the
# dirs present here.
COPY packages/concept-ui/package.json packages/concept-ui/
COPY packages/context-atlas/package.json packages/context-atlas/
COPY packages/context-explorer/package.json packages/context-explorer/
COPY packages/contract-types/package.json packages/contract-types/
COPY packages/editor-grid/package.json packages/editor-grid/
COPY packages/editor/package.json packages/editor/
COPY packages/review/package.json packages/review/
COPY packages/kapi-format/package.json packages/kapi-format/
COPY packages/i18n-react/package.json packages/i18n-react/
COPY packages/status-views/package.json packages/status-views/
COPY packages/ui/package.json packages/ui/
COPY packages/bowrain-client/package.json packages/bowrain-client/
COPY packages/reference-data/package.json packages/reference-data/
COPY bowrain/packages/ui/package.json bowrain/packages/ui/
COPY bowrain/apps/pulse/package.json bowrain/apps/pulse/
# Install every present workspace project's deps from the store (pulse bundles
# its @neokapi/* workspace deps from source, so those need their deps too).
RUN corepack pnpm install --offline

# Source for pulse + its workspace deps (consumed from source via package exports).
COPY packages/concept-ui/ packages/concept-ui/
COPY packages/context-atlas/ packages/context-atlas/
COPY packages/context-explorer/ packages/context-explorer/
COPY packages/contract-types/ packages/contract-types/
COPY packages/editor-grid/ packages/editor-grid/
COPY packages/editor/ packages/editor/
COPY packages/review/ packages/review/
COPY packages/kapi-format/ packages/kapi-format/
COPY packages/i18n-react/ packages/i18n-react/
COPY packages/status-views/ packages/status-views/
COPY packages/ui/ packages/ui/
COPY packages/bowrain-client/ packages/bowrain-client/
COPY packages/reference-data/ packages/reference-data/
COPY bowrain/packages/ui/ bowrain/packages/ui/
COPY bowrain/apps/pulse/ bowrain/apps/pulse/
# vite.config.ts reads the i18n component map shared with the extract CLI.
COPY bowrain/packages/app/neokapi-i18n.config.json bowrain/packages/app/
# The vite config imports the qps plugin from scripts/. It is skipped here
# (CI=true): an image carries a qps dictionary only when the build context
# already holds one (make bowrain-app-qps, bowrain-ctrl-qps, bowrain-pulse-qps).
COPY scripts/vite-qps-catalog.mjs scripts/

# @neokapi/i18n-react/runtime is a built ./dist subpath export consumed by
# @neokapi/ui-primitives (reached from pulse via @neokapi/ui); build it before
# the pulse build so the import resolves.
RUN corepack pnpm --filter @neokapi/i18n-react run build

# Build. Type safety is enforced by `vp check` in CI, not the build.
RUN corepack pnpm --filter bowrain-pulse run build

FROM nginx:1-alpine@sha256:25a0ee122bb000ec1286aa01f6dd34c8e01fb1a2c730e723398c513093cdc2c8
# The base tag can lag Alpine's security fixes by weeks, so each build takes
# them, as the web image's does.
RUN apk upgrade --no-cache && rm /etc/nginx/conf.d/default.conf
COPY bowrain/docker/bowrain-pulse/nginx.conf /etc/nginx/conf.d/default.conf
# Security response headers, included from every location in nginx.conf. Outside
# conf.d on purpose: these are bare add_header directives, not a server block.
COPY bowrain/docker/nginx/security-headers.conf /etc/nginx/security-headers.conf
COPY bowrain/docker/bowrain-pulse/csp.conf /etc/nginx/csp.conf
COPY --from=build /src/bowrain/apps/pulse/dist /usr/share/nginx/html
EXPOSE 80
