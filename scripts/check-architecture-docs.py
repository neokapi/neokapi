#!/usr/bin/env python3
"""Guard: a change to an architecture contract updates the AD that describes it.

    scripts/check-architecture-docs.py                 # check this branch
    scripts/check-architecture-docs.py --map-only      # validate the map only
    scripts/check-architecture-docs.py --base REV [--head REV] [--body-file F]
    scripts/check-architecture-docs.py --self-test     # prove the checks on fixtures

docs/internals/architecture-map.yaml names, for each architecture decision (AD)
in the framework or Bowrain, the contract code it describes. For
every entry whose paths the change touches, the change must touch the AD too,
unless the pull request description has a line

    Architecture: unchanged (<reason>)

with a non-empty reason.

Every run also validates the map: each AD exists, each glob matches at least
one tracked file, and each AD in the architecture tree is listed under
`entries` or `unmapped`. With `note_links` in the map, it also checks that
every implementation note names an existing AD in its front matter (or is
listed as unlinked) and that every AD lists exactly the notes that name it.

An entry may name implementation notes with paths of their own. A change to
those paths without the note prints a reminder and never fails.

Where the changed paths and the description come from:

  * --base: the diff from REV (or the merge base of REV and HEAD, when REV is
    a branch) to --head, or to the working tree when --head is not given. The
    description is read from --body-file, else from $PR_BODY.
  * GitHub Actions, pull_request event: the checkout is the merge commit, so
    the diff is from its first parent. The description is read live through
    the GitHub API when $ARCHITECTURE_DOCS_TOKEN is set (a re-run sees an
    edited description), else from the event payload. The token has its own
    name so that no other guard in the job sees a GitHub token.
  * GitHub Actions, any other event: the map only.
  * Locally: the merge base with origin/main to the working tree. The
    description is the open pull request's, through `gh pr view`, when there
    is one.

Exit status: 0 pass, 1 fail, 2 the input could not be read.
"""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

try:
    import yaml
except ImportError:  # pragma: no cover
    print("check-architecture-docs: needs PyYAML (pip install pyyaml)", file=sys.stderr)
    sys.exit(2)

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MAP_FILE = "docs/internals/architecture-map.yaml"
AD_DIR = "web/docs/contribute/architecture"
NOTE_DIR = "web/docs/contribute/implementation"
PLATFORM_DIR = "bowrain/web/docs/docs/developer"
INDEX_NAMES = ("readme.md", "index.md", "index.mdx")
ESCAPE_RE = re.compile(r"^[ \t>*_-]*Architecture:\s*unchanged\s*\((.*)\)\s*$", re.MULTILINE | re.IGNORECASE)
ESCAPE_HINT = "Architecture: unchanged (<why the AD still describes the code>)"


class InputError(Exception):
    pass


def git(root: str, *args: str, check: bool = True) -> str:
    res = subprocess.run(["git", "-C", root, *args], capture_output=True, text=True)
    if check and res.returncode != 0:
        raise InputError(f"git {' '.join(args)}: {res.stderr.strip()}")
    return res.stdout


# ── globs ──────────────────────────────────────────────────────────────────


def glob_regex(glob: str) -> re.Pattern:
    """Compile a path glob: `*` and `?` stay in one segment, a `**` segment
    spans any number of segments, none included."""
    parts = []
    segs = glob.split("/")
    for i, seg in enumerate(segs):
        last = i == len(segs) - 1
        if seg == "**":
            parts.append(".*" if last else "(?:[^/]+/)*")
            continue
        s = ""
        for ch in seg:
            if ch == "*":
                s += "[^/]*"
            elif ch == "?":
                s += "[^/]"
            else:
                s += re.escape(ch)
        parts.append(s if last else s + "/")
    return re.compile("^" + "".join(parts) + "$")


# ── the map ────────────────────────────────────────────────────────────────


def load_map(root: str) -> dict:
    path = os.path.join(root, MAP_FILE)
    try:
        with open(path, encoding="utf-8") as f:
            data = yaml.safe_load(f)
    except (OSError, yaml.YAMLError) as err:
        raise InputError(f"{MAP_FILE}: {err}")
    if not isinstance(data, dict):
        raise InputError(f"{MAP_FILE}: expected a mapping with `entries` and `unmapped`")
    return data


def decision_file(ad: str) -> str:
    if ad.startswith("bowrain/"):
        return f"{PLATFORM_DIR}/{ad[len('bowrain/'):]}"
    return f"{AD_DIR}/{ad}"


def validate_map(root: str, data: dict, tracked: list[str]) -> tuple[list[dict], list[str]]:
    """Return the entries as {ad, paths, regexes} and the problems found."""
    problems: list[str] = []
    unknown = set(data) - {"entries", "unmapped", "note_links"}
    if unknown:
        problems.append(f"{MAP_FILE}: unknown top-level key(s): {', '.join(sorted(unknown))}")
    entries_raw = data.get("entries") or []
    unmapped_raw = data.get("unmapped") or []
    if not isinstance(entries_raw, list) or not isinstance(unmapped_raw, list):
        problems.append(f"{MAP_FILE}: `entries` and `unmapped` must be lists")
        return [], problems

    seen: dict[str, str] = {}
    entries: list[dict] = []

    def note_ad(ad, where: str) -> bool:
        if not isinstance(ad, str) or not ad:
            problems.append(f"{MAP_FILE}: an item under `{where}` has no `ad`")
            return False
        if ad in seen:
            problems.append(f"{MAP_FILE}: {ad} is listed twice (under `{seen[ad]}` and `{where}`)")
            return False
        seen[ad] = where
        if not os.path.isfile(os.path.join(root, decision_file(ad))):
            problems.append(f"{MAP_FILE}: {ad}: no such AD at {decision_file(ad)}")
        return True

    for item in entries_raw:
        if not isinstance(item, dict):
            problems.append(f"{MAP_FILE}: every item under `entries` must be a mapping")
            continue
        ad = item.get("ad")
        if not note_ad(ad, "entries"):
            continue
        paths = item.get("paths")
        if not isinstance(paths, list) or not paths or not all(isinstance(p, str) and p for p in paths):
            problems.append(f"{MAP_FILE}: {ad}: `paths` must be a non-empty list of globs")
            continue
        regexes = []
        for glob in paths:
            rx = glob_regex(glob)
            regexes.append(rx)
            if not any(rx.match(t) for t in tracked):
                problems.append(f"{MAP_FILE}: {ad}: `{glob}` matches no tracked file (renamed or removed?)")
        notes = []
        for n in item.get("notes") or []:
            note, npaths = (n or {}).get("note"), (n or {}).get("paths")
            if not isinstance(note, str) or not note:
                problems.append(f"{MAP_FILE}: {ad}: an item under `notes` has no `note`")
                continue
            if not os.path.isfile(os.path.join(root, NOTE_DIR, note)):
                problems.append(f"{MAP_FILE}: {ad}: {note}: no such note under {NOTE_DIR}/")
            if not isinstance(npaths, list) or not npaths or not all(isinstance(p, str) and p for p in npaths):
                problems.append(f"{MAP_FILE}: {ad}: {note}: `paths` must be a non-empty list of globs")
                continue
            nrx = []
            for glob in npaths:
                rx = glob_regex(glob)
                nrx.append(rx)
                if not any(rx.match(t) for t in tracked):
                    problems.append(f"{MAP_FILE}: {ad}: {note}: `{glob}` matches no tracked file (renamed or removed?)")
            notes.append({"note": note, "regexes": nrx})
        entries.append({"ad": ad, "paths": paths, "regexes": regexes, "notes": notes})

    for item in unmapped_raw:
        if not isinstance(item, dict):
            problems.append(f"{MAP_FILE}: every item under `unmapped` must be a mapping")
            continue
        ad = item.get("ad")
        if not note_ad(ad, "unmapped"):
            continue
        reason = item.get("reason")
        if not isinstance(reason, str) or not reason.strip():
            problems.append(f"{MAP_FILE}: {ad}: an unmapped AD needs a `reason`")

    prefix = AD_DIR + "/"
    for t in tracked:
        if not t.startswith(prefix) or not t.endswith((".md", ".mdx")):
            continue
        rel = t[len(prefix):]
        if os.path.basename(rel).lower() in INDEX_NAMES:
            continue
        if rel not in seen:
            problems.append(
                f"{MAP_FILE}: {rel} is not in the map; add it under `entries` with the code it "
                "describes, or under `unmapped` with a reason"
            )
    problems += validate_note_links(root, data.get("note_links"), tracked)
    problems += validate_platform_links(root, tracked, set(seen))
    return entries, problems


# ── links between ADs and implementation notes ─────────────────────────────


def front_matter(text: str) -> dict:
    if not text.startswith("---"):
        return {}
    end = text.find("\n---", 3)
    if end < 0:
        return {}
    try:
        fm = yaml.safe_load(text[3:end])
    except yaml.YAMLError:
        return {}
    return fm if isinstance(fm, dict) else {}


def resolve_link(from_file: str, target: str) -> str | None:
    """A link in a docs file, as a repository path; None for an external link."""
    target = target.split("#", 1)[0].split("?", 1)[0].strip()
    if not target or re.match(r"^[a-z]+:", target):
        return None
    if target.startswith("/contribute/"):
        path = "web/docs" + target
        return path if path.endswith((".md", ".mdx")) else path + ".md"
    if target.startswith("/"):
        return None
    return os.path.normpath(os.path.join(os.path.dirname(from_file), target))


def section_body(text: str, heading: str) -> str | None:
    m = re.search(r"^##\s+" + re.escape(heading) + r"\s*(?:\{#[^}]*\})?\s*$", text, re.MULTILINE)
    if not m:
        return None
    rest = text[m.end():]
    nxt = re.search(r"^#{1,2}\s", rest, re.MULTILINE)
    return rest[: nxt.start()] if nxt else rest


def section_links(text: str, from_file: str, heading: str) -> list[str] | None:
    """The links in the `## <heading>` section, or None when there is none."""
    body = section_body(text, heading)
    if body is None:
        return None
    out = []
    for target in re.findall(r"\]\(([^)\s]+)", body):
        path = resolve_link(from_file, target)
        if path and path.startswith(NOTE_DIR + "/"):
            out.append(path)
    return out


def validate_platform_links(root: str, tracked: list[str], mapped: set[str]) -> list[str]:
    """Bowrain links decisions and notes in the published text, using site routes."""
    problems = []
    decisions = {}
    notes = {}
    prefix = PLATFORM_DIR + "/"
    for path in tracked:
        if not path.startswith(prefix) or not path.endswith((".md", ".mdx")):
            continue
        rel = path[len(prefix):]
        if rel in {"local-development.md", "release.md"} or os.path.basename(rel).lower() in INDEX_NAMES:
            continue
        if not os.path.isfile(os.path.join(root, path)):
            continue
        with open(os.path.join(root, path), encoding="utf-8") as f:
            text = f.read()
        route = front_matter(text).get("slug", "/developer/" + os.path.splitext(rel)[0])
        if not isinstance(route, str) or not route.startswith("/developer/") or route in decisions or route in notes:
            problems.append(f"{path}: invalid or duplicate developer route {route!r}")
            continue
        if rel.startswith("architecture/") or rel == "app-shells.md":
            if "bowrain/" + rel not in mapped:
                problems.append(f"{MAP_FILE}: bowrain/{rel} is not in the map")
            decisions[route] = (path, text)
        else:
            notes[route] = (path, text)

    decision_paths = {p for p, _ in decisions.values()}
    for name in sorted(mapped):
        if name.startswith("bowrain/") and decision_file(name) not in decision_paths:
            problems.append(f"{MAP_FILE}: {name} is not a tracked Bowrain decision")

    def routes(text: str) -> set[str]:
        return set(re.findall(r"\]\((/developer/[^)#?\s]+)", text))

    expected = {route: set() for route in decisions}
    for note, (path, text) in notes.items():
        line = re.search(r"^Architecture: (.*)$", text, re.MULTILINE)
        parents = routes(line.group(1)) if line else set()
        if not parents:
            problems.append(f"{path}: name the decision in an Architecture: link")
        for parent in sorted(parents):
            if parent not in decisions:
                problems.append(f"{path}: {parent} names no Bowrain decision")
            else:
                expected[parent].add(note)

    for route, (path, text) in decisions.items():
        body = section_body(text, "Implementation pages")
        targets = routes(body or "") - {"/developer/local-development", "/developer/release"}
        for unknown in sorted(targets - notes.keys()):
            problems.append(f"{path}: {unknown} names no implementation note")
        listed = targets & notes.keys()
        if not listed:
            problems.append(f"{path}: list an implementation note under ## Implementation pages")
        for missing in sorted(expected[route] - listed):
            problems.append(f"{path}: missing implementation note {missing}")
        for extra in sorted(listed - expected[route]):
            problems.append(f"{path}: {extra} does not link back to this decision")
    return problems


def validate_note_links(root: str, cfg, tracked: list[str]) -> list[str]:
    """Each note names the AD it implements, and each AD lists its notes."""
    if cfg is None:
        return []
    if not isinstance(cfg, dict) or not cfg.get("field") or not cfg.get("section"):
        return [f"{MAP_FILE}: `note_links` needs `field` and `section`"]
    field, heading = cfg["field"], cfg["section"]
    problems = []
    unlinked = []
    for u in cfg.get("unlinked") or []:
        glob, reason = (u or {}).get("note"), (u or {}).get("reason")
        if not isinstance(glob, str) or not glob:
            problems.append(f"{MAP_FILE}: an item under `note_links.unlinked` has no `note`")
            continue
        if not isinstance(reason, str) or not reason.strip():
            problems.append(f"{MAP_FILE}: note_links.unlinked: {glob}: needs a `reason`")
        rx = glob_regex(glob)
        if not any(rx.match(t[len(NOTE_DIR) + 1:]) for t in tracked if t.startswith(NOTE_DIR + "/")):
            problems.append(f"{MAP_FILE}: note_links.unlinked: `{glob}` matches no note")
        unlinked.append(rx)

    def read(rel: str) -> str:
        with open(os.path.join(root, rel), encoding="utf-8") as f:
            return f.read()

    for directory in (AD_DIR, NOTE_DIR):
        index = f"{directory}/README.md"
        if index not in tracked or not os.path.isfile(os.path.join(root, index)):
            problems.append(f"{index}: missing overview")
            continue
        pages = {p for p in tracked if p.startswith(directory + "/") and p.endswith((".md", ".mdx"))
                 and os.path.basename(p).lower() not in INDEX_NAMES}
        linked = {resolve_link(index, link) for link in re.findall(r"\]\(([^)\s]+)", read(index))}
        for page in sorted(pages - linked):
            problems.append(f"{index}: add a link to {page}")

    pointed: dict[str, set[str]] = {}
    for t in tracked:
        if not t.startswith(NOTE_DIR + "/") or not t.endswith((".md", ".mdx")):
            continue
        rel = t[len(NOTE_DIR) + 1:]
        if os.path.basename(rel).lower() in INDEX_NAMES or not os.path.isfile(os.path.join(root, t)):
            continue
        fmd = front_matter(read(t))
        value = fmd.get(field)
        if value == "none":
            reason = fmd.get(f"{field}_reason")
            if not isinstance(reason, str) or not reason.strip():
                problems.append(f"{t}: `{field}: none` needs `{field}_reason:` saying why the note implements no "
                                "architecture decision")
            continue
        if value is None:
            if not any(rx.match(rel) for rx in unlinked):
                problems.append(f"{t}: no `{field}:` in the front matter naming the architecture decision "
                                f"it implements; add one, or list the note under `note_links.unlinked` in {MAP_FILE}")
            continue
        targets = value if isinstance(value, list) else [value]
        if not targets:
            problems.append(f"{t}: empty `{field}` list; name the decision this note implements")
        for v in targets:
            path = resolve_link(t, v) if isinstance(v, str) else None
            if not path or not path.startswith(AD_DIR + "/") or not os.path.isfile(os.path.join(root, path)):
                problems.append(f"{t}: `{field}: {v}` names no architecture decision under {AD_DIR}/")
                continue
            pointed.setdefault(path, set()).add(t)

    for t in tracked:
        if not t.startswith(AD_DIR + "/") or not t.endswith((".md", ".mdx")):
            continue
        if os.path.basename(t).lower() in INDEX_NAMES or not os.path.isfile(os.path.join(root, t)):
            continue
        want = pointed.get(t, set())
        text = read(t)
        listed = section_links(text, t, heading)
        if listed is None:
            expected = ": " + ", ".join(sorted(want)) if want else ""
            problems.append(f"{t}: no `## {heading}` section{expected}")
            continue
        if not listed and not want and (section_body(text, heading) or "").strip() != "None.":
            problems.append(f"{t}: link an implementation note under `## {heading}` or state `None.`")
        have = set(listed)
        for missing in sorted(want - have):
            problems.append(f"{t}: `## {heading}` does not list {missing}, which names this decision")
        for extra in sorted(have - want):
            problems.append(f"{t}: `## {heading}` lists {extra}, whose `{field}:` does not name this decision")
    return problems


# ── the change ─────────────────────────────────────────────────────────────


def escape_reason(body: str | None) -> tuple[bool, str | None]:
    """(line present, reason). A present line with an empty reason is no escape."""
    if not body:
        return False, None
    m = ESCAPE_RE.search(body.replace("\r\n", "\n"))
    if not m:
        return False, None
    reason = m.group(1).strip()
    return True, (reason or None)


def note_reminders(entries: list[dict], changed: list[str]) -> list[str]:
    """Advisory: implementation code changed without its note. Never fails."""
    changed_set = set(changed)
    out = []
    for e in entries:
        for n in e.get("notes", []):
            if f"{NOTE_DIR}/{n['note']}" in changed_set:
                continue
            hits = [p for p in changed if any(rx.match(p) for rx in n["regexes"])]
            if hits:
                out.append(f"  {NOTE_DIR}/{n['note']} ({', '.join(hits)})")
    if out:
        out.insert(0, "Reminder (does not fail): this change touches code an implementation note "
                      "describes. Check that the note still holds:")
    return out


def check_change(entries: list[dict], changed: list[str], body: str | None, quiet: bool = False) -> list[str]:
    """The failure lines for this change; empty when it passes."""
    changed_set = set(changed)
    owing = []
    for e in entries:
        hits = [p for p in changed if any(rx.match(p) for rx in e["regexes"])]
        if not hits:
            continue
        if decision_file(e["ad"]) in changed_set:
            continue
        owing.append((e["ad"], hits))
    if not owing:
        return []
    present, reason = escape_reason(body)
    if reason:
        if not quiet:
            print(f"check-architecture-docs: {len(owing)} AD(s) not updated; the description says "
                  f"Architecture: unchanged ({reason})")
        return []
    out = ["This change touches architecture contracts without updating the AD that describes them:"]
    for ad, hits in owing:
        out.append(f"  {decision_file(ad)}")
        for h in hits:
            out.append(f"      {h}")
    out.append("")
    out.append("Pass in one of two ways:")
    out.append("  1. Update each AD above in this pull request so it describes the code as it now is.")
    out.append("  2. If each AD is still accurate, add this line to the pull request description:")
    out.append(f"       {ESCAPE_HINT}")
    if present:
        out.append("     The description has the line, but its reason is empty.")
    out.append("     In CI, re-run the failed job after editing the description.")
    out.append(f"The map of contracts to ADs is {MAP_FILE}.")
    return out


def changed_paths(root: str, base: str, head: str | None) -> list[str]:
    if head:
        out = git(root, "diff", "--name-only", "--no-renames", base, head)
    else:
        out = git(root, "diff", "--name-only", "--no-renames", base)
    return [line for line in out.splitlines() if line]


def ensure_commit(root: str, rev: str) -> None:
    if subprocess.run(["git", "-C", root, "cat-file", "-e", rev + "^{commit}"],
                      capture_output=True).returncode == 0:
        return
    git(root, "fetch", "--quiet", "--no-tags", "--depth=1", "origin", rev)


def merge_commit_parent(root: str) -> str:
    """The first parent of HEAD, read from the commit object so that a depth-1
    checkout, which has no parent commit, can still name it."""
    for line in git(root, "cat-file", "-p", "HEAD").splitlines():
        if line.startswith("parent "):
            return line.split()[1]
        if not line:
            break
    raise InputError("HEAD has no parent; expected the pull request's merge commit")


def ci_body() -> str | None:
    event_path = os.environ.get("GITHUB_EVENT_PATH")
    event = {}
    if event_path and os.path.isfile(event_path):
        with open(event_path, encoding="utf-8") as f:
            event = json.load(f)
    pr = event.get("pull_request") or {}
    number = pr.get("number")
    repo = os.environ.get("GITHUB_REPOSITORY")
    token = os.environ.get("ARCHITECTURE_DOCS_TOKEN")
    if number and repo and token and shutil.which("gh"):
        res = subprocess.run(["gh", "api", f"repos/{repo}/pulls/{number}", "--jq", ".body // \"\""],
                             capture_output=True, text=True, env={**os.environ, "GH_TOKEN": token})
        if res.returncode == 0:
            return res.stdout
        print(f"check-architecture-docs: could not read the live description ({res.stderr.strip()}); "
              "using the event's", file=sys.stderr)
    return pr.get("body")


def local_body(root: str) -> tuple[str | None, str]:
    if "PR_BODY" in os.environ:
        return os.environ["PR_BODY"], "$PR_BODY"
    if not shutil.which("gh"):
        return None, "no pull request description (gh is not installed)"
    res = subprocess.run(["gh", "pr", "view", "--json", "body", "--jq", ".body"],
                         cwd=root, capture_output=True, text=True)
    if res.returncode != 0:
        return None, "no pull request description (this branch has no pull request yet)"
    return res.stdout, "the pull request description"


# ── main ───────────────────────────────────────────────────────────────────


def run(root: str, argv: list[str]) -> int:
    map_only = "--map-only" in argv
    base = head = body_file = None
    it = iter(argv)
    for a in it:
        if a == "--base":
            base = next(it, None)
        elif a == "--head":
            head = next(it, None)
        elif a == "--body-file":
            body_file = next(it, None)
        elif a != "--map-only":
            print(f"check-architecture-docs: unknown argument {a}", file=sys.stderr)
            return 2

    tracked = git(root, "ls-files").splitlines()
    entries, problems = validate_map(root, load_map(root), tracked)
    if problems:
        print("check-architecture-docs: the architecture map is out of date:", file=sys.stderr)
        for p in problems:
            print("  " + p, file=sys.stderr)
        return 1
    if map_only:
        print(f"check-architecture-docs: map ok ({len(entries)} mapped ADs)")
        return 0

    body: str | None = None
    if base:
        if body_file:
            with open(body_file, encoding="utf-8") as f:
                body = f.read()
        else:
            body = os.environ.get("PR_BODY")
        if not head:
            mb = subprocess.run(["git", "-C", root, "merge-base", base, "HEAD"], capture_output=True, text=True)
            base_rev = mb.stdout.strip() if mb.returncode == 0 else base
        else:
            base_rev = base
        changed = changed_paths(root, base_rev, head)
    elif os.environ.get("GITHUB_ACTIONS") == "true":
        if os.environ.get("GITHUB_EVENT_NAME") != "pull_request":
            print(f"check-architecture-docs: map ok ({len(entries)} mapped ADs); "
                  "not a pull request, so no change to check")
            return 0
        parent = merge_commit_parent(root)
        ensure_commit(root, parent)
        changed = changed_paths(root, parent, "HEAD")
        body = ci_body()
    else:
        mb = git(root, "merge-base", "origin/main", "HEAD").strip()
        changed = changed_paths(root, mb, None)
        changed += git(root, "ls-files", "--others", "--exclude-standard").splitlines()
        body, source = local_body(root)
        if body is None:
            print(f"check-architecture-docs: {source}; the escape line is not available")

    for line in note_reminders(entries, changed):
        print(line)
    failures = check_change(entries, changed, body)
    if failures:
        for line in failures:
            print(line, file=sys.stderr)
        return 1
    print(f"check-architecture-docs: ok ({len(changed)} changed path(s), {len(entries)} mapped ADs)")
    return 0


# ── self-test ──────────────────────────────────────────────────────────────


def self_test() -> int:
    failures = []

    def expect(name: str, cond: bool) -> None:
        if not cond:
            failures.append(name)

    # Globs.
    g = glob_regex
    expect("glob: exact", bool(g("core/tool/tool.go").match("core/tool/tool.go")))
    expect("glob: * stays in a segment", not g("core/tool/*.go").match("core/tool/x/y.go"))
    expect("glob: * in a segment", bool(g("core/flow/*collector.go").match("core/flow/stream_collector.go")))
    expect("glob: ** none", bool(g("**/LICENSE").match("LICENSE")))
    expect("glob: ** many", bool(g("**/LICENSE").match("a/b/LICENSE")))
    expect("glob: ** middle", bool(g("core/**/*.proto").match("core/plugin/proto/v2/x.proto")))
    expect("glob: no prefix match", not g("core/tool.go").match("xcore/tool.go"))
    expect("glob: dot literal", not g("a.go").match("abgo"))

    # Escape line.
    expect("escape: reason", escape_reason("x\nArchitecture: unchanged (bug fix only)\n") == (True, "bug fix only"))
    expect("escape: empty reason", escape_reason("Architecture: unchanged ()") == (True, None))
    expect("escape: blank reason", escape_reason("Architecture: unchanged (   )") == (True, None))
    expect("escape: absent", escape_reason("no line here") == (False, None))
    expect("escape: none", escape_reason(None) == (False, None))
    expect("escape: list item", escape_reason("- Architecture: unchanged (ok)")[1] == "ok")
    expect("escape: mid-sentence ignored", escape_reason("see Architecture: unchanged (x) below")[1] is None)

    tmp = tempfile.mkdtemp(prefix="check-architecture-docs-")
    try:
        def write(rel: str, text: str = "x\n") -> None:
            p = os.path.join(tmp, rel)
            os.makedirs(os.path.dirname(p), exist_ok=True)
            with open(p, "w", encoding="utf-8") as f:
                f.write(text)

        git(tmp, "init", "-q", "-b", "main")
        git(tmp, "config", "user.email", "t@example.invalid")
        git(tmp, "config", "user.name", "t")
        write(f"{AD_DIR}/README.md")
        write(f"{AD_DIR}/engine/e-01.md")
        write(f"{AD_DIR}/engine/e-02.md")
        write("core/flow/executor.go")
        write("core/format/reader.go")
        write("core/format/impl.go")
        good_map = (
            "entries:\n"
            "  - ad: engine/e-01.md\n    paths: [core/flow/executor.go]\n"
            "  - ad: engine/e-02.md\n    paths: [core/format/reader.go]\n"
        )
        write(MAP_FILE, good_map)
        git(tmp, "add", "-A")
        git(tmp, "commit", "-q", "-m", "base")
        base = git(tmp, "rev-parse", "HEAD").strip()

        def validate() -> tuple[list[dict], list[str]]:
            return validate_map(tmp, load_map(tmp), git(tmp, "ls-files").splitlines())

        entries, probs = validate()
        expect("map: valid", probs == [] and len(entries) == 2)

        def commit_change(files: dict[str, str]) -> list[str]:
            git(tmp, "checkout", "-q", "-B", "work", base)
            for rel, text in files.items():
                write(rel, text)
            git(tmp, "add", "-A")
            git(tmp, "commit", "-q", "-m", "change")
            return changed_paths(tmp, base, "HEAD")

        ch = commit_change({"core/format/reader.go": "y\n"})
        expect("change: contract without AD fails", bool(check_change(entries, ch, None)))
        out = check_change(entries, ch, None)
        expect("change: message names AD", any("engine/e-02.md" in l for l in out))
        expect("change: message names path", any("core/format/reader.go" in l for l in out))
        expect("change: message names escape", any("Architecture: unchanged" in l for l in out))
        expect("change: escape passes", check_change(entries, ch, "Architecture: unchanged (rename only)", quiet=True) == [])
        expect("change: empty escape fails", bool(check_change(entries, ch, "Architecture: unchanged ()")))
        ch = commit_change({"core/format/reader.go": "y\n", f"{AD_DIR}/engine/e-02.md": "y\n"})
        expect("change: AD touched passes", check_change(entries, ch, None) == [])
        ch = commit_change({"core/format/impl.go": "y\n"})
        expect("change: implementation passes", check_change(entries, ch, None) == [])
        ch = commit_change({"core/format/reader.go": "y\n", "core/flow/executor.go": "y\n",
                            f"{AD_DIR}/engine/e-02.md": "y\n"})
        out = check_change(entries, ch, None)
        expect("change: only the untouched AD is owed",
               any("engine/e-01.md" in l for l in out) and not any("engine/e-02.md" in l for l in out))

        # Map validation.
        git(tmp, "checkout", "-q", "-B", "work", base)
        write(MAP_FILE, good_map + "  - ad: engine/e-03.md\n    paths: [core/flow/executor.go]\n")
        _, probs = validate()
        expect("map: missing AD", any("e-03.md: no such AD" in p for p in probs))

        write(MAP_FILE, good_map.replace("core/format/reader.go", "core/format/gone.go"))
        _, probs = validate()
        expect("map: unmatched glob", any("core/format/gone.go` matches no tracked file" in p for p in probs))

        write(MAP_FILE, good_map)
        write(f"{AD_DIR}/context/c-01.md")
        git(tmp, "add", "-A")
        _, probs = validate()
        expect("map: new unmapped AD", any("context/c-01.md is not in the map" in p for p in probs))

        write(MAP_FILE, good_map + "unmapped:\n  - ad: context/c-01.md\n    reason: process only\n")
        _, probs = validate()
        expect("map: unmapped with reason", probs == [])

        write(MAP_FILE, good_map + "unmapped:\n  - ad: context/c-01.md\n    reason: ''\n")
        _, probs = validate()
        expect("map: unmapped without reason", any("needs a `reason`" in p for p in probs))

        write(MAP_FILE, good_map + "unmapped:\n  - ad: engine/e-01.md\n    reason: x\n"
              "  - ad: context/c-01.md\n    reason: x\n")
        _, probs = validate()
        expect("map: listed twice", any("listed twice" in p for p in probs))

        # Links between ADs and implementation notes.
        git(tmp, "checkout", "-q", "-f", "-B", "notes", base)
        git(tmp, "clean", "-q", "-fd")
        links = ("note_links:\n  field: architecture\n  section: Implementation notes\n"
                 "  unlinked:\n    - note: repo/**\n      reason: repository internals\n")
        note = f"{NOTE_DIR}/engine/n1.md"
        fm = "---\ntitle: N1\narchitecture: ../../architecture/engine/e-01.md\n---\n# N1\n"
        ad_with = "# E1\n\n## Implementation notes\n\n- [N1](../../implementation/engine/n1.md)\n"
        no_notes = "## Implementation notes\n\nNone.\n"
        ad_index = "[E1](engine/e-01.md) [E2](engine/e-02.md#terms)\n"
        note_index = "[N1](engine/n1.md) [R](repo/r.md)\n"
        write(f"{AD_DIR}/README.md", ad_index)
        write(f"{NOTE_DIR}/README.md", note_index)
        write(f"{AD_DIR}/engine/e-02.md", no_notes)
        write(note, fm)
        write(f"{NOTE_DIR}/repo/r.md", "---\ntitle: R\n---\n")
        write(f"{AD_DIR}/engine/e-01.md", ad_with)
        write(MAP_FILE, good_map + links)
        git(tmp, "add", "-A")
        _, probs = validate()
        expect("links: valid", probs == [])

        write(f"{NOTE_DIR}/README.md", "[R](repo/r.md)\n")
        write(f"{AD_DIR}/README.md", "[E1](engine/e-01.md)\n")
        _, probs = validate()
        expect("links: both indexes must list their pages",
               len(probs) == 2 and all("add a link" in p for p in probs))
        write(f"{AD_DIR}/README.md", ad_index)
        write(f"{NOTE_DIR}/README.md", note_index)
        write(f"{AD_DIR}/engine/e-02.md", "## Implementation notes\n\nTBD\n")
        _, probs = validate()
        expect("links: placeholder section", any("link an implementation note" in p for p in probs))
        write(f"{AD_DIR}/engine/e-02.md", no_notes)
        write(note, "---\narchitecture: []\n---\n")
        _, probs = validate()
        expect("links: empty decision list", any("empty `architecture`" in p for p in probs))
        write(note, fm)

        write(f"{AD_DIR}/engine/e-01.md", "# E1\n\n## Implementation notes {#notes}\n\n"
              "- [N1](/contribute/implementation/engine/n1)\n\n## Other\n")
        _, probs = validate()
        expect("links: absolute link and heading id", probs == [])

        write(f"{AD_DIR}/engine/e-01.md", "# E1\n")
        _, probs = validate()
        expect("links: AD without section", any("no `## Implementation notes` section" in p for p in probs))

        write(f"{AD_DIR}/engine/e-01.md", "# E1\n\n## Implementation notes\n\nNone yet.\n")
        _, probs = validate()
        expect("links: AD misses a note", any("does not list" in p and "n1.md" in p for p in probs))

        write(f"{AD_DIR}/engine/e-01.md", ad_with)
        write(f"{AD_DIR}/engine/e-02.md", ad_with)
        _, probs = validate()
        expect("links: AD lists a note that names another AD",
               any("e-02.md" in p and "does not name this decision" in p for p in probs))
        write(f"{AD_DIR}/engine/e-02.md", no_notes)

        write(note, "---\ntitle: N1\n---\n")
        _, probs = validate()
        expect("links: note without field", any("n1.md: no `architecture:`" in p for p in probs))

        write(note, "---\narchitecture: ../../architecture/engine/gone.md\n---\n")
        _, probs = validate()
        expect("links: note names a missing AD", any("names no architecture decision" in p for p in probs))

        write(note, "---\narchitecture:\n  - ../../architecture/engine/e-01.md\n"
              "  - ../../architecture/engine/e-02.md\n---\n")
        write(f"{AD_DIR}/engine/e-02.md", ad_with)
        _, probs = validate()
        expect("links: a note naming two ADs", probs == [])
        write(note, fm)
        write(f"{AD_DIR}/engine/e-02.md", no_notes)

        write(MAP_FILE, good_map + links.replace("reason: repository internals", "reason: ''"))
        _, probs = validate()
        expect("links: unlinked without reason", any("needs a `reason`" in p for p in probs))
        write(MAP_FILE, good_map + links.replace("repo/**", "repo/gone.md"))
        _, probs = validate()
        expect("links: unlinked glob matches nothing", any("matches no note" in p for p in probs)
               and any("r.md: no `architecture:`" in p for p in probs))

        write(MAP_FILE, good_map + links)
        write(note, "---\narchitecture: none\narchitecture_reason: a how-to\n---\n")
        write(f"{AD_DIR}/engine/e-01.md", "# E1\n\n## Implementation notes {#implementation-notes}\n\nNone.\n")
        _, probs = validate()
        expect("links: note with none and a reason", probs == [])
        write(note, "---\narchitecture: none\n---\n")
        _, probs = validate()
        expect("links: none without a reason", any("architecture_reason" in p for p in probs))
        write(note, fm)
        write(f"{AD_DIR}/engine/e-01.md", ad_with)

        # Advisory reminders for notes.
        write(MAP_FILE, good_map.replace("paths: [core/format/reader.go]\n",
              "paths: [core/format/reader.go]\n    notes:\n      - note: engine/n1.md\n"
              "        paths: [core/format/impl.go]\n") + links)
        entries, probs = validate()
        expect("notes: valid", probs == [])
        expect("notes: reminder", any("engine/n1.md" in l for l in note_reminders(entries, ["core/format/impl.go"])))
        expect("notes: no reminder when touched",
               note_reminders(entries, ["core/format/impl.go", note]) == [])
        expect("notes: reminder never fails", check_change(entries, ["core/format/impl.go"], None) == [])

        platform_ad = f"{PLATFORM_DIR}/architecture/system.mdx"
        platform_note = f"{PLATFORM_DIR}/server.md"
        platform_map = good_map + "  - ad: bowrain/architecture/system.mdx\n    paths: [platform/wire.go]\n"
        write("platform/wire.go")
        write(MAP_FILE, platform_map + links)
        page = ("---\nslug: /developer/architecture\n---\n## Implementation pages {#implementation-pages}\n"
                "[API](/developer/server#routes)\n")
        write(platform_ad, page)
        write(platform_note, "Architecture: [System](/developer/architecture).\n")
        git(tmp, "add", "-A")
        entries, probs = validate()
        expect("platform: slug and section link", probs == [])
        expect("platform: contract requires its decision", bool(check_change(entries, ["platform/wire.go"], None)))
        expect("platform: changed decision", not check_change(entries, ["platform/wire.go", platform_ad], None))
        write(platform_note, "Architecture: [Unknown](/developer/missing).\n")
        _, probs = validate()
        expect("platform: missing parent", any("names no Bowrain decision" in p for p in probs))
        expect("platform: one-way link", any("does not link back" in p for p in probs))
        write(platform_note, "Architecture: [System](/developer/architecture).\n")
        write(platform_ad, page.replace("/developer/server", "/developer/other"))
        _, probs = validate()
        expect("platform: invalid note route", any("names no implementation note" in p for p in probs))
        expect("platform: missing note", any("missing implementation note" in p for p in probs))
        write(MAP_FILE, good_map + links)
        _, probs = validate()
        expect("platform: unmapped decision", any("bowrain/architecture/system.mdx is not in the map" in p
                                                    for p in probs))
    finally:
        shutil.rmtree(tmp, ignore_errors=True)

    if failures:
        print("check-architecture-docs: self-test FAILED:", file=sys.stderr)
        for f in failures:
            print("  " + f, file=sys.stderr)
        return 1
    print("check-architecture-docs: self-test ok")
    return 0


def main(argv: list[str]) -> int:
    if argv[:1] == ["--self-test"]:
        return self_test()
    try:
        return run(ROOT, argv)
    except InputError as err:
        print(f"check-architecture-docs: {err}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
