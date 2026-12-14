#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
repo=github.com/neokapi/neokapi
modules='{{with .Module}}{{if not .Main}}{{.Path}}{{end}}{{end}}'

for module in "$@"; do
  case "$module" in
    .|host|bowrain/core) allowed="" ;;
    cli|apps/kapi-desktop) allowed="host" ;;
    kapi|bowrain/plugin) allowed="host cli" ;;
    bowrain) allowed="host bowrain/core" ;;
    *) echo "No import policy for module $module" >&2; exit 1 ;;
  esac

  GOWORK=off "${GO:-go}" -C "$root/$module" list -mod=readonly -deps -f "$modules" ./... |
    sort -u | while IFS= read -r dependency; do
      case "$dependency" in
        "$repo"/*)
          [[ " $allowed " == *" ${dependency#"$repo"/} "* ]] && continue
          ;;
        github.com/spf13/cobra)
          case "$module" in .|host|apps/kapi-desktop|bowrain/core) ;; *) continue ;; esac
          ;;
        github.com/spf13/viper)
          [[ "$module" == . ]] || continue
          ;;
        github.com/wailsapp/wails/*|github.com/labstack/echo/*|github.com/coreos/go-oidc/*|github.com/keycloak/*|github.com/neokapi/platform)
          case "$module" in .|kapi) ;; *) continue ;; esac
          ;;
        *) continue ;;
      esac
      echo "$module imports $dependency" >&2
      exit 1
    done

  # A client of the server decodes wire types and needs no store. The API
  # client and the Bowrain Desktop shell must link no SQLite, under the tags
  # the shell ships with too.
  case "$module" in
    host) sqlite_free="./venue/client" ;;
    bowrain) sqlite_free="./apps/bowrain/..." ;;
    *) sqlite_free="" ;;
  esac
  for pattern in $sqlite_free; do
    for tags in "" production; do
      # Captured first: under pipefail, grep -q closing the pipe early would
      # make a found match read as a failed pipeline.
      deps=$(GOWORK=off "${GO:-go}" -C "$root/$module" list -mod=readonly -tags "$tags" -deps "$pattern")
      if grep -qx 'github.com/mattn/go-sqlite3' <<<"$deps"; then
        echo "$module $pattern links github.com/mattn/go-sqlite3 (tags: ${tags:-none})" >&2
        exit 1
      fi
    done
  done
done
