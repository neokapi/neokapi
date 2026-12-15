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
#   BOWRAIN_DELIVERY_WAIT       seconds to wait for the delivery (default 1800)
#
# The files are sent against HEAD, the commit the run checked out, so the pull
# request merges them into the branch as it is now. A run whose owned paths
# did not change sends nothing and exits 0.
#
# Bowrain accepts the files and delivers them in the background, so a large
# delivery outlasts no proxy's timeout. The script polls the delivery until it
# ends and says what it did: opened the pull request, updated it, or found
# the files already match the base. While the connector runs another
# delivery, the script waits for that one and sends again; while Bowrain is
# busy, it sends again after the wait Bowrain asks for.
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

  # url, deadline and msg are read and set by await, which runs inside.
  local work count base url deadline msg=""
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

  url="${BOWRAIN_SERVER_URL%/}/api/v1/${BOWRAIN_WORKSPACE}/connectors/${BOWRAIN_DELIVERY_CONNECTOR}/deliveries"
  deadline=$((SECONDS + ${BOWRAIN_DELIVERY_WAIT:-1800}))

  # Send the files. Bowrain answers 409 while the connector runs another
  # delivery, naming it: wait for that one to end, then send again. It
  # answers 503 while it runs as many deliveries as it can: send again after
  # its Retry-After, doubling the wait each time up to four minutes.
  local code id backoff=0 wait
  while :; do
    code="$(curl -sS -D "$work/headers" -o "$work/answer.json" -w '%{http_code}' -X POST \
      -H "Authorization: Bearer ${BOWRAIN_AUTH_TOKEN}" -H "Content-Type: application/json" \
      --data-binary "@$work/body.json" "$url" || true)"
    case "$code" in
      202) break ;;
      409)
        id="$(field delivery "$work/answer.json")"
        echo "bowrain-deliver: the connector is running delivery ${id}; waiting for it to end."
        await "$id" other || [ "$?" -eq 1 ] || return 1
        ;;
      503)
        wait="$(awk 'tolower($1) == "retry-after:" { print $2 + 0 }' "$work/headers")"
        wait=$(( ${wait:-30} > 0 ? ${wait:-30} : 30 ))
        wait=$(( backoff > wait ? backoff : wait ))
        backoff=$(( wait * 2 > 240 ? 240 : wait * 2 ))
        if [ $((SECONDS + wait)) -ge "$deadline" ]; then
          echo "::error title=Delivery not accepted::Bowrain was busy for ${BOWRAIN_DELIVERY_WAIT:-1800}s: $(head -c 2000 "$work/answer.json")"
          return 1
        fi
        echo "bowrain-deliver: Bowrain is busy; sending again in ${wait}s."
        sleep "$wait"
        ;;
      *)
        echo "::error title=Delivery failed::Bowrain answered ${code}: $(head -c 2000 "$work/answer.json")"
        return 1
        ;;
    esac
  done
  id="$(field id "$work/answer.json")"
  echo "bowrain-deliver: Bowrain accepted ${count} file(s) as delivery ${id}."
  await "$id" || return 1
  echo "bowrain-deliver: ${msg}"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    echo "${msg}" >> "$GITHUB_STEP_SUMMARY"
  fi
}

# field prints one string field of a JSON answer.
field() {
  python3 -I -c 'import json,sys; print(json.load(open(sys.argv[2])).get(sys.argv[1], ""))' "$1" "$2"
}

# await polls delivery $1 of $url until it ends, and leaves its last sentence
# in msg. It returns 0 when the delivery is done, 1 when it failed, and 2 when
# it outlasts the deadline or Bowrain does not answer six polls in a row. With
# $2 set to "other", the delivery is another run's, and its failure is noted
# rather than reported as this run's.
await() {
  local id="$1" other="${2:-}" misses=0 line state last="" code
  : > "$work/poll.json"
  while :; do
    code="$(curl -sS -o "$work/poll.json" -w '%{http_code}' \
      -H "Authorization: Bearer ${BOWRAIN_AUTH_TOKEN}" "${url}/${id}" || true)"
    if [ "$code" = "200" ]; then
      misses=0
      line="$(describe "$work/poll.json")"
      state="${line%%$'\t'*}"
      msg="${line#*$'\t'}"
      case "$state" in
        done) return 0 ;;
        failed)
          if [ -n "$other" ]; then
            echo "bowrain-deliver: delivery ${id} failed: ${msg}"
          else
            echo "::error title=Delivery failed::delivery ${id}: ${msg}"
          fi
          return 1
          ;;
      esac
      if [ "$msg" != "$last" ]; then
        echo "bowrain-deliver: ${msg}"
        last="$msg"
      fi
    else
      misses=$((misses + 1))
      if [ "$misses" -ge 6 ]; then
        echo "::error title=Delivery unknown::Bowrain answered ${code} to ${misses} polls of delivery ${id}: $(head -c 2000 "$work/poll.json" 2>/dev/null)"
        return 2
      fi
    fi
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "::error title=Delivery unfinished::delivery ${id} was still running after ${BOWRAIN_DELIVERY_WAIT:-1800}s: ${msg:-}"
      return 2
    fi
    sleep 5
  done
}

# describe reads a delivery's status as Bowrain answers it and prints its
# state, a tab, and a sentence saying where the delivery stands or what it
# did.
describe() {
  python3 -I -c '
import json, sys
st = json.load(open(sys.argv[1]))
state, files, written = st.get("state", ""), st.get("files", 0), st.get("written", 0)
outcome, error = st.get("outcome", ""), st.get("error", "")
url = (st.get("pull_request") or {}).get("url", "")
if state == "running":
    msg = f"{written} of {files} file(s) written"
elif state == "failed":
    msg = error or "the delivery failed"
elif outcome == "opened":
    msg = f"Bowrain opened {url} with {files} file(s)"
elif outcome == "updated":
    msg = f"Bowrain updated {url} with {files} file(s)"
elif outcome == "unchanged":
    msg = f"no change: the {files} file(s) match the base, so the pull request was left as it was"
else:
    state, msg = "failed", f"Bowrain answered a delivery it did not describe: {json.dumps(st)[:500]}"
print(f"{state}\t{msg}")
' "$1"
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
' || exit 1
    # describe names what a delivery did: opened, updated or no change.
    expect() {
      printf '%s' "$1" > status.json
      local got
      got="$(describe status.json)"
      [ "$got" = "$2" ] || { echo "describe $1: got '$got', want '$2'" >&2; exit 1; }
    }
    pr='"pull_request":{"number":7,"url":"https://github.com/acme/site/pull/7"}'
    tab=$'\t'
    expect '{"state":"running","files":3,"written":1}' "running${tab}1 of 3 file(s) written"
    expect '{"state":"done","files":3,"outcome":"opened",'"$pr"'}' \
      "done${tab}Bowrain opened https://github.com/acme/site/pull/7 with 3 file(s)"
    expect '{"state":"done","files":3,"outcome":"updated",'"$pr"'}' \
      "done${tab}Bowrain updated https://github.com/acme/site/pull/7 with 3 file(s)"
    expect '{"state":"done","files":3,"outcome":"unchanged"}' \
      "done${tab}no change: the 3 file(s) match the base, so the pull request was left as it was"
    expect '{"state":"failed","error":"base is not on main"}' "failed${tab}base is not on main"
  ) || status=1
  [ "$status" -eq 0 ] && echo "bowrain-deliver self-test: ok"
  return "$status"
}

case "${1:-}" in
  --self-test) self_test ;;
  "" | -h | --help) usage ;;
  *) deliver "$@" ;;
esac
