#!/usr/bin/env python3
"""Report how many build steps each image build in this job took from the
layer cache.

    scripts/build-cache-hits.py
    scripts/build-cache-hits.py --self-test

BuildKit marks a reused step CACHED in the build log and counts them in each
build's history record (NumCachedSteps of NumTotalSteps). Nothing else reads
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


def parse_ids(listing: str) -> list[str]:
    """Build ids from `history ls --format json`: a JSON array, or one JSON
    object per line."""
    listing = listing.strip()
    if not listing:
        return []
    try:
        data = json.loads(listing)
        rows = data if isinstance(data, list) else [data]
    except ValueError:
        rows = [json.loads(line) for line in listing.splitlines() if line.strip()]
    return [str(r.get("ID") or r.get("Ref")) for r in rows if r.get("ID") or r.get("Ref")]


def line(record: dict) -> str:
    name = record.get("Name") or record.get("Dockerfile") or record.get("Ref") or "build"
    cached, total = record.get("NumCachedSteps"), record.get("NumTotalSteps")
    if not isinstance(cached, int) or not isinstance(total, int) or total <= 0:
        return f"{name}: no step counts in its build record"
    return f"{name}: {cached} of {total} build steps from the cache ({100 * cached / total:.0f}%)"


def main() -> int:
    try:
        ids = parse_ids(docker("ls", "--format", "json", "--no-trunc"))
    except (OSError, subprocess.SubprocessError, ValueError) as err:
        print(f"build-cache-hits: no build history to read ({err})")
        return 0
    lines = []
    for ref in reversed(ids):  # oldest first, the order the job built them
        try:
            lines.append(line(json.loads(docker("inspect", ref, "--format", "json"))))
        except (OSError, subprocess.SubprocessError, ValueError) as err:
            lines.append(f"{ref}: build record unreadable ({err})")
    if not lines:
        report = []
        for args in (["ls"], ["history", "ls"], ["history", "ls", "--format", "json", "--no-trunc"],
                     ["history", "inspect", "--format", "json"], ["version"]):
            try:
                r = subprocess.run(["docker", "buildx", *args], capture_output=True, text=True, timeout=60)
                report.append(f"$ docker buildx {' '.join(args)} (exit {r.returncode})\n{r.stdout[:2000]}{r.stderr[:500]}")
            except (OSError, subprocess.SubprocessError) as err:
                report.append(f"$ docker buildx {' '.join(args)}: {err}")
        print("build-cache-hits: the active builder recorded no builds.\n" + "\n".join(report))
        return 0
    summary = os.environ.get("GITHUB_STEP_SUMMARY")
    for text in lines:
        print(f"::notice title=Layer cache hits::{text}")
    if summary:
        with open(summary, "a") as fh:
            fh.write("Layer cache hits:\n\n" + "".join(f"- {t}\n" for t in lines))
    return 0


def self_test() -> int:
    failures = []
    if parse_ids('[{"ID": "a"}, {"ID": "b"}]') != ["a", "b"]:
        failures.append("a JSON array of records gives their ids")
    if parse_ids('{"ID": "a"}\n{"ID": "b"}\n') != ["a", "b"]:
        failures.append("one JSON object per line gives their ids")
    if parse_ids("") != []:
        failures.append("an empty listing gives no ids")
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
