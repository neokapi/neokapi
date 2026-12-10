#!/usr/bin/env bash
#
# bowrain-deliver.sh: hand the files a run changed to Bowrain, which commits
# them as its GitHub App on the connector's delivery branch and opens, or
# refreshes, the one pull request from that branch.
#
# A commit and a pull request made by the App start the repository's
# workflows the way a person's do, so the checks run without approval.
#
# Usage:
#     scripts/bowrain-deliver.sh <title> -- <pathspec>...
#     scripts/bowrain-deliver.sh --self-test
#
#   <title>     commit subject and pull-request title.
#   <pathspec>  the paths the run owns. Only changes under them are sent, so an
#               unrelated working-tree change never rides along. Pathspec magic
#               is honoured, as in scripts/auto-pr.sh.
#
# Environment:
#   BOWRAIN_SERVER_URL          e.g. https://app.bowrain.cloud
#   BOWRAIN_AUTH_TOKEN          a bwt_ token of a member who manages connectors
#   BOWRAIN_WORKSPACE           the workspace slug
#   BOWRAIN_DELIVERY_CONNECTOR  the forge connector's id
#   AUTO_PR_NOTE                the pull-request body
#
# The files are sent against HEAD, the commit the run checked out, so the pull
# request merges them into the branch as it is now. A run whose owned paths
# did not change sends nothing and exits 0.
set -euo pipefail

usage() {
  awk '/^# Usage:/ { on = 1 } on && !/^#/ { exit } on { sub(/^# ?/, ""); print }' "$0"
}

# payload reads `git status -z` records on stdin and writes the delivery JSON:
# each changed file's content and mode, and each removed file.
payload() {
  python3 -I -c '
import base64, json, os, stat, sys
base, title, body = sys.argv[1:4]
files = []
for rec in sys.stdin.buffer.read().split(b"\0"):
    if not rec:
        continue
    path = rec[3:].decode()
    if os.path.lexists(path):
        st = os.lstat(path)
        if not stat.S_ISREG(st.st_mode):
            sys.exit(f"bowrain-deliver: {path} is not a regular file")
        with open(path, "rb") as f:
            content = base64.b64encode(f.read()).decode()
        mode = "100755" if st.st_mode & stat.S_IXUSR else "100644"
        files.append({"path": path, "content": content, "mode": mode})
    else:
        files.append({"path": path, "delete": True})
json.dump({"base": base, "message": title, "title": title, "body": body, "files": files}, sys.stdout)
print(len(files), file=sys.stderr)
' "$@"
}

deliver() {
  local title="$1"
  shift
  [ "${1:-}" = "--" ] && shift
  if [ "$#" -eq 0 ]; then
    usage >&2
    exit 2
  fi
  : "${BOWRAIN_SERVER_URL:?}" "${BOWRAIN_AUTH_TOKEN:?}" "${BOWRAIN_WORKSPACE:?}" "${BOWRAIN_DELIVERY_CONNECTOR:?}"

  local work count base
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' RETURN
  git status --porcelain=v1 -z --untracked-files=all --no-renames -- "$@" > "$work/status"
  if [ ! -s "$work/status" ]; then
    echo "bowrain-deliver: nothing under the owned paths changed; nothing to deliver."
    return 0
  fi
  base="$(git rev-parse HEAD)"
  local body="${AUTO_PR_NOTE:-}"
  if [ -n "${GITHUB_RUN_ID:-}" ]; then
    # shellcheck disable=SC2016  # the backticks are markdown for the body
    body="$(printf 'Delivered by the `%s` workflow, run %s/%s/actions/runs/%s.\n\n%s' \
      "${GITHUB_WORKFLOW:-}" "${GITHUB_SERVER_URL:-https://github.com}" "${GITHUB_REPOSITORY:-}" "$GITHUB_RUN_ID" "$body")"
  fi
  count="$(payload "$base" "$title" "$body" < "$work/status" 2>&1 > "$work/body.json")"

  local url="${BOWRAIN_SERVER_URL%/}/api/v1/${BOWRAIN_WORKSPACE}/connectors/${BOWRAIN_DELIVERY_CONNECTOR}/deliveries"
  local code
  code="$(curl -sS -o "$work/answer.json" -w '%{http_code}' -X POST \
    -H "Authorization: Bearer ${BOWRAIN_AUTH_TOKEN}" -H "Content-Type: application/json" \
    --data-binary "@$work/body.json" "$url")"
  if [ "$code" != "200" ]; then
    echo "::error title=Delivery failed::Bowrain answered ${code}: $(head -c 2000 "$work/answer.json")"
    return 1
  fi
  local pr
  pr="$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1])).get("pull_request",{}).get("url",""))' "$work/answer.json")"
  if [ -z "$pr" ]; then
    echo "bowrain-deliver: the ${count} file(s) match the base; Bowrain opened nothing."
    return 0
  fi
  echo "bowrain-deliver: Bowrain delivered ${count} file(s): ${pr}"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    echo "Bowrain delivered ${count} file(s) as ${pr}" >> "$GITHUB_STEP_SUMMARY"
  fi
}

# self_test runs the payload over a scratch repository: a modified file, a new
# executable, a removed file, and a change outside the owned paths.
self_test() {
  local dir status=0
  dir="$(mktemp -d)"
  trap 'rm -rf "$dir"' RETURN
  (
    cd "$dir"
    git init -q
    git -c user.name=t -c user.email=t@t commit -q --allow-empty -m init
    mkdir -p owned other
    printf 'old' > owned/kept.json
    printf 'gone' > owned/gone.json
    git add -A
    git -c user.name=t -c user.email=t@t commit -q -m files
    printf 'new' > owned/kept.json
    printf '#!/bin/sh' > owned/run.sh
    chmod +x owned/run.sh
    rm owned/gone.json
    printf 'x' > other/stray.json
    git status --porcelain=v1 -z --untracked-files=all --no-renames -- owned |
      payload "$(git rev-parse HEAD)" t b 2>/dev/null > body.json
    python3 -I -c '
import base64, json, sys
files = {f["path"]: f for f in json.load(open("body.json"))["files"]}
assert set(files) == {"owned/kept.json", "owned/run.sh", "owned/gone.json"}, files
assert base64.b64decode(files["owned/kept.json"]["content"]) == b"new"
assert files["owned/run.sh"]["mode"] == "100755"
assert files["owned/gone.json"]["delete"] is True
'
  ) || status=1
  [ "$status" -eq 0 ] && echo "bowrain-deliver self-test: ok"
  return "$status"
}

case "${1:-}" in
  --self-test) self_test ;;
  "" | -h | --help) usage ;;
  *) deliver "$@" ;;
esac
