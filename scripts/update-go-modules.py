#!/usr/bin/env python3
"""Raise the Go dependencies of every module in this repository together.

    scripts/update-go-modules.py                 raise, tidy, print the table
    scripts/update-go-modules.py --dry-run       print the table only
    scripts/update-go-modules.py --summary FILE  also write the table to FILE
    scripts/update-go-modules.py --self-test     run the fixtures

The weekly Go updates workflow runs it and opens one pull request with the
result (scripts/auto-pr.sh). Dependabot does this for the other ecosystems. It
cannot for this repository's Go modules: they require each other at v0.0.0 by a
relative `replace`, which Dependabot takes out before it calls `go get`, and
the module proxy has no such version.

What it does:

1. For each module path a go.mod requires directly, it asks the Go module proxy
   for the newest release of the same major version that is at least
   --min-age-days old. The age is the cooldown .github/dependabot.yml sets for
   the other ecosystems. A pre-release is taken only where one is required now,
   and a release that needs a newer Go than go.work names is passed over and
   listed: a newer minimum is a decision of its own.
2. It writes that version into every go.mod that requires the path, directly or
   not, because go.work builds all modules with the highest one.
3. It tidies each module that resolves without go.work. A raised dependency can
   raise others, so it repeats until every direct requirement is the version the
   workspace selects (scripts/check-workspace-versions.sh checks the same).

HELD lists the dependencies that move with something outside go.mod.
"""

import argparse
import datetime
import functools
import json
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
OWN = "github.com/neokapi/neokapi"

HELD = {
    "github.com/yalue/onnxruntime_go": "names the onnxruntime API it was built for: moves with scripts/fetch-onnxruntime.sh",
    "github.com/daulet/tokenizers": "moves with TOKENIZERS_VERSION, the static library the release workflows download",
}

PSEUDO = re.compile(r"(?:^v\d+\.0\.0-|\.0\.|-0\.)\d{14}-[0-9a-f]{12}$")


def go(args, cwd=ROOT, workspace=False):
    """Run go and return its output. Without the workspace unless asked."""
    env = dict(os.environ)
    if not workspace:
        env["GOWORK"] = "off"
    done = subprocess.run([os.environ.get("GO", "go"), *args], cwd=cwd, env=env, capture_output=True, text=True)
    if done.returncode != 0:
        raise RuntimeError(f"go {' '.join(args)} in {cwd}:\n{done.stderr.strip()}")
    return done.stdout


def order(version):
    """A sort key for a Go module version, by the rules of semantic versioning."""
    core, _, pre = version.removeprefix("v").split("+")[0].partition("-")
    numbers = tuple(int(n) for n in core.split("."))
    if not pre:
        return (numbers, 1, ())
    return (numbers, 0, tuple((0, int(p), "") if p.isdigit() else (1, 0, p) for p in pre.split(".")))


def prerelease(version):
    return order(version)[1] == 0


def go_version(text):
    """A sort key for a Go version: "1.27", "1.27.3" or "1.28rc1"."""
    return tuple(int(n) for n in re.match(r"(\d+)\.(\d+)(?:\.(\d+))?", text).groups("0"))


def choose(current, versions, latest, released, before, needs=lambda v: "", workspace_go="1.21"):
    """The version to raise current to, or current, and the newest release passed
    over because it needs a newer Go than the workspace, or "".

    versions are the tagged versions of the module, and latest what the proxy
    answers for @latest, a pseudo-version where the module has no tag. released
    gives the time of a version, and needs the Go version its go.mod names.
    """
    passed_over = ""
    newer = [v for v in {*versions, latest} if v and order(v) > order(current)]
    if not prerelease(current):
        newer = [v for v in newer if not prerelease(v)]
    elif PSEUDO.search(current):
        # A module at a commit goes to the newest commit or to a release.
        newer = [v for v in newer if v == latest or not prerelease(v)]
    for version in sorted(newer, key=order, reverse=True):
        if released(version) > before:
            continue
        if needs(version) and go_version(needs(version)) > go_version(workspace_go):
            passed_over = passed_over or version
            continue
        return version, passed_over
    return current, passed_over


def modules():
    listed = subprocess.run(["git", "ls-files", "*go.mod"], cwd=ROOT, check=True, capture_output=True, text=True)
    return [str(Path(f).parent) for f in listed.stdout.split()]


def requires(module):
    """The dependencies in a module's go.mod: path to (version, direct)."""
    mod = json.loads(go(["mod", "edit", "-json"], ROOT / module))
    return {r["Path"]: (r["Version"], not r.get("Indirect")) for r in mod.get("Require") or [] if not own(r["Path"])}


def own(path):
    return path == OWN or path.startswith(OWN + "/")


def resolves_alone(module):
    """Whether a module builds without go.work. Some tools under scripts/ require
    this repository's modules and leave out the `replace` for them."""
    mod = json.loads(go(["mod", "edit", "-json"], ROOT / module))
    replaced = {r["Old"]["Path"] for r in mod.get("Replace") or []}
    return all(r["Path"] in replaced for r in mod.get("Require") or [] if own(r["Path"]))


def newest(path, current, before, workspace_go):
    """Ask the module proxy which version of path to require (choose)."""
    @functools.cache
    def info(version, *flags):
        return json.loads(go(["list", "-m", "-mod=mod", *flags, "-json", f"{path}@{version}"]))

    def released(version):
        stamp = info(version).get("Time", "")
        if not stamp:
            return datetime.datetime.max.replace(tzinfo=datetime.timezone.utc)
        return datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00"))

    latest = info("latest", "-versions")
    needs = lambda v: info(v).get("GoVersion", "")
    version, passed_over = choose(current, latest.get("Versions") or [], latest["Version"], released, before, needs, workspace_go)
    return version, f"`{path}` {passed_over} needs Go {needs(passed_over)}; go.work names {workspace_go}" if passed_over else ""


def write(module, versions):
    """Raise the requirements of one module to versions, and say whether any moved."""
    held = requires(module)
    raised = [f"-require={p}@{v}" for p, v in versions.items() if p in held and order(v) > order(held[p][0])]
    if raised:
        go(["mod", "edit", *raised], ROOT / module)
    return bool(raised)


def selected():
    """The version of each dependency the workspace builds with."""
    out = go(["list", "-m", "-f", "{{if and (not .Main) (not .Replace) .Version}}{{.Path}} {{.Version}}{{end}}", "all"], workspace=True)
    return dict(line.split() for line in out.splitlines() if line)


def settle(dirs, versions):
    """Write versions into every module and tidy them, until no direct
    requirement is below what the workspace builds with."""
    alone = [m for m in dirs if resolves_alone(m)]
    for _ in range(6):
        for module in dirs:
            write(module, versions)
        for module in alone:
            go(["mod", "tidy"], ROOT / module)
        built = selected()
        direct = {p for m in dirs for p, (_, d) in requires(m).items() if d}
        versions = {p: built[p] for p in direct if p in built}
        if not any(order(v) > order(requires(m).get(p, (v, True))[0]) for m in dirs for p, v in versions.items()):
            return
    raise RuntimeError("the modules do not settle on one version of each dependency after six rounds")


def direct_versions(dirs):
    """The highest version of each directly required dependency."""
    out = {}
    for module in dirs:
        for path, (version, direct) in requires(module).items():
            if direct and (path not in out or order(version) > order(out[path])):
                out[path] = version
    return out


def table(before, after, passed_over):
    rows = [(p, before[p], after[p]) for p in sorted(before) if p in after and after[p] != before[p]]
    lines = ["| Dependency | From | To |", "| --- | --- | --- |"]
    lines += [f"| `{p}` | {was} | {now} |" for p, was, now in rows]
    if not rows:
        lines = ["No Go dependency was raised."]
    if passed_over:
        lines += ["", "Passed over:", "", *(f"- {line}" for line in passed_over)]
    return "\n".join(lines) + "\n"


def self_test():
    day = datetime.timedelta(days=1)
    now = datetime.datetime(2026, 12, 25, tzinfo=datetime.timezone.utc)
    age = {"v1.1.0": 40, "v1.2.0": 10, "v1.3.0": 1, "v1.4.0-rc.1": 9, "v1.3.0-rc.1": 20, "v1.3.0-rc.2": 5,
           "v0.0.0-20261121162556-79d6ad37b976": 34, "v0.0.0-20261220010203-aaaaaaaaaaaa": 5, "v0.1.0": 4}
    pseudo = "v0.0.0-20261121162556-79d6ad37b976"
    cases = [
        ("the newest release past the cooldown", "v1.1.0", ["v1.1.0", "v1.2.0", "v1.3.0"], "v1.3.0", "v1.2.0"),
        ("a pre-release is not taken", "v1.2.0", ["v1.2.0", "v1.4.0-rc.1"], "v1.2.0", "v1.2.0"),
        ("a required pre-release moves to a newer one", "v1.3.0-rc.1", ["v1.3.0-rc.1", "v1.3.0-rc.2"], "v1.3.0-rc.2", "v1.3.0-rc.2"),
        ("a commit moves to a newer commit", pseudo, [], "v0.0.0-20261220010203-aaaaaaaaaaaa", "v0.0.0-20261220010203-aaaaaaaaaaaa"),
        ("a commit moves to a release", pseudo, ["v0.1.0"], "v0.1.0", "v0.1.0"),
        ("nothing goes down", "v1.3.0", ["v1.1.0", "v1.2.0"], "v1.2.0", "v1.3.0"),
    ]
    failed = 0
    for name, current, versions, latest, want in cases:
        got, _ = choose(current, versions, latest, lambda v: now - age[v] * day, now - 3 * day)
        failed += got != want
        print(f"{'ok  ' if got == want else 'FAIL'} {name}: {got}")
    got = choose("v1.1.0", ["v1.1.0", "v1.2.0", "v1.3.0"], "v1.3.0", lambda v: now - 9 * day, now,
                 {"v1.2.0": "1.27", "v1.3.0": "1.27.3"}.get, "1.27.1")
    failed += got != ("v1.2.0", "v1.3.0")
    print(f"{'ok  ' if got == ('v1.2.0', 'v1.3.0') else 'FAIL'} a release that needs a newer Go is passed over: {got}")
    ascending = ["v1.0.0-alpha", "v1.0.0-alpha.1", "v1.0.0-rc.2", "v1.0.0-rc.11", "v1.0.0", "v1.2.0", "v1.10.0"]
    sorts = sorted(reversed(ascending), key=order) == ascending
    failed += not sorts
    print(f"{'ok  ' if sorts else 'FAIL'} versions sort by number")
    return 1 if failed else 0


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--min-age-days", type=int, default=3)
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--summary", type=Path)
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    if args.self_test:
        return self_test()

    dirs = modules()
    was = direct_versions(dirs)
    before = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(days=args.min_age_days)
    workspace_go = json.loads(go(["work", "edit", "-json"], workspace=True))["Go"]
    wanted, passed_over = {}, []
    for path, version in sorted(was.items()):
        if path in HELD:
            print(f"held: {path} {version} ({HELD[path]})", file=sys.stderr)
            continue
        wanted[path], note = newest(path, version, before, workspace_go)
        passed_over += [note] if note else []
    if args.dry_run:
        result = table(was, wanted, passed_over)
    else:
        settle(dirs, wanted)
        result = table(was, direct_versions(dirs), passed_over)
    print(result, end="")
    if args.summary:
        args.summary.write_text(result)
    return 0


if __name__ == "__main__":
    sys.exit(main())
