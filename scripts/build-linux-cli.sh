#!/usr/bin/env bash
# Run in the AlmaLinux 8 release container. Both ICU and cgo use its glibc.
set -euo pipefail

dnf -y install gcc-toolset-14-gcc-c++ python3.11 pkgconf-pkg-config tar gzip git-core make curl unzip
# shellcheck source=/dev/null
source /opt/rh/gcc-toolset-14/enable
ln -s /usr/bin/python3.11 /usr/local/bin/python3
export PATH="/usr/local/go/bin:/usr/local/bin:$PATH"

# The checkout stays read-only. Catalog generation needs a writable source tree.
mkdir /build
tar -C /src --exclude=./.git --exclude=./bin --exclude=./out -cf - . | tar -C /build -xf -
cd /build

bash scripts/build-icu-static.sh /opt/icu-static
PKG_CONFIG_PATH=$(ICU_PREFIX=/opt/icu-static bash scripts/gen-icu-static-pc.sh)
export PKG_CONFIG_PATH
go run ./core/i18n/gen/catalogs
( cd kapi && go build -tags fts5 -trimpath -buildvcs=false -ldflags="$BUILD_LDFLAGS" -o /out/kapi ./cmd/kapi )
/out/kapi version
go test -tags fts5 -count=1 ./core/segment/... ./core/storage/
