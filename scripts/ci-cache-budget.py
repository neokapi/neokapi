#!/usr/bin/env python3
"""Keep the repository's Actions caches inside their budget.

    scripts/ci-cache-budget.py prune     delete superseded caches on main
    scripts/ci-cache-budget.py check     fail when the total passes the budget
    scripts/ci-cache-budget.py report    print the cache families and sizes
    scripts/ci-cache-budget.py --self-test

GitHub keeps 10 GiB of caches per repository and evicts by age past that, so
an eviction can take the cache every pull request restores. Most of the space
went to copies nothing reads: a cache keyed `<family>-<commit sha>` is saved
anew by every merge to main, and a restore by prefix only ever picks the
newest one.

prune deletes the caches nobody will read:

  * on refs/heads/main, every cache of a family keyed by a commit sha or a
    content hash (40 or 64 hex digits) except the newest;
  * every cache on any other ref. Only main saves caches
    (scripts/check-ci-caches.py), so one elsewhere is a leftover;
  * every buildkit layer blob (`buildkit-blob-*`, written by an image build
    with `cache-to: type=gha`) that no build has read for STALE_DAYS (3) days, and
    every buildkit index (`index-<scope>#<n>`) unread as long that is not the
    newest of its scope. Buildkit reads only the newest index of a scope. A
    blob an index still lists is a plain cache miss once deleted: the build
    rebuilds the layer and writes the blob again (checked on main,
    2026-11-28, with the keycloak image). The REST listing cannot show which
    blobs an index lists, so an index is judged by its own reads;
  * the buildkit layer blobs past BUILDKIT_BUDGET_BYTES (1.5 GiB), least
    recently read first. Every image build on main writes the layers it
    changed, and a day of merges wrote more than the blobs the next builds
    read, so the read age alone leaves the family unbounded;
  * every setup-kapi binary or plugin cache (`kapi-<version>-<os>-<arch>`,
    `kapi-plugins-v2-<hash>-<os>-<arch>`) that no run has read for
    STALE_DAYS days. Workflows pin different kapi versions and plugin sets,
    so several of each are read at once and none supersedes another; one
    nothing pins any more stops being read;
  * every setup-kapi parse cache (`kapi-parse-<os>-<version>_<ref>-<job>-
    <run id>-<attempt>`) but the newest of its ref and job. A run restores the
    newest by prefix.

The listing is read until two reads in a row agree: the same total_count and
the same caches (id, key and size). A save or a delete that lands while the
pages are read changes total_count between pages, so a single read is often
inconsistent while CI runs. After LISTING_READS reads without two that agree,
the listing is unreadable. A listing prune cannot read deletes nothing: one
that never settles, or a cache without an id, a key, a ref or a time prune
can parse. It needs a token with `actions: write` and
runs from main.

check applies two rules and fails when either breaks.

  * Steady state. After what prune removes, the total must stay within
    BUDGET_BYTES (9 GiB). These are the caches that stay between saves.
  * One save in flight. The steady total plus the newest copy of the largest
    family must stay within LIMIT_BYTES (GitHub's 10 GiB). A save adds a new
    copy before prune deletes the old one, and GitHub evicts the least
    recently used caches on the real total in that window. A steady state that passes the first rule can still leave no
    room for one save, and this rule catches that. It allows for one save
    in flight only. A push on main saves several families (the race, pr and
    lint warm jobs run side by side), and their new copies can overlap
    before each job prunes. Two large families in flight together can pass
    10 GiB while this rule holds.

The scheduled cache-budget workflow runs check, and a failure there opens an
issue through scheduled-failure-issue.yml.

The listing comes from `gh api repos/{repo}/actions/caches`; GH_REPO names the
repository.
"""

from __future__ import annotations

import collections
import datetime
import json
import os
import re
import subprocess
import sys

BUDGET_BYTES = 9 * 1024**3
LIMIT_BYTES = 10 * 1024**3
MAIN = "refs/heads/main"
SHA_SUFFIX = re.compile(r"^(?P<family>.+)-(?:[0-9a-f]{40}|[0-9a-f]{64})$")
STALE_DAYS = 3
BUILDKIT_BUDGET_BYTES = 3 * 1024**3 // 2
BUILDKIT_BLOB = "buildkit-blob-"
BUILDKIT_INDEX = re.compile(r"^index-(?P<scope>.+)#(?P<n>[0-9]+)$")
# setup-kapi's caches (neokapi/setup-kapi action.yml).
SETUP_KAPI = re.compile(r"^kapi-(?:plugins-v2-[0-9a-f]{64}|[0-9][0-9A-Za-z.+]*(?:-[0-9A-Za-z.+]+)*?)-(?:Linux|macOS|Windows)-(?:X64|X86|ARM64|ARM)$")
KAPI_PARSE = re.compile(r"^kapi-parse-(?P<family>.+)-(?P<run>[0-9]+)-(?P<attempt>[0-9]+)$")
# Reads of the listing before it counts as unreadable (see stable_listing).
LISTING_READS = 6


class Unreadable(Exception):
    """A cache listing prune cannot judge."""


def when(stamp: str) -> datetime.datetime:
    return datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00"))


def readable(caches: list[dict]) -> None:
    """Raise Unreadable unless every cache has what prune judges it by."""
    for c in caches:
        try:
            if not (c["id"] and c["key"] and c["ref"]) or int(c["size_in_bytes"]) < 0:
                raise ValueError("empty field")
            when(c["created_at"])
            when(c["last_accessed_at"])
        except (KeyError, TypeError, ValueError) as err:
            raise Unreadable(f"cache {c.get('key') or c.get('id') or c!r}: {err}") from err


def stale_buildkit(caches: list[dict], now: datetime.datetime) -> list[dict]:
    """The buildkit blobs no build has read for STALE_DAYS days, and the
    indexes unread as long that a newer index of their scope replaces."""
    cutoff = now - datetime.timedelta(days=STALE_DAYS)
    newest: dict[str, int] = {}
    for c in caches:
        m = BUILDKIT_INDEX.match(c["key"]) if c["ref"] == MAIN else None
        if m:
            newest[m.group("scope")] = max(newest.get(m.group("scope"), -1), int(m.group("n")))
    out = []
    for c in caches:
        if c["ref"] != MAIN or when(c["last_accessed_at"]) >= cutoff:
            continue
        m = BUILDKIT_INDEX.match(c["key"])
        if c["key"].startswith(BUILDKIT_BLOB) or (m and int(m.group("n")) < newest[m.group("scope")]):
            out.append(c)
    return out


def stale_setup_kapi(caches: list[dict], now: datetime.datetime) -> list[dict]:
    """The setup-kapi binary and plugin caches on main no run has read for
    STALE_DAYS days, and every parse cache but the newest of its ref and job."""
    cutoff = now - datetime.timedelta(days=STALE_DAYS)
    newest: dict[str, tuple] = {}
    for c in caches:
        m = KAPI_PARSE.match(c["key"]) if c["ref"] == MAIN else None
        if m:
            order = (int(m.group("run")), int(m.group("attempt")))
            newest[m.group("family")] = max(newest.get(m.group("family"), order), order)
    out = []
    for c in caches:
        if c["ref"] != MAIN:
            continue
        m = KAPI_PARSE.match(c["key"])
        if m:
            if (int(m.group("run")), int(m.group("attempt"))) < newest[m.group("family")]:
                out.append(c)
        elif SETUP_KAPI.match(c["key"]) and when(c["last_accessed_at"]) < cutoff:
            out.append(c)
    return out


def buildkit_over_budget(caches: list[dict]) -> list[dict]:
    """The buildkit blobs on main past BUILDKIT_BUDGET_BYTES, keeping the
    most recently read: a blob a build read last is the likeliest to be
    read by the next one."""
    blobs = [c for c in caches if c["ref"] == MAIN and c["key"].startswith(BUILDKIT_BLOB)]
    blobs.sort(key=lambda c: (when(c["last_accessed_at"]), when(c["created_at"])), reverse=True)
    kept = 0
    for i, c in enumerate(blobs):
        kept += c["size_in_bytes"]
        if kept > BUILDKIT_BUDGET_BYTES:
            return blobs[i:]
    return []


def fold(family: str) -> str:
    """One family across config hashes: a 64-digit hash inside the key (a
    golangci-lint config, say) changes with the config, and the copy under the
    old hash would otherwise never be superseded."""
    return re.sub(r"-[0-9a-f]{64}(?=-|$)", "-<hash>", family)


def gh(*args: str) -> str:
    return subprocess.run(["gh", *args], check=True, capture_output=True, text=True).stdout


def caches_from_pages(pages: list[dict]) -> list[dict]:
    """The caches on every page of a listing. Raises Unreadable when the
    pages disagree on total_count or hold a different number of caches: a
    page lost while paging would look like caches that are gone."""
    totals = {page.get("total_count") for page in pages}
    caches = [c for page in pages for c in page.get("actions_caches") or []]
    if len(totals) != 1 or not isinstance(next(iter(totals)), int):
        raise Unreadable(f"the listing's pages give total_count {sorted(map(str, totals))}")
    total = next(iter(totals))
    if len(caches) != total:
        raise Unreadable(f"the listing holds {len(caches)} caches, and total_count says {total}")
    return caches


def entries(caches: list[dict]) -> list[tuple]:
    """What two reads of the listing must agree on, besides total_count. The
    read time is left out: every restore changes it."""
    return sorted((c.get("id"), c.get("key"), c.get("size_in_bytes")) for c in caches)


def stable_listing(read, reads: int = LISTING_READS) -> list[dict]:
    """The caches of the first two reads in a row that are each consistent
    and agree with each other. read returns the pages of one listing. Raises
    Unreadable when no two reads in a row agree within reads reads."""
    previous = None
    reason = "no read"
    for _ in range(reads):
        try:
            caches = caches_from_pages(read())
        except Unreadable as err:
            previous, reason = None, str(err)
            continue
        if previous is not None and entries(previous) == entries(caches):
            return caches
        if previous is not None:
            reason = f"two reads in a row disagree ({len(previous)} and {len(caches)} caches)"
        previous = caches
    raise Unreadable(f"no two reads in a row agreed in {reads} reads; the last: {reason}")


def list_caches(repo: str) -> list[dict]:
    return stable_listing(
        lambda: json.loads(gh("api", "--paginate", "--slurp", f"repos/{repo}/actions/caches?per_page=100")))


def superseded(caches: list[dict]) -> list[dict]:
    """Return the caches on main that a newer cache of their family replaces."""
    newest: dict[str, dict] = {}
    for c in caches:
        if c["ref"] != MAIN:
            continue
        m = SHA_SUFFIX.match(c["key"])
        if not m:
            continue
        fam = fold(m.group("family"))
        if fam not in newest or c["created_at"] > newest[fam]["created_at"]:
            newest[fam] = c
    keep = {c["id"] for c in newest.values()}
    out = []
    for c in caches:
        m = SHA_SUFFIX.match(c["key"]) if c["ref"] == MAIN else None
        if m and c["id"] not in keep:
            out.append(c)
    return out


def off_main(caches: list[dict]) -> list[dict]:
    """Return every cache not on main: only main saves, so these are leftovers."""
    return [c for c in caches if c["ref"] != MAIN]


def family_of(key: str) -> str:
    key = re.sub(r"sha256:[0-9a-f]+", "sha256:*", key)
    key = re.sub(r"^kapi-plugins-v2-[0-9a-f]{64}-", "kapi-plugins-v2-<hash>-", key)
    key = re.sub(r"^(kapi-parse-.+)-[0-9]+-[0-9]+$", r"\1-<run>", key)
    key = re.sub(r"-[0-9a-f]{40}$", "-<sha>", key)
    key = re.sub(r"-[0-9a-f]{64}$", "-<hash>", key)
    return key


def report(caches: list[dict]) -> str:
    fams: dict[tuple[str, str], list[int]] = collections.defaultdict(list)
    for c in caches:
        scope = "main" if c["ref"] == MAIN else c["ref"]
        fams[(family_of(c["key"]), scope)].append(c["size_in_bytes"])
    lines = []
    for (fam, scope), sizes in sorted(fams.items(), key=lambda kv: -sum(kv[1])):
        lines.append(f"{sum(sizes) / 1024**2:9.0f} MiB  {len(sizes):3d}  {scope}  {fam}")
    total = sum(c["size_in_bytes"] for c in caches)
    lines.append(f"{total / 1024**3:9.2f} GiB total in {len(caches)} caches "
                 f"(budget {BUDGET_BYTES / 1024**3:.0f} GiB, limit {LIMIT_BYTES / 1024**3:.0f} GiB)")
    return "\n".join(lines)


def doomed_by_prune(caches: list[dict], now: datetime.datetime) -> list[dict]:
    """What prune deletes from a listing; raises Unreadable, and then
    nothing is deleted."""
    readable(caches)
    seen, out = set(), []
    for c in (superseded(caches) + off_main(caches) + stale_buildkit(caches, now) + buildkit_over_budget(caches)
              + stale_setup_kapi(caches, now)):
        if c["id"] not in seen:
            seen.add(c["id"])
            out.append(c)
    return out


def main_prune(repo: str) -> int:
    try:
        caches = list_caches(repo)
        doomed = doomed_by_prune(caches, datetime.datetime.now(datetime.timezone.utc))
    except Unreadable as err:
        # A save that lands while the listing is paged changes total_count, so
        # an unreadable listing is common enough on main that failing the job
        # would be noise. Nothing is deleted; the scheduled check, which fails
        # on an unreadable listing, reports one that stays unreadable.
        print(f"::warning::ci-cache-budget: cannot read the cache listing, so nothing is deleted: {err}")
        return 0
    failed = 0
    for c in doomed:
        try:
            gh("api", "-X", "DELETE", f"repos/{repo}/actions/caches/{c['id']}")
            print(f"deleted {c['key']} ({c['size_in_bytes'] / 1024**2:.0f} MiB)")
        except subprocess.CalledProcessError as err:
            # A cache another run deleted first is gone already.
            if "404" in (err.stderr or ""):
                continue
            print(f"::error::could not delete {c['key']}: {err.stderr.strip()}", file=sys.stderr)
            failed += 1
    print(f"ci-cache-budget: {len(doomed)} superseded, off-main, unread or over-budget buildkit caches")
    return 1 if failed else 0


def over_budget(caches: list[dict]) -> list[str]:
    """The budget line a cache listing breaks; empty when it keeps it."""
    total = sum(c["size_in_bytes"] for c in caches)
    out = []
    if total > BUDGET_BYTES:
        out.append(f"Actions caches hold {total / 1024**3:.2f} GiB, past the {BUDGET_BYTES / 1024**3:.0f} GiB budget; "
                   f"GitHub evicts past {LIMIT_BYTES / 1024**3:.0f} GiB")
    return out


def after_prune(caches: list[dict], now: datetime.datetime | None = None) -> list[dict]:
    """The caches prune leaves: each family's newest copy on main, the
    buildkit caches a build read lately, nothing elsewhere. A new copy saved a
    moment before the next prune is a transient every save makes; check
    judges the state prune converges on."""
    now = now or datetime.datetime.now(datetime.timezone.utc)
    doomed = {c["id"] for c in superseded(caches) + off_main(caches) + stale_buildkit(caches, now)
              + buildkit_over_budget(caches) + stale_setup_kapi(caches, now)}
    return [c for c in caches if c["id"] not in doomed]


def in_flight(steady: list[dict]) -> list[str]:
    """The line broken when one save of the largest family lands before the
    prune: its new copy and the old one both count until prune runs."""
    newest = {}
    for c in steady:
        m = SHA_SUFFIX.match(c["key"])
        if m:
            newest[fold(m.group("family"))] = c
    if not newest:
        return []
    largest = max(newest.values(), key=lambda c: c["size_in_bytes"])
    total = sum(c["size_in_bytes"] for c in steady) + largest["size_in_bytes"]
    if total <= LIMIT_BYTES:
        return []
    return [f"the caches prune keeps plus one more copy of {family_of(largest['key'])} "
            f"({largest['size_in_bytes'] / 1024**3:.2f} GiB) hold {total / 1024**3:.2f} GiB, past GitHub's "
            f"{LIMIT_BYTES / 1024**3:.0f} GiB; a save of that family before the prune would evict"]


def check_problems(caches: list[dict]) -> list[str]:
    """Both rules of check, on a raw listing."""
    steady = after_prune(caches)
    return over_budget(steady) + in_flight(steady)


def main_check(repo: str, lister=list_caches) -> int:
    try:
        caches = lister(repo)
    except Unreadable as err:
        print(f"::error::ci-cache-budget: cannot read the cache listing: {err}")
        return 1
    print(report(caches))
    steady = after_prune(caches)
    print(f"after prune: {sum(c['size_in_bytes'] for c in steady) / 1024**3:.2f} GiB "
          f"({len(caches) - len(steady)} copies prune removes)")
    problems = check_problems(caches)
    for problem in problems:
        print(f"::error::{problem}. Find the family that grew above.")
    return 1 if problems else 0


def self_test() -> int:
    def c(i, key, ref=MAIN, created="2026-11-22T10:00:00Z", size=10, accessed=None):
        return {"id": i, "key": key, "ref": ref, "created_at": created, "size_in_bytes": size,
                "last_accessed_at": accessed or created}

    sha = lambda n: f"{n:040x}"
    caches = [
        c(1, f"go-build-Linux-pr-trimpath-{sha(1)}", created="2026-11-22T09:00:00Z"),
        c(2, f"go-build-Linux-pr-trimpath-{sha(2)}", created="2026-11-22T11:00:00Z"),
        c(3, f"go-build-Linux-pr-trimpath-{sha(3)}", created="2026-11-22T10:00:00Z"),
        c(4, f"go-build-Linux-race-trimpath-{sha(4)}"),
        c(5, f"go-build-Linux-pr-trimpath-{sha(5)}", ref="refs/pull/7/merge", created="2026-11-22T08:00:00Z"),
        c(6, "go-mod-Linux-" + "a" * 64),
        c(7, "buildkit-blob-1-sha256:" + "b" * 64),
    ]
    got = sorted(x["id"] for x in superseded(caches))
    failures = []
    if got != [1, 3]:
        failures.append(f"superseded should be [1, 3] (older pr copies on main), got {got}")
    # A family keyed by a 64-digit content hash keeps its newest copy too;
    # buildkit blobs ("...sha256:<hash>") are not a family of copies.
    hashed = caches + [c(11, "vite-plus-Linux-x64-pnpm-" + "e" * 64, created="2026-11-22T12:00:00Z"),
                       c(12, "vite-plus-Linux-x64-pnpm-" + "f" * 64, created="2026-11-22T13:00:00Z"),
                       c(13, "buildkit-blob-1-sha256:" + "9" * 64)]
    got = sorted(x["id"] for x in superseded(hashed))
    if got != [1, 3, 11]:
        failures.append(f"superseded should be [1, 3, 11] (the older vite-plus copy too), got {got}")
    branch = [
        c(8, "playwright-Linux-" + "c" * 64, ref="refs/pull/9/merge", accessed="2026-11-21T12:00:00Z"),
        c(9, "playwright-Linux-" + "c" * 64, ref="refs/heads/x", accessed="2026-11-23T11:00:00Z"),
        c(10, "go-mod-Linux-" + "d" * 64, accessed="2026-11-01T00:00:00Z"),
    ]
    lint = caches + [c(14, "golangci-lint-Linux-lint-framework-" + "1" * 64 + "-" + sha(14), created="2026-11-22T09:00:00Z"),
                     c(15, "golangci-lint-Linux-lint-framework-" + "2" * 64 + "-" + sha(15), created="2026-11-22T12:00:00Z")]
    got = sorted(x["id"] for x in superseded(lint))
    if got != [1, 3, 14]:
        failures.append(f"a family under an old config hash is superseded by the new one: want [1, 3, 14], got {got}")
    gone = sorted(x["id"] for x in off_main(caches + branch))
    if gone != [5, 8, 9]:
        failures.append(f"every cache off main should go, read recently or not: [5, 8, 9], got {gone}")
    gib = 1024**3
    # Two copies of one family a moment after a save: only the newest counts.
    transient = [c(30, "go-build-race-" + sha(30), size=int(4.6 * gib), created="2026-11-22T09:00:00Z"),
                 c(31, "go-build-race-" + sha(31), size=int(4.6 * gib), created="2026-11-22T10:00:00Z"),
                 c(32, "go-build-race-" + sha(32), size=1, ref="refs/pull/1/merge")]
    steady = after_prune(transient)
    if [x["id"] for x in steady] != [31] or over_budget(steady):
        failures.append(f"after prune only the newest copy counts: {[x['id'] for x in steady]}, {over_budget(steady)}")
    if not over_budget(transient):
        failures.append("the raw listing of two 4.6 GiB copies is over budget; only after_prune excuses it")
    # 8.9 GiB at rest keeps the steady budget, but a second 2 GiB race copy
    # in flight passes 10 GiB: the window GitHub evicts in.
    tight = [c(40, "go-build-Linux-race-trimpath-" + sha(40), size=int(2.0 * gib)),
             c(41, "go-build-Linux-pr-trimpath-" + sha(41), size=int(1.9 * gib)),
             c(47, "go-build-Linux-lint-model-trimpath-" + sha(47), size=int(1.75 * gib)),
             c(48, "go-mod-Linux-" + "7" * 64, size=int(1.75 * gib)),
             c(42, "vite-plus-Linux-x64-pnpm-" + "4" * 64, size=int(1.5 * gib))]
    if over_budget(after_prune(tight)):
        failures.append(f"8.9 GiB at rest keeps the steady budget: {over_budget(after_prune(tight))}")
    if not any("one more copy of go-build-Linux-race-trimpath-<sha>" in x for x in check_problems(tight)):
        failures.append(f"8.9 GiB plus a 2 GiB race save in flight passes 10 GiB and must fail: {check_problems(tight)}")
    roomy = [c(43, "go-build-Linux-race-trimpath-" + sha(43), size=int(2.0 * gib)),
             c(44, "go-build-Linux-pr-trimpath-" + sha(44), size=int(2.0 * gib)),
             c(45, "vite-plus-Linux-x64-pnpm-" + "3" * 64, size=int(1.8 * gib))]
    if check_problems(roomy):
        failures.append(f"5.8 GiB plus a 2 GiB save in flight is within 10 GiB: {check_problems(roomy)}")
    # The in-flight rule counts the steady state, not the older copy prune removes.
    if check_problems(roomy + [c(46, "go-build-Linux-pr-trimpath-" + sha(46), size=int(2.0 * gib),
                                 created="2026-11-21T10:00:00Z")]):
        failures.append("an older copy prune removes is not counted twice")
    # Buildkit blobs and indexes, judged on 2026-11-28 at noon.
    now = when("2026-11-28T12:00:00Z")
    blobs = [c(50, "buildkit-blob-1-sha256:" + "5" * 64, accessed="2026-11-27T12:00:00Z"),
             c(51, "buildkit-blob-1-sha256:" + "6" * 64, accessed="2026-11-24T12:00:00Z"),
             c(52, "index-bowrain-web-1-f921bd05#3", accessed="2026-11-24T12:00:00Z"),
             c(53, "index-bowrain-web-1-f921bd05#4", accessed="2026-11-24T12:00:00Z"),
             c(54, "index-bowrain-web-1-f921bd05#2", accessed="2026-11-27T12:00:00Z"),
             c(55, "buildkit-blob-1-sha256:" + "7" * 64, ref="refs/pull/1/merge", accessed="2026-11-28T11:00:00Z")]
    gone = sorted(x["id"] for x in doomed_by_prune(blobs, now))
    if gone != [51, 52, 55]:
        failures.append("a blob read yesterday stays, one read four days ago goes, an index goes only when a newer "
                        f"index of its scope replaces it and nobody read it for three days: want [51, 52, 55], got {gone}")
    for broken in ({"id": 60, "key": "buildkit-blob-1-sha256:" + "8" * 64, "ref": MAIN, "size_in_bytes": 1,
                    "created_at": "2026-11-01T00:00:00Z"},
                   {"id": 61, "key": "buildkit-blob-1-sha256:" + "9" * 64, "ref": MAIN, "size_in_bytes": 1,
                    "created_at": "2026-11-01T00:00:00Z", "last_accessed_at": "yesterday"}):
        try:
            doomed_by_prune(blobs + caches + [broken], now)
            failures.append(f"a listing with {broken} must delete nothing")
        except Unreadable:
            pass
    # Blobs past the buildkit budget go least recently read first, whatever
    # their age; blobs off main are not counted against it.
    mib = 1024**2
    budget = [c(70, "buildkit-blob-1-sha256:" + "a1" * 32, size=700 * mib, accessed="2026-11-28T11:00:00Z"),
              c(71, "buildkit-blob-1-sha256:" + "a2" * 32, size=700 * mib, accessed="2026-11-28T10:00:00Z"),
              c(72, "buildkit-blob-1-sha256:" + "a3" * 32, size=200 * mib, accessed="2026-11-28T09:00:00Z"),
              c(73, "buildkit-blob-1-sha256:" + "a4" * 32, size=50 * mib, accessed="2026-11-28T08:00:00Z"),
              c(74, "buildkit-blob-1-sha256:" + "a5" * 32, size=900 * mib, ref="refs/pull/2/merge",
                accessed="2026-11-28T11:30:00Z")]
    got = sorted(x["id"] for x in buildkit_over_budget(budget))
    if got != [72, 73]:
        failures.append(f"the 1.5 GiB buildkit budget keeps the newest reads and drops the rest: want [72, 73], got {got}")
    if sorted(x["id"] for x in after_prune(budget, now)) != [70, 71]:
        failures.append(f"after prune the blobs within the buildkit budget stay: {[x['id'] for x in after_prune(budget, now)]}")
    page = lambda total, *ids: {"total_count": total, "actions_caches": [c(i, f"k{i}") for i in ids]}
    if [x["id"] for x in caches_from_pages([page(3, 1, 2), page(3, 3)])] != [1, 2, 3]:
        failures.append("two pages that agree with total_count list every cache")
    for name, pages in (("a page short of total_count", [page(3, 1, 2)]),
                        ("pages that disagree on total_count", [page(3, 1, 2), page(4, 3)]),
                        ("a page without total_count", [{"actions_caches": []}])):
        try:
            caches_from_pages(pages)
            failures.append(f"{name} must be unreadable, so prune deletes nothing")
        except Unreadable:
            pass
    # setup-kapi: binaries and plugins go when unread, parse caches when a
    # newer one of their ref and job exists.
    plug = lambda n: "kapi-plugins-v2-" + f"{n:064x}" + "-Linux-X64"
    kapi = [
        c(80, "kapi-1.5.0-rc10-Linux-X64", accessed="2026-11-28T10:00:00Z"),
        c(81, "kapi-1.5.0-rc9-Linux-X64", accessed="2026-11-20T10:00:00Z"),
        c(82, "kapi-1.4.2-Linux-X64", accessed="2026-11-27T10:00:00Z"),
        c(83, plug(1), accessed="2026-11-28T09:00:00Z"),
        c(84, plug(2), accessed="2026-11-10T09:00:00Z"),
        c(85, "kapi-parse-Linux-1.5.0-rc10_main-docs-111-1"),
        c(86, "kapi-parse-Linux-1.5.0-rc10_main-docs-112-1"),
        c(87, "kapi-parse-Linux-1.5.0-rc10_main-docs-112-2"),
        c(88, "kapi-parse-Linux-1.5.0-rc10_main-site-110-1"),
        c(89, "kapi-1.5.0-rc10-Linux-X64", ref="refs/pull/9/merge", accessed="2026-11-28T10:00:00Z"),
        c(90, "kapi-dogfood-context-v1-" + sha(90), accessed="2026-11-01T10:00:00Z"),
    ]
    got = sorted(x["id"] for x in stale_setup_kapi(kapi, now))
    if got != [81, 84, 85, 86]:
        failures.append(f"setup-kapi prune: unread binaries and plugins and older parse caches go, want [81, 84, 85, 86], got {got}")
    got = sorted(x["id"] for x in doomed_by_prune(kapi, now))
    if not {81, 84, 85, 86, 89} <= set(got) or {80, 82, 83, 87, 88} & set(got):
        failures.append(f"prune keeps the setup-kapi caches runs read and removes the rest: got {got}")
    if family_of(plug(1)) != family_of(plug(2)) or family_of("kapi-parse-Linux-1_main-docs-111-1") != family_of(
            "kapi-parse-Linux-1_main-docs-112-2"):
        failures.append("report folds the setup-kapi plugin hash and parse run into one family")

    # The listing is read until two reads in a row agree.
    def reader(*listings):
        it = iter(listings)
        return lambda: next(it)
    moving = [page(3, 1, 2), page(4, 3, 4)]
    if [x["id"] for x in stable_listing(reader(moving, [page(4, 1, 2), page(4, 3, 4)],
                                               [page(4, 1, 2), page(4, 3, 4)]))] != [1, 2, 3, 4]:
        failures.append("a read whose pages disagree, then two reads that agree, gives the agreed listing")
    if [x["id"] for x in stable_listing(reader([page(2, 1, 2)], [page(3, 1, 2), page(3, 3)],
                                               [page(3, 1, 2), page(3, 3)]))] != [1, 2, 3]:
        failures.append("a listing that changed between two consistent reads is read again")
    for name, listings in (("reads that never settle", [[page(3, 1, 2)]] * 6),
                           ("same total_count, different caches", [[page(2, 1, 2)], [page(2, 1, 3)]] * 3),
                           ("consistent reads that each differ", [[page(n, *range(1, n + 1))] for n in range(1, 7)]),
                           ("one consistent read between unsettled ones",
                            [[page(3, 1, 2)], [page(1, 1)], [page(3, 1, 2)], [page(3, 1, 2)], [page(3, 1, 2)], [page(3, 1, 2)]])):
        try:
            stable_listing(reader(*listings))
            failures.append(f"{name} must be unreadable")
        except Unreadable:
            pass
    over = [c(31, "go-build-x-" + sha(31), size=int(8.0 * gib)), c(32, "go-mod-Linux-" + "3" * 64, size=int(1.5 * gib))]
    under = [c(33, "go-build-x-" + sha(33), size=int(2.0 * gib))]
    settled = lambda caches: lambda repo: stable_listing(reader(*[[{"total_count": len(caches), "actions_caches": caches}]] * 2))
    with open(os.devnull, "w") as quiet:
        out, sys.stdout = sys.stdout, quiet
        try:
            over_rc, under_rc = main_check("r", settled(over)), main_check("r", settled(under))
            unsettled_rc = main_check("r", lambda repo: stable_listing(reader(*[[page(3, 1, 2)]] * 6)))
        finally:
            sys.stdout = out
    if over_rc != 1:
        failures.append("check must fail a settled listing past the budget")
    if under_rc != 0:
        failures.append("check must pass a settled listing within the budget")
    if unsettled_rc != 1:
        failures.append("check must fail a listing that never settles")
    if [x["id"] for x in after_prune(blobs[:2], now)] != [50]:
        failures.append("check judges the listing after prune drops the unread blob")
    within = [c(21, "go-build-x-" + sha(21), size=int(7.0 * gib)),
              c(22, "go-mod-Linux-" + "2" * 64, size=int(1.9 * gib))]
    if over_budget(within):
        failures.append(f"8.9 GiB at rest is within the 9 GiB budget: {over_budget(within)}")
    total_full = within + [c(23, "vite-plus-Linux-x64-pnpm-" + "1" * 64, size=int(0.5 * gib))]
    if not any("past the 9 GiB budget" in x for x in over_budget(total_full)):
        failures.append("a total past 9 GiB must fail")
    if "-<sha>" not in report(caches):
        failures.append("report should fold sha suffixes into one family")
    if failures:
        print("ci-cache-budget self-test: FAIL")
        for f in failures:
            print("  " + f)
        return 1
    print("ci-cache-budget self-test: OK")
    return 0


if __name__ == "__main__":
    args = sys.argv[1:]
    if args == ["--self-test"]:
        sys.exit(self_test())
    repo = os.environ.get("GH_REPO", "neokapi/neokapi")
    if args == ["prune"]:
        sys.exit(main_prune(repo))
    if args == ["check"]:
        sys.exit(main_check(repo))
    if args == ["report"]:
        print(report(list_caches(repo)))
        sys.exit(0)
    print(__doc__)
    sys.exit(2)
