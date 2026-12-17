#!/usr/bin/env python3
"""Check the public main bundle after this repository's nightly translation run."""

import http.client
import json
import os
import re
import sys
import time
import urllib.request
from datetime import datetime
from pathlib import Path

# The same public project as .github/actions/pull-bundle. Its IDs survive a rename.
WORKSPACE, PROJECT = "JebbHM4U", "uek630Q5"
POINTER = f"content/{WORKSPACE}/{PROJECT}/streams/main/latest.json"


def expected_run(lines):
    result = None
    for line in lines:
        if line.strip():
            record = json.loads(line)
            if record.get("type") == "result":
                result = record
    if result is None:
        raise ValueError("no result")
    run = result["run"]
    if run["state"] != "converged" or (result.get("stream") or {}).get("name", "main") != "main":
        return None
    if type(run["passes"]) is not int or run["passes"] < 0:
        raise ValueError("invalid pass count")
    if run["passes"] == 0:
        return None
    if not re.fullmatch(r"[a-zA-Z0-9_-]{1,128}", run["id"]):
        raise ValueError("invalid run id")
    return run["id"]


def current(data, run_id, started):
    if (data["kind"], data["workspace"], data["project"], data["stream"]) != (
        "pointer", WORKSPACE, PROJECT, "main"
    ):
        raise ValueError("wrong pointer")
    # One quiet summary can cover several runs. A later publication can
    # therefore have a different run ID.
    published = datetime.fromisoformat(data["published_at"].replace("Z", "+00:00"))
    if published.tzinfo is None:
        raise ValueError("missing time zone")
    return data.get("run_id") == run_id or published.timestamp() >= started


def inspect(fetch, run_id, started, deadline, clock=time.monotonic, wait=time.sleep):
    while True:
        try:
            if current(fetch(), run_id, started):
                return None
            reason = "The public main bundle still predates this run. Identical content keeps the previous publication."
        except (OSError, ValueError, KeyError, TypeError, AttributeError, http.client.HTTPException):
            reason = "Could not read a valid publication pointer for the public main bundle."
        remaining = deadline - clock()
        if remaining <= 0:
            return reason
        wait(min(30, remaining))


def record():
    with Path(os.environ["UP_STREAM"]).open(encoding="utf-8") as stream:
        run_id = expected_run(stream)
    if run_id is None:
        print("No completed translation pass on main to check.")
        return
    with Path(os.environ["GITHUB_OUTPUT"]).open("a", encoding="utf-8") as output:
        print(f"run={run_id}", file=output)


def check():
    run_id = os.environ["UP_RUN"]
    base = os.environ["CDN_URL"].rstrip("/")
    if not base.startswith("https://"):
        return "Set DOCS_CDN_URL to the public HTTPS address to check publication."

    def fetch():
        req = urllib.request.Request(f"{base}/{POINTER}", headers={"Cache-Control": "no-cache"})
        with urllib.request.urlopen(req, timeout=10) as response:
            return json.loads(response.read(65536))

    # Allow for the quiet period, a 15 minute publish and the pointer cache.
    return inspect(fetch, run_id, int(os.environ["UP_STARTED"]), time.monotonic() + 1020)


def self_test():
    run = {"id": "new", "state": "converged", "passes": 1}
    result = {"type": "result", "run": run}
    assert expected_run(['{"type":"log"}', json.dumps(result)]) == "new"
    for field, value in (("state", "running"), ("state", "parked"), ("passes", 0)):
        assert expected_run([json.dumps(dict(result, run={**run, field: value}))]) is None
    assert expected_run([json.dumps(dict(result, stream={"name": "preview"}))]) is None
    for invalid in ([], ["{}"], ["{"], [json.dumps(dict(result, run=dict(run, id="id\nnext=1")))]):
        try:
            expected_run(invalid)
        except ValueError:
            continue
        raise AssertionError("accepted invalid result")
    old = dict(kind="pointer", workspace=WORKSPACE, project=PROJECT, stream="main",
               run_id="old", published_at="2026-12-16T17:59:45Z")
    start = int(datetime.fromisoformat("2026-12-16T19:00:00+00:00").timestamp())
    assert "predates" in inspect(lambda: old, "new", start, 0)
    assert "valid" in inspect(lambda: dict(old, project="other"), "new", start, 0)
    assert "valid" in inspect(lambda: {}, "new", start, 0)
    assert current(dict(old, run_id="new"), "new", start)
    later = dict(old, published_at="2026-12-16T19:02:00.123456789Z")
    readings = iter([old, later])
    pauses = []
    assert inspect(lambda: next(readings), "new", start, 30, lambda: 0, pauses.append) is None
    assert pauses == [30]
    print("Bundle freshness fixtures passed.")


if __name__ == "__main__":
    if sys.argv[1:] == ["--self-test"]:
        self_test()
    else:
        try:
            warning = record() if sys.argv[1:] == ["--record"] else check()
        except (OSError, ValueError, KeyError, TypeError, AttributeError):
            warning = "Could not identify a server run in the kapi up result."
        if warning:
            print(f"::warning title=Translation publication::{warning}")
