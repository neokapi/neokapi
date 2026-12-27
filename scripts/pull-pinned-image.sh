#!/usr/bin/env bash
# Pull a pinned image for a release build and print the reference to run.
#
#   image="$(scripts/pull-pinned-image.sh almalinux:8@sha256:<digest>)"
#   docker run --rm "$image" ...
#
# The copy in this organisation's GitHub registry comes first
# (mirror-images.yml makes it). Amazon's public registry limits the address of a
# shared runner ("toomanyrequests: Data limit exceeded"), which stopped a
# release build. When the copy is missing or its pull fails, the original of the
# same digest is pulled instead, with a warning. Docker checks the content
# against the digest in both cases, so both are the same image.
#
#   scripts/pull-pinned-image.sh --self-test
set -euo pipefail

copies="ghcr.io/neokapi"
originals="public.ecr.aws/docker/library"

pull() {
  local pin="$1"
  if [[ ! "$pin" =~ ^[a-z0-9]+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$ ]]; then
    echo "pull-pinned-image: want name:tag@sha256:<digest>, got '$pin'" >&2
    return 2
  fi
  # Standard output has the reference only.
  if docker pull "$copies/$pin" >&2; then
    echo "$copies/$pin"
    return 0
  fi
  echo "::warning::$copies/${pin%%@*} could not be pulled; using $originals/${pin%%@*} by the same digest. Run mirror-images.yml to copy it." >&2
  docker pull "$originals/$pin" >&2 || return 1
  echo "$originals/$pin"
}

self_test() {
  local dir pin out status failed=0
  dir="$(mktemp -d)"
  # shellcheck disable=SC2064
  trap "rm -rf '$dir'" EXIT
  pin="almalinux:8@sha256:$(printf 'a%.0s' {1..64})"
  # A docker that pulls only what HAVE lists, and prints as docker does.
  cat > "$dir/docker" <<'SH'
#!/usr/bin/env bash
echo "$2" >> "$LOG"
echo "Pulling $2"
case " $HAVE " in *" ${2%%/*} "*) exit 0 ;; esac
echo "toomanyrequests: Data limit exceeded" >&2
exit 1
SH
  chmod +x "$dir/docker"

  check() { # <name> <registries that answer> <pin> <status> <stdout> <pulls>
    : > "$dir/log"
    status=0
    out="$(PATH="$dir:$PATH" LOG="$dir/log" HAVE="$2" bash "${BASH_SOURCE[0]}" "$3" 2> "$dir/err")" || status=$?
    if [ "$status" != "$4" ] || [ "$out" != "$5" ] || [ "$(wc -l < "$dir/log" | tr -d ' ')" != "$6" ]; then
      echo "FAIL $1: status $status, output '$out', pulls: $(tr '\n' ' ' < "$dir/log")" >&2
      failed=1
    fi
  }
  check "the copy is used" "ghcr.io public.ecr.aws" "$pin" 0 "$copies/$pin" 1
  check "no copy" "public.ecr.aws" "$pin" 0 "$originals/$pin" 2
  if ! grep -q '^::warning::' "$dir/err"; then
    echo "FAIL no copy: no warning" >&2
    failed=1
  fi
  check "neither registry answers" "" "$pin" 1 "" 2
  check "a tag without a digest" "ghcr.io" "almalinux:8" 2 "" 0
  check "another registry" "ghcr.io" "evil.example/almalinux:8${pin#almalinux:8}" 2 "" 0
  [ "$failed" = 0 ] || return 1
  echo "pull-pinned-image: self-test passed"
}

case "${1:?an image, name:tag@sha256:<digest>}" in
  --self-test) self_test ;;
  *) pull "$1" ;;
esac
