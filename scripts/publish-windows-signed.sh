#!/usr/bin/env bash
#
# Sign the Windows release artifacts with a Certum certificate and add them to
# the (already published) GitHub release. Run on a Mac after the release
# workflow has finished — macOS/Linux assets are published by CI; the Windows
# binaries are produced as workflow *artifacts* and signed here.
#
# For each artifact the signed .exe is re-zipped (portable download). The two
# desktop GUI apps (Bowrain, Kapi) additionally get a signed NSIS installer
# (setup.exe) built here with makensis from the signed .exe — both the inner
# app .exe and the installer are signed, mirroring the macOS app+DMG signing.
# The kapi CLI stays zip-only (installed via winget/scoop).
#
# Prereqs — have the certificate mounted first:
#   • SimplySign cloud (what neokapi uses): install SimplySign Desktop (brew
#     bundle) and LOG IN via its menu-bar app (mobile OTP) so the cloud cert is
#     mounted. The active session authorizes signing — there is NO card PIN and
#     NO per-signature prompt — so JSIGN_STOREPASS stays empty and the alias is
#     auto-discovered from the token. Just point at the PKCS#11 config:
#       export JSIGN_KEYSTORE=~/simplysign-pkcs11.cfg
#     where ~/simplysign-pkcs11.cfg contains:
#       name = SimplySign
#       library = /usr/local/lib/libSimplySignPKCS.dylib
#     (The SimplySign session is time-limited — log in shortly before signing.)
#   • PIN-protected token / physical card: set JSIGN_STORETYPE=CRYPTOCERTUM (card)
#     or keep PKCS11, plus JSIGN_STOREPASS=<PIN> and JSIGN_ALIAS=<label>.
#
# Usage:  ./scripts/publish-windows-signed.sh v1.2.3
#         RUN_ID=123456789 ./scripts/publish-windows-signed.sh v1.2.3   # pin the run
#         ./scripts/publish-windows-signed.sh --self-test
set -euo pipefail

# set_checksums <checksums.txt> <file>...
#
# Give each file its current sha256 in checksums.txt. A line that already names
# the file is replaced in place, since the release workflow may have listed the
# unsigned zip that signing then overwrote; a file with no line is appended.
# Every other line keeps its content and position. Returns 0 when the file
# changed and 1 when it already matched.
set_checksums() {
  local sums="$1"; shift
  local pairs="" f
  for f in "$@"; do
    pairs+="$(shasum -a 256 "$f" | awk '{print $1}')  $(basename "$f")"$'\n'
  done
  local next="$sums.next"
  printf '%s' "$pairs" | awk '
    NR == FNR { if ($0 != "") { n = substr($0, index($0, "  ") + 2); want[n] = $0; order[++k] = n }; next }
    {
      i = index($0, "  ")
      n = (i > 0) ? substr($0, i + 2) : ""
      if (n in want) { print want[n]; done[n] = 1 } else { print }
    }
    END { for (j = 1; j <= k; j++) if (!(order[j] in done)) print want[order[j]] }
  ' - "$sums" > "$next"
  if cmp -s "$sums" "$next"; then rm -f "$next"; return 1; fi
  mv "$next" "$sums"
}

# The self-test feeds set_checksums a checksums.txt holding a stale line for a
# signed zip, and checks the line is replaced, a missing one is appended, the
# other lines keep their order, and a second run reports no change.
self_test() {
  local work status=0
  work="$(mktemp -d)"
  # shellcheck disable=SC2064  # expand $work now, not at trap time
  trap "rm -rf '$work'" RETURN
  printf 'signed amd64\n' >"$work/kapi-cli_1.0.0_windows_amd64.zip"
  printf 'signed arm64\n' >"$work/kapi-cli_1.0.0_windows_arm64.zip"
  local amd arm
  amd="$(shasum -a 256 "$work/kapi-cli_1.0.0_windows_amd64.zip" | awk '{print $1}')"
  arm="$(shasum -a 256 "$work/kapi-cli_1.0.0_windows_arm64.zip" | awk '{print $1}')"
  cat >"$work/checksums.txt" <<EOF
1111111111111111111111111111111111111111111111111111111111111111  kapi-cli_1.0.0_darwin_arm64.tar.gz
2222222222222222222222222222222222222222222222222222222222222222  kapi-cli_1.0.0_windows_amd64.zip
3333333333333333333333333333333333333333333333333333333333333333  kapi-cli_1.0.0_linux_amd64.tar.gz
EOF
  cat >"$work/want.txt" <<EOF
1111111111111111111111111111111111111111111111111111111111111111  kapi-cli_1.0.0_darwin_arm64.tar.gz
${amd}  kapi-cli_1.0.0_windows_amd64.zip
3333333333333333333333333333333333333333333333333333333333333333  kapi-cli_1.0.0_linux_amd64.tar.gz
${arm}  kapi-cli_1.0.0_windows_arm64.zip
EOF
  if ! set_checksums "$work/checksums.txt" "$work/kapi-cli_1.0.0_windows_amd64.zip" "$work/kapi-cli_1.0.0_windows_arm64.zip"; then
    echo "✖ self-test: a stale checksum line was reported as unchanged"; status=1
  fi
  if diff -u "$work/want.txt" "$work/checksums.txt"; then
    echo "✓ self-test: a stale line is replaced in place and a missing one appended"
  else
    echo "✖ self-test: checksums.txt differs from the expected lines (diff above)"; status=1
  fi
  if set_checksums "$work/checksums.txt" "$work/kapi-cli_1.0.0_windows_amd64.zip" "$work/kapi-cli_1.0.0_windows_arm64.zip"; then
    echo "✖ self-test: a second run reported a change to a matching checksums.txt"; status=1
  else
    echo "✓ self-test: a matching checksums.txt is left as it is"
  fi
  return "$status"
}

if [ "${1:-}" = "--self-test" ]; then
  self_test
  exit $?
fi

TAG="${1:?usage: publish-windows-signed.sh <tag>   e.g. v1.2.3}"
REPO="${REPO:-neokapi/neokapi}"

# Repo root (captured before we cd into the work dir) — the NSIS templates and
# icons for the desktop installers live in the checkout.
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Track-aware: the kapi CLI + Kapi Desktop release on v* tags (release.yml); the
# bowrain plugin + Bowrain Desktop on bowrain-v* tags (release-bowrain.yml). The
# tag prefix selects which workflow run to pull Windows artifacts from, the
# bare version, and (below) whether to dispatch the kapi-only winget update.
case "$TAG" in
  bowrain-v*) VER="${TAG#bowrain-v}"; WORKFLOW="release-bowrain.yml"; TRACK="bowrain" ;;
  v*)         VER="${TAG#v}";         WORKFLOW="release.yml";         TRACK="kapi" ;;
  *)          VER="$TAG";             WORKFLOW="release.yml";         TRACK="kapi" ;;
esac
# vX.Y.Z[-suffix] → X.Y.Z for the installer's numeric VIProductVersion.
VER_NUM="$(printf '%s' "$VER" | grep -oE '^[0-9]+\.[0-9]+\.[0-9]+')"
[ -n "$VER_NUM" ] || { echo "Could not derive a numeric X.Y.Z version from tag '$TAG'."; exit 1; }

STORETYPE="${JSIGN_STORETYPE:-PKCS11}"
TSA="${JSIGN_TSA:-http://time.certum.pl/}"
# SimplySign cloud has no card PIN and no per-signature prompt — the active
# SimplySign Desktop session is the authorization — so the store password is
# empty by default. (For a PIN-protected token or physical card, set JSIGN_STOREPASS.)
STOREPASS="${JSIGN_STOREPASS:-}"
command -v jsign    >/dev/null || { echo "jsign not found — run 'brew bundle'"; exit 1; }
command -v gh       >/dev/null || { echo "gh not found — run 'brew bundle'"; exit 1; }
# Desktop installers (Bowrain, Kapi) are built from the signed .exe with NSIS.
command -v makensis >/dev/null || { echo "makensis not found — run 'brew bundle'"; exit 1; }
command -v wails3   >/dev/null || { echo "wails3 not found — go install github.com/wailsapp/wails/v3/cmd/wails3@latest"; exit 1; }

if [ "$STORETYPE" = "PKCS11" ]; then
  : "${JSIGN_KEYSTORE:?PKCS11 store needs JSIGN_KEYSTORE=/path/to/pkcs11.cfg (SunPKCS11 config)}"
fi

# Signing alias. For SimplySign (PKCS11) this is the certificate's PKCS#11 object
# label, which changes on every cert reissue — so auto-discover it from the live
# token when JSIGN_ALIAS isn't set (requires the SimplySign Desktop session).
ALIAS="${JSIGN_ALIAS:-}"
if [ -z "$ALIAS" ] && [ "$STORETYPE" = "PKCS11" ]; then
  ALIAS="$(keytool -list -storetype PKCS11 -keystore NONE \
             -providerclass sun.security.pkcs11.SunPKCS11 -providerarg "$JSIGN_KEYSTORE" \
             -storepass "$STOREPASS" </dev/null 2>/dev/null \
           | awk -F', ' '/PrivateKeyEntry/ {print $1; exit}')"
  [ -n "$ALIAS" ] && echo ">> Auto-resolved signing alias: $ALIAS"
fi
[ -n "$ALIAS" ] || { echo "Could not resolve the signing alias — set JSIGN_ALIAS (find it with: pkcs11-tool --module <lib> -O --type cert)."; exit 1; }

JSIGN_ARGS=( --storetype "$STORETYPE" --storepass "$STOREPASS"
             --alias "$ALIAS" --tsaurl "$TSA" --tsmode RFC3161 )
[ "$STORETYPE" = "PKCS11" ] && JSIGN_ARGS+=( --keystore "$JSIGN_KEYSTORE" )

# Build an NSIS installer (setup.exe) for a Wails desktop app from its
# already-signed .exe. The installer embeds the Microsoft WebView2 bootstrapper,
# so the app launches on machines without the runtime — something a bare .exe in
# a .zip cannot do — and registers a Start-menu entry, Add/Remove-Programs entry
# and uninstaller. App metadata is injected via -D defines (the committed
# wails_tools.nsh only carries placeholder defaults).
#   $1 app dir (relative to repo root)   $2 product/project name
#   $3 signed .exe   $4 arch (amd64|arm64)   $5 output installer path
build_nsis_installer() {
  local app_dir="$1" name="$2" exe="$3" arch="$4" out="$5"
  local nsis_src="$REPO_ROOT/$app_dir/build/windows/nsis"
  local icon="$REPO_ROOT/$app_dir/build/windows/icon.ico"
  [ -f "$nsis_src/project.nsi" ] || { echo "missing $nsis_src/project.nsi"; exit 1; }

  # Replicate the build/windows{,/nsis} + bin layout that the template's relative
  # OutFile ("..\..\..\bin") and MUI_ICON ("..\icon.ico") paths resolve against.
  local b; b="$(mktemp -d)"
  mkdir -p "$b/build/windows/nsis" "$b/bin"
  cp "$icon" "$b/build/windows/icon.ico"
  cp "$nsis_src/project.nsi" "$nsis_src/wails_tools.nsh" "$b/build/windows/nsis/"
  # Fetch the WebView2 bootstrapper the installer embeds (wails.webview2runtime).
  wails3 generate webview2bootstrapper -dir "$b/build/windows/nsis" >/dev/null

  local flag=AMD64; [ "$arch" = "arm64" ] && flag=ARM64
  ( cd "$b/build/windows/nsis" && makensis -V2 \
      -DARG_WAILS_${flag}_BINARY="$exe" \
      -DINFO_PROJECTNAME="$name" \
      -DINFO_PRODUCTNAME="$name" \
      -DINFO_COMPANYNAME="neokapi" \
      -DINFO_PRODUCTVERSION="$VER_NUM" \
      -DINFO_COPYRIGHT="© $(date +%Y) neokapi" \
      project.nsi )
  mv "$b/bin/${name}-${arch}-installer.exe" "$out"
  rm -rf "$b"
}

# Find the release workflow run that built the Windows artifacts for this tag.
RUN_ID="${RUN_ID:-$(gh run list --repo "$REPO" --workflow "$WORKFLOW" \
  --json databaseId,headBranch --jq "[.[] | select(.headBranch==\"$TAG\")][0].databaseId")}"
[ -n "$RUN_ID" ] && [ "$RUN_ID" != "null" ] || {
  echo "Could not find a $WORKFLOW run for $TAG — pass RUN_ID=<id> (see 'gh run list')."; exit 1; }
echo ">> Using workflow run $RUN_ID"

# The release is published by its CLI job, minutes before the desktop builds
# upload their Windows artifacts, so a run still in progress lists only some of
# them. Sign only a finished run.
run_status="$(gh run view "$RUN_ID" --repo "$REPO" --json status --jq .status)"
if [ "$run_status" != "completed" ]; then
  echo "Run $RUN_ID is $run_status. Its desktop builds may not have uploaded their Windows" >&2
  echo "artifacts yet. Wait for it to finish (gh run watch $RUN_ID), then run this again." >&2
  exit 1
fi

# Workflow artifacts expire (retention-days in release.yml / release-bowrain.yml).
# A signing session weeks after the tag then has nothing to download, and
# `gh run download` reports only that no artifact matched the pattern, which
# reads as a broken build rather than an expiry. Ask the API first and name the
# real cause: every tag from v1.2.0-rc17 to v1.2.0-rc29 lost its Windows
# artifacts this way, under the old 14-day retention.
# Only the artifacts this script signs count. cli-bins-windows-* carries a bare
# kapi.exe that never reaches the signing loop below (which takes *windows*.zip)
# and keeps the short in-run retention, so counting it would report a run as
# signable when the zips it actually needs are already gone.
live=0; expired=0; deadline=""
while IFS=$'\t' read -r aname aexpired aexpires; do
  case "$aname" in
    cli-bins-*) continue ;;
    *windows*)  ;;
    *)          continue ;;
  esac
  if [ "$aexpired" = "true" ]; then
    expired=$((expired + 1))
  else
    live=$((live + 1))
    # The earliest expiry among them is the date the signing window shuts.
    # An explicit if, not `A || B && C`: that list evaluates to false whenever
    # no assignment happens, and `set -e` would end the run on it.
    if [ -z "$deadline" ] || [[ "${aexpires%%T*}" < "$deadline" ]]; then
      deadline="${aexpires%%T*}"
    fi
  fi
done < <(gh api "repos/$REPO/actions/runs/$RUN_ID/artifacts" --paginate \
           --jq '.artifacts[] | [.name, (.expired | tostring), .expires_at] | @tsv')
if [ "$live" -eq 0 ]; then
  if [ "$expired" -gt 0 ]; then
    started="$(gh api "repos/$REPO/actions/runs/$RUN_ID" --jq '.created_at' 2>/dev/null || true)"
    {
      echo ""
      echo "──────────────────────────────────────────────────────────────────────"
      echo " EXPIRED: run $RUN_ID has no Windows artifact left to sign."
      echo " All $expired of them are past their retention. Nothing can be"
      echo " published for $TAG until they are rebuilt."
      echo "──────────────────────────────────────────────────────────────────────"
      echo ""
      echo " Rebuild them by re-running that run's Windows jobs:"
      echo ""
      echo "     gh run rerun --repo $REPO --job <id>"
      echo ""
      echo " for each of:"
    } >&2
    gh run view "$RUN_ID" --repo "$REPO" --json jobs \
      --jq '.jobs[] | select(.name | test("[Ww]indows")) | "     \(.databaseId)  \(.name)"' >&2 || true
    {
      echo ""
      echo " GitHub allows a re-run for 30 days after the run, and this one started"
      echo " ${started:-at an unknown date}. The run id does not change, so re-run"
      echo " this script once the jobs finish. Past that window, tag a new release"
      echo " and sign that one instead."
      echo ""
    } >&2
  else
    echo "Run $RUN_ID carries no Windows artifacts. Check that its Windows build jobs succeeded." >&2
  fi
  exit 1
fi
echo ">> $live Windows artifact(s) to sign on run $RUN_ID (earliest expiry: ${deadline:-unknown})"

work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT; cd "$work"

echo ">> Downloading Windows artifacts from run $RUN_ID ..."
# Filter to the Windows artifacts only — the run also carries Docker buildx
# "*.dockerbuild" build-record artifacts that `gh run download` cannot unzip
# ("not a valid zip file"), which would abort the whole download under set -e.
gh run download "$RUN_ID" --repo "$REPO" --dir artifacts --pattern '*windows*'

# Collect Windows zips (each artifact lands in its own subdirectory). bash 3.2-safe.
zips=()
while IFS= read -r -d '' z; do zips+=("$z"); done \
  < <(find artifacts -type f -iname '*windows*.zip' -print0)
[ "${#zips[@]}" -gt 0 ] || { echo "No Windows artifacts found in run $RUN_ID."; exit 1; }

signed=()
for z in "${zips[@]}"; do
  bn="$(basename "$z")"
  echo ">> $bn"
  d="$(mktemp -d)"
  unzip -q "$z" -d "$d"
  while IFS= read -r -d '' exe; do
    echo "   signing $(basename "$exe")"
    jsign "${JSIGN_ARGS[@]}" "$exe"
  done < <(find "$d" -type f -name '*.exe' -print0)

  # Portable zip: re-zip the signed .exe under its original artifact name.
  out="$work/$bn"
  ( cd "$d" && zip -qr "$out" . )
  signed+=("$out")

  # Desktop GUI apps also ship a signed NSIS installer built from the signed
  # .exe. The CLI (kapi-cli_*) stays zip-only — CLIs install via winget/scoop.
  # Desktop zips are hyphen-delimited (kapi-<ver>-windows / bowrain-<ver>-windows);
  # the kapi-[0-9]* glob matches the desktop app but not kapi-cli_*/kapi-bowrain_*.
  app_dir=""; app_name=""
  case "$bn" in
    bowrain-[0-9]*windows*) app_dir="bowrain/apps/bowrain"; app_name="Bowrain" ;;
    kapi-[0-9]*windows*)    app_dir="apps/kapi-desktop";    app_name="Kapi" ;;
  esac
  if [ -n "$app_dir" ]; then
    arch=amd64; case "$bn" in *arm64*) arch=arm64 ;; esac
    setup="$work/${bn%-windows-*}-windows-${arch}-setup.exe"
    echo "   building installer ${setup##*/}"
    build_nsis_installer "$app_dir" "$app_name" "$d/${app_name}.exe" "$arch" "$setup"
    echo "   signing $(basename "$setup")"
    jsign "${JSIGN_ARGS[@]}" "$setup"
    signed+=("$setup")
  fi
  rm -rf "$d"
done

echo ">> Uploading signed Windows assets to release $TAG ..."
gh release upload "$TAG" --repo "$REPO" --clobber "${signed[@]}"

# List the signed CLI Windows zips in checksums.txt, as the other CLI platforms
# are; desktop zips were never listed there. The release workflow may already
# list the unsigned zip, so its line is replaced rather than kept.
if gh release download "$TAG" --repo "$REPO" --pattern checksums.txt --dir "$work" 2>/dev/null; then
  cli_zips=()
  for f in "${signed[@]}"; do
    case "$(basename "$f")" in kapi-cli_*_windows_*.zip) cli_zips+=("$f") ;; esac
  done
  if [ "${#cli_zips[@]}" -gt 0 ] && set_checksums "$work/checksums.txt" "${cli_zips[@]}"; then
    echo ">> Uploading checksums.txt with the signed Windows zips' checksums ..."
    gh release upload "$TAG" --repo "$REPO" --clobber "$work/checksums.txt"
  fi
fi

echo "✅ Signed Windows artifacts added to release $TAG:"
for f in "${signed[@]}"; do echo "   • ${f##*/}"; done

# The release now carries every asset scripts/lib/release-assets.json lists,
# signed Windows ones included, or this stops before announcing it anywhere.
python3 "$REPO_ROOT/scripts/release-assets.py" check-release "$TRACK" "$TAG" --complete

# Now that the signed CLI zip + desktop setup.exe are on the release, kick off
# three INDEPENDENT post-signing workflows:
#
#   1. winget.yml          — bumps Neokapi.KapiCli + Neokapi.Kapi in winget-pkgs.
#   2. appcast-windows.yml — publishes the Windows in-app-update feed (the Wails
#                            native updater swaps the signed .exe).
#   3. release-docs.yml    — re-splices the docs installation page's download
#                            links now that the signed Windows assets exist, and
#                            opens/updates the rolling download-links PR.
#
# They're decoupled so a prerelease can publish the Windows update feed WITHOUT
# pushing an rc to the public winget catalog:
#   SKIP_WINGET=1   skip the winget submission only.
#   SKIP_APPCAST=1  skip the update-feed only.
#   SKIP_DOCS=1     skip the website download-link refresh only.
if ! command -v gh >/dev/null 2>&1; then
  echo ">> gh not found — skipping all dispatches. Run later:" >&2
  echo "     gh workflow run winget.yml -f tag=$TAG" >&2
  echo "     gh workflow run appcast-windows.yml -f tag=$TAG" >&2
  echo "     gh workflow run release-docs.yml -f tag=$TAG" >&2
else
  if [ "$TRACK" = "bowrain" ]; then
    echo ">> bowrain track — winget has no bowrain package (Neokapi.KapiCli/Neokapi.Kapi are kapi-only); skipping winget."
  elif [ "${SKIP_WINGET:-0}" = "1" ]; then
    echo ">> SKIP_WINGET=1 — not submitting to winget. Run later: gh workflow run winget.yml -f tag=$TAG"
  else
    echo ">> Dispatching winget publish (winget.yml) for $TAG ..."
    if gh workflow run winget.yml --repo "$REPO" -f tag="$TAG"; then
      echo "   winget.yml dispatched — watch: gh run list --workflow=winget.yml --repo $REPO"
    else
      echo "   ⚠ winget dispatch failed; the signed assets are still published. Retry: gh workflow run winget.yml -f tag=$TAG" >&2
    fi
  fi

  if [ "${SKIP_APPCAST:-0}" = "1" ]; then
    echo ">> SKIP_APPCAST=1 — not publishing the Windows update feed. Run later: gh workflow run appcast-windows.yml -f tag=$TAG"
  else
    echo ">> Dispatching Windows update-feed publish (appcast-windows.yml) for $TAG ..."
    if gh workflow run appcast-windows.yml --repo "$REPO" -f tag="$TAG"; then
      echo "   appcast-windows.yml dispatched — watch: gh run list --workflow=appcast-windows.yml --repo $REPO"
    else
      echo "   ⚠ appcast-windows dispatch failed. Retry: gh workflow run appcast-windows.yml -f tag=$TAG" >&2
    fi
  fi

  # Refresh the docs installation-page download links now that the signed
  # Windows assets are on the release (both tracks have a Windows download row).
  # release-docs.yml re-splices the page and force-updates the rolling PR.
  if [ "${SKIP_DOCS:-0}" = "1" ]; then
    echo ">> SKIP_DOCS=1 — not refreshing website download links. Run later: gh workflow run release-docs.yml -f tag=$TAG"
  else
    echo ">> Dispatching website download-link refresh (release-docs.yml) for $TAG ..."
    if gh workflow run release-docs.yml --repo "$REPO" -f tag="$TAG"; then
      echo "   release-docs.yml dispatched — watch: gh run list --workflow=release-docs.yml --repo $REPO"
    else
      echo "   ⚠ release-docs dispatch failed. Retry: gh workflow run release-docs.yml -f tag=$TAG" >&2
    fi
  fi
fi
