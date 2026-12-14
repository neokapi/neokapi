#!/usr/bin/env bash
set -euo pipefail

fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
mkdir -p "$fixture/scripts"
cp "$(dirname "$0")/check-go-module-boundaries.sh" "$fixture/scripts/"
cd "$fixture"

check_import() {
  local module=$1 dependency=$2 version=$3 expected=$4 output
  mkdir -p "$module/adapter" dependency
  printf 'module %s\n\ngo 1.25\n' "$dependency" > dependency/go.mod
  printf 'package dependency\n' > dependency/lib.go
  cat > "$module/go.mod" <<MOD
module example.org/app

go 1.25

require $dependency $version
replace $dependency => "$fixture/dependency"
MOD
  printf 'package adapter\nimport _ "%s"\n' "$dependency" > "$module/adapter/adapter.go"
  printf 'package app\nimport _ "example.org/app/adapter"\n' > "$module/app.go"

  if output=$(scripts/check-go-module-boundaries.sh "$module" 2>&1); then
    [[ $expected == allow ]] || { echo "unexpectedly allowed $module -> $dependency" >&2; return 1; }
  else
    [[ $expected == deny && $output == *"$module imports $dependency"* ]] || { echo "$output" >&2; return 1; }
  fi
}

# check_sqlite builds a module whose package at pkg imports, or does not
# import, a stand-in for github.com/mattn/go-sqlite3 (behind build tag tags,
# when given) and expects the check to allow or deny it.
check_sqlite() {
  local module=$1 pkg=$2 links=$3 tags=$4 expected=$5 output dependency=github.com/mattn/go-sqlite3
  rm -rf "$module" sqlite
  mkdir -p "$module/$pkg" sqlite
  printf 'module %s\n\ngo 1.25\n' "$dependency" > sqlite/go.mod
  printf 'package sqlite3\n' > sqlite/lib.go
  cat > "$module/go.mod" <<MOD
module example.org/app

go 1.25

require $dependency v1.14.0
replace $dependency => "$fixture/sqlite"
MOD
  if [[ $links == yes ]]; then
    { [[ -n $tags ]] && printf '//go:build %s\n\n' "$tags"; printf 'package main\nimport _ "%s"\n' "$dependency"; } > "$module/$pkg/store.go"
  fi
  printf 'package main\nfunc main() {}\n' > "$module/$pkg/main.go"

  if output=$(scripts/check-go-module-boundaries.sh "$module" 2>&1); then
    [[ $expected == allow ]] || { echo "unexpectedly allowed $module/$pkg linking SQLite (tags: ${tags:-none})" >&2; return 1; }
  else
    [[ $expected == deny && $output == *"links $dependency"* ]] || { echo "$output" >&2; return 1; }
  fi
}

check_sqlite host venue/client yes "" deny
check_sqlite host venue/client no "" allow
check_sqlite bowrain apps/bowrain yes production deny
check_sqlite bowrain apps/bowrain/backend yes "" deny
check_sqlite bowrain apps/bowrain no "" allow
check_sqlite kapi venue/client yes "" allow

check_import . github.com/wailsapp/wails/v3 v3.0.0 deny
check_import . github.com/labstack/echo/v5 v5.0.0 deny
check_import . github.com/coreos/go-oidc/v3 v3.0.0 deny
check_import . github.com/spf13/viper v1.0.0 deny
check_import apps/kapi-desktop github.com/wailsapp/wails/v3 v3.0.0 allow
check_import bowrain github.com/labstack/echo/v5 v5.0.0 allow
check_import kapi github.com/wailsapp/wails/v3 v3.0.0 deny
echo "Go module boundary fixtures passed"
