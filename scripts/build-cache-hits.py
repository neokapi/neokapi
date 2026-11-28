#!/usr/bin/env python3
"""Report how many build steps each image build in this job took from the
layer cache.

    scripts/build-cache-hits.py
    scripts/build-cache-hits.py --self-test

BuildKit marks a reused step CACHED in the build log and counts them in each
build's history record (cached and completed steps). Nothing else reads
that count, so a cache scope that drifted would turn every build cold and
show only as a slower job. This prints one line per build of the current
builder, as a notice and in the step summary.

The count includes setup and export steps BuildKit reports, so a fully
reused build reads close to, not exactly, all of its steps. The report never
fails the job: a builder without history or a docker without the command
prints why and exits 0.
"""

from __future__ import annotations

import json
import os
import subprocess
import sys


def docker(*args: str) -> str:
    return subprocess.run(["docker", "buildx", "history", *args], check=True, capture_output=True,
                          text=True, timeout=120).stdout


def records(listing: str) -> list[dict]:
    """The records in `history ls --format json`: a JSON array, or one JSON
    object per line (the form buildx prints)."""
    listing = listing.strip()
    if not listing:
        return []
    try:
        data = json.loads(listing)
        return data if isinstance(data, list) else [data]
    except ValueError:
        return [json.loads(row) for row in listing.splitlines() if row.strip()]


def pick(record: dict, *keys: str):
    for k in keys:
        if k in record:
            return record[k]
    return None


def line(record: dict) -> str:
    name = pick(record, "name", "Name", "dockerfile", "Dockerfile", "ref", "Ref", "ID") or "build"
    cached = pick(record, "cached_steps", "NumCachedSteps")
    total = pick(record, "total_steps", "NumTotalSteps", "completed_steps", "NumCompletedSteps")
    if not isinstance(cached, int) or not isinstance(total, int) or total <= 0:
        return f"{name}: no step counts in its build record"
    return f"{name}: {cached} of {total} build steps from the cache ({100 * cached / total:.0f}%)"


def main() -> int:
    try:
        rows = records(docker("ls", "--format", "json", "--no-trunc"))
    except (OSError, subprocess.SubprocessError, ValueError) as err:
        print(f"build-cache-hits: no build history to read ({err})")
        return 0
    if not rows:
        print("build-cache-hits: the active builder recorded no builds")
        return 0
    # history ls lists the newest first; the job built them oldest first.
    rows.sort(key=lambda r: str(pick(r, "created_at", "CreatedAt", "StartedAt") or ""))
    lines = [line(r) for r in rows]
    for text in lines:
        print(f"::notice title=Layer cache hits::{text}")
    summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if summary:
        with open(summary, "a") as fh:
            fh.write("Layer cache hits:\n\n" + "".join(f"- {t}\n" for t in lines))
    return 0


def self_test() -> int:
    failures = []
    listed = ('{"cached_steps":13,"completed_steps":28,"created_at":"2026-11-28T17:00:38Z",'
              '"name":"neokapi/bowrain/docker/bowrain-server","ref":"b/b0/ylbm"}\n'
              '{"cached_steps":0,"completed_steps":14,"created_at":"2026-11-28T17:05:53Z",'
              '"name":"neokapi/bowrain/docker/keycloak","ref":"b/b0/imag"}\n')
    rows = records(listed)
    if [line(r) for r in rows] != ["neokapi/bowrain/docker/bowrain-server: 13 of 28 build steps from the cache (46%)",
                                   "neokapi/bowrain/docker/keycloak: 0 of 14 build steps from the cache (0%)"]:
        failures.append(f"the lines buildx prints, one record each: {[line(r) for r in rows]}")
    if len(records('[{"ID": "a"}, {"ID": "b"}]')) != 2:
        failures.append("a JSON array of records reads as its records")
    if records("") != []:
        failures.append("an empty listing has no records")
    got = line({"Name": "bowrain-server", "NumCachedSteps": 72, "NumTotalSteps": 74})
    if got != "bowrain-server: 72 of 74 build steps from the cache (97%)":
        failures.append(f"report line: {got}")
    if "no step counts" not in line({"Name": "x", "NumTotalSteps": 0}):
        failures.append("a record without counts says so")
    if failures:
        print("build-cache-hits self-test: FAIL")
        for f in failures:
            print("  " + f)
        return 1
    print("build-cache-hits self-test: OK")
    return 0


if __name__ == "__main__":
    sys.exit(self_test() if sys.argv[1:] == ["--self-test"] else main())
