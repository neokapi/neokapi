#!/usr/bin/env bash
#
# Print the failed tests (and their captured output) from `go test -json`
# result files. The CI test jobs redirect -json to a file for JUnit
# conversion, which means a failure is otherwise invisible in the job log:
# you'd have to download an artifact. Every Go test lane calls this when it
# fails.
#
# Each failed test also becomes a `::error title=Failed test::<package>
# <test>` annotation. The CI Health tracker (scripts/ci-health.py) reads
# those annotations to name the tests a failed run on main broke. A parent
# test whose subtest failed is left out: the subtest is the one named.
#
# A package can fail although none of its tests did: it ran into the time
# limit, a race or a leaked goroutine was found after the last test, its
# TestMain exited, or it does not compile. The package is then named in the
# same way, with the tests that never finished and the last lines it wrote.
#
# Usage: scripts/print-go-test-failures.sh <results.json> [<results.json> ...]

set -euo pipefail
[ "$#" -gt 0 ] || { echo "usage: print-go-test-failures.sh <results.json> [...]" >&2; exit 2; }

python3 - "$@" <<'PY'
import json, os, sys
from collections import defaultdict, deque

for path in sys.argv[1:]:
    if not os.path.isfile(path) or os.path.getsize(path) == 0:
        print(f"(no results file at {path}, or it is empty)")
        continue
    fails = []
    outputs = defaultdict(list)
    build_errors = []
    failed_packages = []
    unfinished = defaultdict(dict)  # package -> its tests that have not ended
    last_lines = defaultdict(lambda: deque(maxlen=80))
    compiler = defaultdict(list)  # import path -> what the compiler said
    for line in open(path, errors="replace"):
        line = line.strip()
        if not line:
            continue
        try:
            e = json.loads(line)
        except json.JSONDecodeError:
            # Non-JSON line (e.g. a compiler/build error printed before json).
            build_errors.append(line)
            continue
        action = e.get("Action")
        if action == "output":
            outputs[(e.get("Package"), e.get("Test"))].append(e.get("Output", ""))
            last_lines[e.get("Package")].append(e.get("Output", ""))
        elif action == "build-output":
            compiler[e.get("ImportPath")].append(e.get("Output", ""))
        elif action == "run":
            unfinished[e.get("Package")][e.get("Test")] = True
        elif action in ("pass", "skip", "fail") and e.get("Test"):
            unfinished[e.get("Package")].pop(e.get("Test"), None)
            if action == "fail":
                fails.append((e.get("Package"), e.get("Test")))
        elif action == "fail":
            failed_packages.append(e.get("Package"))
            last_lines[e.get("Package")].extendleft(reversed(compiler[e.get("FailedBuild")]))

    if build_errors:
        print(f"=== {path}: non-JSON / build output ===")
        print("\n".join(build_errors[-50:]))

    names = {(p, t) for p, t in fails}
    leaves = [(p, t) for p, t in dict.fromkeys(fails)
              if not any(q == p and u.startswith(t + "/") for q, u in names)]
    for pkg, test in leaves:
        print(f"\n=== FAIL {pkg} :: {test} ===")
        body = "".join(outputs.get((pkg, test), []))
        print(body[-4000:] if body else "(no captured output)")
    for pkg, test in leaves:
        print(f"::error title=Failed test::{pkg} {test}")

    with_failed_test = {p for p, _ in fails}
    alone = [p for p in dict.fromkeys(failed_packages) if p not in with_failed_test]
    for pkg in alone:
        print(f"\n=== FAIL {pkg} (no test of it failed) ===")
        if unfinished[pkg]:
            print("Never finished: " + ", ".join(unfinished[pkg]))
        print("".join(last_lines[pkg])[-8000:] or "(no captured output)")
        print(f"::error title=Failed test::{pkg} (no test of it failed)")

    if not fails and not build_errors and not alone:
        # The command failed and its results name neither a test nor a package.
        print(f"No per-test failures parsed in {path}; tail of raw results:")
        with open(path, errors="replace") as fh:
            print("".join(fh.readlines()[-60:]))
PY
