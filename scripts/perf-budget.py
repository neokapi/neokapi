#!/usr/bin/env python3
"""Time kapi commands against the latency budgets in scripts/perf-budgets.json.

Each command runs with its output on a pseudo-terminal, as a person sees it, so
the time to first output counts a progress line the way a terminal shows it.
A warm measurement is the median of three runs after a priming run; a cold one
removes the checkout's state (the parse cache, the project store and the other
rebuildable state under $KAPI_DATA_DIR/checkouts) first.

The caller provides the environment: the Makefile's perf-budget target runs this
under $(KAPI_ISO_ENV) with the repository's context imported, so no run reads
or writes a developer's own data.

Usage: perf-budget.py --kapi bin/kapi --project kapi.yaml [--enforce] [--only NAME]
         [--json out.json]

A command with an "output" budget also has its default text output measured:
the lines and bytes it writes to standard output, run once with the output on
a pipe. Default text output is a summary for a person, so its length is held
to a budget the way its latency is.

Without --enforce the report lists every measurement and marks the ones over
budget, and the exit status is 0. With --enforce a measurement over budget
exits 1.
"""

import argparse
import json
import os
import pty
import select
import shutil
import statistics
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
TIMEOUT_S = 900


def run_once(argv, cwd):
    """Run argv on a pseudo-terminal; return (first_ms, total_ms, rc, text)."""
    master, slave = pty.openpty()
    start = time.monotonic()
    proc = subprocess.Popen(argv, cwd=cwd, stdin=subprocess.DEVNULL, stdout=slave, stderr=slave)
    os.close(slave)
    first = None
    out = bytearray()
    while True:
        if time.monotonic() - start > TIMEOUT_S:
            proc.kill()
            proc.wait()
            os.close(master)
            return first, None, None, out.decode("utf-8", "replace")
        ready, _, _ = select.select([master], [], [], 0.05)
        if ready:
            try:
                chunk = os.read(master, 65536)
            except OSError:
                chunk = b""
            if not chunk:
                break
            out += chunk
            if first is None and visible(out):
                first = (time.monotonic() - start) * 1000
        elif proc.poll() is not None:
            # Drain what is left, then stop.
            try:
                while True:
                    ready, _, _ = select.select([master], [], [], 0)
                    if not ready:
                        break
                    chunk = os.read(master, 65536)
                    if not chunk:
                        break
                    out += chunk
            except OSError:
                pass
            break
    rc = proc.wait()
    total = (time.monotonic() - start) * 1000
    os.close(master)
    if first is None and out.strip():
        first = total
    return first, total, rc, out.decode("utf-8", "replace")


def visible(buf):
    """Whether buf holds output a person would read: any non-blank line other
    than the warning about a plugin installed twice."""
    for line in bytes(buf).split(b"\n"):
        if line.strip() and b"declared in both" not in line:
            return True
    return False


def measure_output(argv, cwd):
    """Run argv with standard output on a pipe; return (lines, bytes)."""
    proc = subprocess.run(argv, cwd=cwd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, timeout=TIMEOUT_S, check=False)
    return proc.stdout.count(b"\n"), len(proc.stdout)


def clear_checkout_state():
    data = os.environ.get("KAPI_DATA_DIR")
    if not data:
        sys.exit("perf-budget: KAPI_DATA_DIR is unset; refusing to clear state outside an isolated data root")
    shutil.rmtree(os.path.join(data, "checkouts"), ignore_errors=True)


def fmt(ms):
    if ms is None:
        return "  timeout"
    if ms >= 10000:
        return f"{ms / 1000:8.0f}s"
    return f"{ms:7.0f}ms"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--kapi", required=True)
    ap.add_argument("--project", required=True)
    ap.add_argument("--budgets", default=os.path.join(HERE, "perf-budgets.json"))
    ap.add_argument("--enforce", action="store_true")
    ap.add_argument("--only", action="append", default=[])
    ap.add_argument("--json")
    ap.add_argument("--no-cold", action="store_true", help="skip the cold measurements")
    args = ap.parse_args()

    kapi = os.path.abspath(args.kapi)
    project = os.path.abspath(args.project)
    cwd = os.path.dirname(project)
    with open(args.budgets, encoding="utf-8") as f:
        spec = json.load(f)

    results, over, outputs = [], [], []
    print(f"{'command':<20} {'mode':<5} {'first':>9} {'budget':>9} {'total':>9} {'budget':>9}")
    for cmd in spec["commands"]:
        if args.only and cmd["name"] not in args.only:
            continue
        argv = [kapi, *cmd["args"]] + (["-p", project] if cmd.get("project", True) else [])
        for mode in ("cold", "warm"):
            budget = cmd.get(mode)
            if budget is None or (mode == "cold" and args.no_cold):
                continue
            if mode == "cold":
                clear_checkout_state()
                first, total, rc, text = run_once(argv, cwd)
            else:
                run_once(argv, cwd)
                runs = [run_once(argv, cwd) for _ in range(3)]
                rc, text = runs[-1][2], runs[-1][3]
                firsts = [r[0] for r in runs if r[0] is not None]
                totals = [r[1] for r in runs]
                first = statistics.median(firsts) if firsts else None
                total = None if None in totals else statistics.median(totals)
            row = {"name": cmd["name"], "mode": mode, "first_ms": first, "total_ms": total, "rc": rc,
                   "first_budget_ms": budget.get("first_ms"), "total_budget_ms": budget.get("total_ms")}
            results.append(row)
            marks = []
            for key in ("first", "total"):
                limit = budget.get(f"{key}_ms")
                value = row[f"{key}_ms"]
                if limit is not None and (value is None or value > limit):
                    marks.append(key)
            if marks:
                over.append((cmd["name"], mode, marks))
            fb = fmt(budget["first_ms"]) if budget.get("first_ms") is not None else "        -"
            tb = fmt(budget["total_ms"]) if budget.get("total_ms") is not None else "        -"
            flag = "  OVER " + ",".join(marks) if marks else ""
            print(f"{cmd['name']:<20} {mode:<5} {fmt(first)} {fb} {fmt(total)} {tb}{flag}", flush=True)
            if rc not in (0, 3, None):
                print(f"  exit status {rc}; last output:\n" + "\n".join(text.strip().splitlines()[-5:]), flush=True)
        if cmd.get("output"):
            outputs.append((cmd, argv))

    if outputs:
        print(f"\n{'text output':<20} {'lines':>9} {'budget':>9} {'bytes':>9} {'budget':>9}")
    for cmd, argv in outputs:
        budget = cmd["output"]
        lines, size = measure_output(argv, cwd)
        row = {"name": cmd["name"], "mode": "output", "lines": lines, "bytes": size,
               "lines_budget": budget.get("lines"), "bytes_budget": budget.get("bytes")}
        results.append(row)
        marks = [key for key in ("lines", "bytes")
                 if budget.get(key) is not None and row[key] > budget[key]]
        if marks:
            over.append((cmd["name"], "output", marks))
        lb = f"{budget['lines']:>9}" if budget.get("lines") is not None else "        -"
        bb = f"{budget['bytes']:>9}" if budget.get("bytes") is not None else "        -"
        flag = "  OVER " + ",".join(marks) if marks else ""
        print(f"{cmd['name']:<20} {lines:>9} {lb} {size:>9} {bb}{flag}", flush=True)

    if args.json:
        with open(args.json, "w", encoding="utf-8") as f:
            json.dump({"results": results}, f, indent=2)
    if over:
        print(f"\n{len(over)} measurement(s) over budget.")
        if args.enforce:
            sys.exit(1)


if __name__ == "__main__":
    main()
