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
# Usage: scripts/print-go-test-failures.sh <results.json> [<results.json> ...]

set -euo pipefail
[ "$#" -gt 0 ] || { echo "usage: print-go-test-failures.sh <results.json> [...]" >&2; exit 2; }

python3 - "$@" <<'PY'
import json, os, sys
from collections import defaultdict

for path in sys.argv[1:]:
    if not os.path.isfile(path) or os.path.getsize(path) == 0:
        print(f"(no results file at {path}, or it is empty)")
        continue
    fails = []
    outputs = defaultdict(list)
    build_errors = []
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
        elif action == "fail" and e.get("Test"):
            fails.append((e.get("Package"), e.get("Test")))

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

    if not fails and not build_errors:
        # Failure with no per-test fail event (e.g. package-level failure / panic).
        print(f"No per-test failures parsed in {path}; tail of raw results:")
        with open(path, errors="replace") as fh:
            print("".join(fh.readlines()[-60:]))
PY
