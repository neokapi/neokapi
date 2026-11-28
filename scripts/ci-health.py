#!/usr/bin/env python3
"""Track failed runs on main, workflow by workflow, and record flaky tests.

    scripts/ci-health.py          handle one workflow_run event (env below)
    scripts/ci-health.py --self-test

The CI Health (main) workflow runs this when a watched workflow finishes on
main. It reads the event from the environment: WF (workflow name), WF_ID,
CONCLUSION, RUN_ID, RUN_ATTEMPT, RUN_URL, RUN_CREATED and SHA, with GH_TOKEN
and REPO.

A failure is recorded in the one open tracking issue (label ci-health) as a
marker with the workflow, the run and the tests that failed. The tests come
from the failed jobs' "Failed test" annotations, which
scripts/print-go-test-failures.sh writes in every Go test lane.

A success clears only the recorded failures of the same workflow from an
earlier run, or from an earlier attempt of the same run: another workflow
passing says nothing about the one that failed, and a run still in progress
has not passed. The issue closes when no recorded failure is outstanding.

A failure that the next completed run of the same workflow clears is a
flaky test, by this tracker's definition (a fix merged between the two runs
looks the same). Before the failure is cleared, each failed test gets one
open issue of its own (label flaky, titled with the test), with one comment
per occurrence, so a second occurrence shows as a second comment.

Test names come from test code, and a subtest name is often built from
table input, so a name can hold an `@user`, an issue number or a URL. In a
body each name is an inline code span (code()), which renders none of them;
a title cannot hold one, so safe_title() drops an `@` or `#` that a word or
number follows. Only failure records go in: the failure output stays in the
job log. The tracker reads and writes only issues and comments the
workflow's bot wrote (BOT_LOGINS), so a person's issue that reuses a label
and a title, or a comment that copies a marker, changes nothing.
"""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys

LABEL = "ci-health"
FLAKY = "flaky"
TITLE = "main CI is red"
# The workflow token's author: "app/github-actions" on an issue,
# "github-actions" on a comment.
BOT_LOGINS = {"app/github-actions", "github-actions", "github-actions[bot]"}
MARK = re.compile(r"<!-- ci-health (\{.*?\}) -->")
CLEARED = re.compile(r"<!-- ci-health-cleared (\{.*?\}) -->")


def gh(*args: str) -> str:
    return subprocess.run(["gh", *args], check=True, capture_output=True, text=True).stdout


def gh_json(*args: str):
    out = gh(*args)
    return json.loads(out) if out.strip() else None


# ── Pure logic ───────────────────────────────────────────────────────────────

def code(text: str) -> str:
    """text as an inline code span that nothing in it can end: fenced with
    one backtick more than its longest run, padded when it starts or ends
    with one."""
    longest = max((len(r) for r in re.findall(r"`+", text)), default=0)
    fence = "`" * (longest + 1)
    pad = " " if text.startswith("`") or text.endswith("`") else ""
    return f"{fence}{pad}{text}{pad}{fence}"


def safe_title(title: str) -> str:
    """title with every `@` or `#` that a word or number follows dropped, so
    it mentions nobody and links no issue."""
    return re.sub(r"[@#](?=\w)", "", title)


def by_bot(item: dict) -> bool:
    return (item.get("author") or {}).get("login") in BOT_LOGINS


def marker(failure: dict) -> str:
    return f"<!-- ci-health {json.dumps(failure, sort_keys=True)} -->"


def cleared_marker(run: int, attempt: int) -> str:
    return f"<!-- ci-health-cleared {json.dumps({'run': run, 'attempt': attempt}, sort_keys=True)} -->"


def outstanding(texts: list[str]) -> list[dict]:
    """The recorded failures no later marker clears."""
    failures, cleared = [], set()
    for t in texts:
        failures += [json.loads(m) for m in MARK.findall(t)]
        cleared |= {(c["run"], c["attempt"]) for c in map(json.loads, CLEARED.findall(t))}
    return [f for f in failures if (f["run"], f["attempt"]) not in cleared]


def clears(failure: dict, wf: str, run: int, attempt: int, created: str) -> bool:
    """Whether a success of wf (run, attempt, created) clears the failure: the
    same workflow, on a later run or a later attempt of the same run."""
    if failure["workflow"] != wf:
        return False
    if failure["run"] == run:
        return attempt > failure["attempt"]
    return created > failure["created"]


def is_next(failure: dict, run: int, attempt: int, completed_runs: list[dict]) -> bool:
    """Whether (run, attempt) is the first completed run of the workflow after
    the failure. completed_runs: that workflow's runs on main that finished
    with success or failure, each {id, created}."""
    if failure["run"] == run:
        return True  # a rerun of the failed run
    later = sorted((r for r in completed_runs if r["created"] > failure["created"]), key=lambda r: r["created"])
    return bool(later) and later[0]["id"] == run


def failed_tests(annotations: list[dict]) -> list[str]:
    out = []
    for a in annotations:
        if a.get("title") == "Failed test" and a.get("message"):
            name = a["message"].strip()
            if name not in out:
                out.append(name)
    return out


def flaky_title(test: str) -> str:
    return safe_title(f"Flaky test: {test}")


# ── GitHub ───────────────────────────────────────────────────────────────────

def tracking_issue(repo: str):
    issues = gh_json("issue", "list", "--repo", repo, "--state", "open", "--label", LABEL,
                     "--limit", "20", "--json", "number,author") or []
    mine = [i["number"] for i in issues if by_bot(i)]
    return min(mine) if mine else None


def issue_texts(repo: str, number: int) -> list[str]:
    """The tracking issue's body and the bot's comments: the only places a
    marker counts."""
    data = gh_json("issue", "view", str(number), "--repo", repo, "--json", "body,comments")
    return [data.get("body") or ""] + [c.get("body") or "" for c in data.get("comments") or [] if by_bot(c)]


def run_failures(repo: str, run: int, attempt: int) -> tuple[list[str], list[str]]:
    """The failed tests the run's failed jobs annotated, and those jobs' names."""
    jobs = gh_json("api", f"repos/{repo}/actions/runs/{run}/attempts/{attempt}/jobs?per_page=100")["jobs"]
    failed = [j for j in jobs if j.get("conclusion") in ("failure", "timed_out")]
    tests: list[str] = []
    for j in failed:
        ann = gh_json("api", "--paginate", "--slurp", f"repos/{repo}/check-runs/{j['id']}/annotations?per_page=100") or []
        for name in failed_tests([a for page in ann for a in page]):
            if name not in tests:
                tests.append(name)
    return tests, [j["name"] for j in failed]


def completed_runs(repo: str, wf_id: str) -> list[dict]:
    runs = gh_json("api", f"repos/{repo}/actions/workflows/{wf_id}/runs?branch=main&status=completed&per_page=50")
    return [{"id": r["id"], "created": r["created_at"]} for r in runs["workflow_runs"]
            if r.get("conclusion") in ("success", "failure", "timed_out")]


def record_flaky(repo: str, test: str, failure: dict, run_url: str, sha: str) -> None:
    gh("label", "create", FLAKY, "--repo", repo, "--color", "fbca04",
       "--description", "a test that failed on main and passed on the next run", "--force")
    title = flaky_title(test)
    found = gh_json("issue", "list", "--repo", repo, "--state", "open", "--label", FLAKY, "--search",
                    f'"{title}" in:title', "--limit", "20", "--json", "number,title,author") or []
    numbers = sorted(i["number"] for i in found if i["title"] == title and by_bot(i))
    occurrence = (f"Failed on main in {failure['workflow']} at `{failure['sha'][:9]}`: {failure['url']}\n\n"
                  f"The next run passed at `{sha[:9]}`: {run_url}")
    if numbers:
        gh("issue", "comment", str(numbers[0]), "--repo", repo, "--body", occurrence)
    else:
        gh("issue", "create", "--repo", repo, "--label", FLAKY, "--title", title, "--body",
           f"{code(test)} failed on main, and the next run of the same workflow passed. Each occurrence is a "
           f"comment on this issue.\n\n{occurrence}")


def main() -> int:
    env = os.environ
    repo, wf, conclusion = env["REPO"], env["WF"], env["CONCLUSION"]
    run, attempt = int(env["RUN_ID"]), int(env.get("RUN_ATTEMPT") or 1)
    url, sha, created = env["RUN_URL"], env["SHA"], env["RUN_CREATED"]
    number = tracking_issue(repo)

    if conclusion in ("failure", "timed_out"):
        tests, jobs = run_failures(repo, run, attempt)
        failure = {"workflow": wf, "run": run, "attempt": attempt, "sha": sha, "created": created,
                   "url": url, "tests": tests}
        named = ("Failed tests:\n" + "".join(f"- {code(t)}\n" for t in tests)) if tests else (
            "No failed Go test was named. Failed jobs: " + ", ".join(code(j) for j in jobs) + ".")
        body = (f'"{wf}" finished with "{conclusion}" on main at `{sha[:9]}`.\n\nRun: {url}\n\n{named}\n'
                f"This stays open until {wf} passes on main again.\n\n{marker(failure)}")
        gh("label", "create", LABEL, "--repo", repo, "--color", "b60205",
           "--description", "a watched workflow failed on main", "--force")
        if number:
            gh("issue", "comment", str(number), "--repo", repo, "--body", body)
        else:
            gh("issue", "create", "--repo", repo, "--label", LABEL, "--title", TITLE, "--body", body)
        return 0

    if conclusion != "success" or not number:
        return 0  # a cancelled or skipped run says nothing about main
    pending = outstanding(issue_texts(repo, number))
    mine = [f for f in pending if clears(f, wf, run, attempt, created)]
    if not mine:
        return 0
    runs = completed_runs(repo, env["WF_ID"])
    for f in mine:
        flaky = is_next(f, run, attempt, runs) and f["tests"]
        if flaky:
            for t in f["tests"]:
                record_flaky(repo, t, f, url, sha)
        tests = ", ".join(code(t) for t in f["tests"]) or "no named test"
        what = "recorded as flaky (the next run passed)" if flaky else "cleared"
        gh("issue", "comment", str(number), "--repo", repo, "--body",
           f"{wf} passed on main at `{sha[:9]}` ({url}). The failure at `{f['sha'][:9]}` ({tests}) is {what}."
           f"\n\n{cleared_marker(f['run'], f['attempt'])}")
    if len(mine) == len(pending):
        gh("issue", "comment", str(number), "--repo", repo, "--body",
           "Every failure recorded here has passed again on main. Closing.")
        gh("issue", "close", str(number), "--repo", repo)
    return 0


def self_test() -> int:
    failures = []
    f1 = {"workflow": "CI", "run": 10, "attempt": 1, "sha": "a" * 40, "created": "2026-11-28T10:00:00Z",
          "url": "u10", "tests": ["pkg TestA"]}
    f2 = {"workflow": "E2E", "run": 20, "attempt": 1, "sha": "b" * 40, "created": "2026-11-28T11:00:00Z",
          "url": "u20", "tests": []}
    texts = ["body " + marker(f1), "comment " + marker(f2), "later " + cleared_marker(20, 1)]
    if [f["run"] for f in outstanding(texts)] != [10]:
        failures.append(f"a cleared failure is not outstanding: {outstanding(texts)}")
    if clears(f1, "Docs", 11, 1, "2026-11-28T12:00:00Z"):
        failures.append("another workflow passing does not clear a failure")
    if clears(f1, "CI", 9, 1, "2026-11-28T09:00:00Z"):
        failures.append("an earlier run passing does not clear a later failure")
    if not clears(f1, "CI", 11, 1, "2026-11-28T10:30:00Z"):
        failures.append("a later run of the same workflow clears it")
    if not clears(f1, "CI", 10, 2, "2026-11-28T10:00:00Z") or clears(f1, "CI", 10, 1, "2026-11-28T10:00:00Z"):
        failures.append("a later attempt of the same run clears it, the same attempt does not")
    runs = [{"id": 11, "created": "2026-11-28T10:30:00Z"}, {"id": 12, "created": "2026-11-28T10:40:00Z"}]
    if not is_next(f1, 11, 1, runs) or is_next(f1, 12, 1, runs):
        failures.append("only the first completed run after the failure is the next run")
    if not is_next(f1, 10, 2, runs):
        failures.append("a rerun of the failed run is its next run")
    ann = [{"title": "Failed test", "message": "pkg TestA"}, {"title": "Failed test", "message": "pkg TestA"},
           {"title": "Other", "message": "x"}]
    if failed_tests(ann) != ["pkg TestA"]:
        failures.append(f"failed tests from annotations: {failed_tests(ann)}")
    if flaky_title("pkg TestA") != "Flaky test: pkg TestA":
        failures.append("flaky issue title")
    # Names built from table input.
    for name, want in (("pkg TestMail/to_@alice", "Flaky test: pkg TestMail/to_alice"),
                       ("pkg TestRef/#123", "Flaky test: pkg TestRef/123"),
                       ("pkg TestURL/https://example.com/x", "Flaky test: pkg TestURL/https://example.com/x")):
        if flaky_title(name) != want:
            failures.append(f"title for {name!r}: {flaky_title(name)!r}, want {want!r}")
    for name, want in (("pkg TestMail/to_@alice", "`pkg TestMail/to_@alice`"),
                       ("pkg TestURL/https://example.com/x", "`pkg TestURL/https://example.com/x`"),
                       ("pkg Test`tick`", "`` pkg Test`tick` ``"),
                       ("pkg Test```fence", "````pkg Test```fence````")):
        if code(name) != want:
            failures.append(f"code span for {name!r}: {code(name)!r}, want {want!r}")
    if not by_bot({"author": {"login": "app/github-actions"}}) or not by_bot({"author": {"login": "github-actions"}}) \
            or by_bot({"author": {"login": "someone"}}) or by_bot({}):
        failures.append("only the workflow's bot counts as the tracker's author")
    if failures:
        print("ci-health self-test: FAIL")
        for f in failures:
            print("  " + f)
        return 1
    print("ci-health self-test: OK")
    return 0


if __name__ == "__main__":
    sys.exit(self_test() if sys.argv[1:] == ["--self-test"] else main())
