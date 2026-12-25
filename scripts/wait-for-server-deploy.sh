#!/usr/bin/env bash
# Wait until the server in production contains a commit, for a web deploy that
# may need it (.github/workflows/deploy-web.yml).
#
# The commit's own server deploy can be replaced by a newer one, or fail while a
# newer one rolls out. So this reads what production runs, and not how that one
# deploy ended: a deployment's image names its commit. While two versions of the
# server answer side by side, both have to contain it.
#
# Exits 0 at once when the commit started no server deploy, 0 when the server
# contains it, and 1 when it does not after WAIT_MINUTES.
#
# Env: GH_SHA, GH_REPO, GH_TOKEN, CLUSTER, SERVICE. Optional: WAIT_MINUTES (50),
# POLL_SECONDS (20). Needs a full clone, gh, aws and jq.
set -euo pipefail

: "${GH_SHA:?}" "${GH_REPO:?}" "${CLUSTER:?}" "${SERVICE:?}"
minutes="${WAIT_MINUTES:-50}"
poll="${POLL_SECONDS:-20}"

started="$(gh run list --repo "$GH_REPO" --workflow deploy-server.yml --commit "$GH_SHA" \
  --json databaseId --jq length)"
if [ "$started" = "0" ]; then
  echo "$GH_SHA changes no server; nothing to wait for."
  exit 0
fi

# The commit of every version of the server that has a task running.
running() {
  local td image
  aws ecs describe-services --cluster "$CLUSTER" --services "$SERVICE" --output json \
    | jq -r '.services[0].deployments[] | select(.runningCount > 0) | .taskDefinition' \
    | while read -r td; do
        image="$(aws ecs describe-task-definition --task-definition "$td" --output json \
          | jq -r '.taskDefinition.containerDefinitions[] | select(.name == "bowrain-server") | .image')"
        grep -oE '^[0-9a-f]{40}$' <<< "${image##*:}" || echo unknown
      done
}

contains() {
  [ "$1" != "unknown" ] || return 1
  # A commit merged after this checkout is not in it yet.
  git cat-file -e "$1^{commit}" 2>/dev/null || git fetch -q origin main
  git merge-base --is-ancestor "$GH_SHA" "$1" 2>/dev/null
}

end=$((SECONDS + minutes * 60))
while :; do
  versions="$(running)"
  echo "$(date -u +%H:%M:%S) production runs ${versions//$'\n'/ and }"
  live=true
  [ -n "$versions" ] || live=false
  for version in $versions; do
    contains "$version" || live=false
  done
  if [ "$live" = "true" ]; then
    echo "The server contains $GH_SHA."
    exit 0
  fi
  if [ "$SECONDS" -ge "$end" ]; then
    echo "::error::the server of $GH_SHA was not live after $minutes minutes, so the web app stays at its last version. Deploy the server. The next deploy of the web app then carries this commit too."
    exit 1
  fi
  sleep "$poll"
done
