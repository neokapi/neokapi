#!/usr/bin/env python3
"""Move the `docs/stable` branch to the tag of a final release.

    scripts/move-docs-stable.py --tag v1.2.0    # fetch, check and push
    scripts/move-docs-stable.py --self-test

release-docs.yml runs this on a final release. The live documentation is built
from docs/stable, and between releases a person puts fixes on it that are on
main as well. Such a fix is a commit of its own, so the branch is often not an
ancestor of the next tag.

  * The branch is an ancestor of the tag: a plain push.
  * Every change of the branch's own commits is in the tag: a push with
    --force-with-lease on the commit that was checked, so a commit pushed in
    the meantime stops the move.
  * A change is not in the tag: nothing moves, the commits and their files are
    listed, and the exit status is 1.

When is a change in the tag? The script merges the branch into the tag in
memory. A file that the merge leaves as the tag has it is settled. The merge
does not settle a file that main edited again after the fix, so the script
looks for the fix in the tag's history since the commit where the two parted.
The change is there when merging it into the file as some commit of that
history has it alters nothing: main had the whole change at that commit. The
script tries the branch's changes to the file as one, then each commit's.

A later edit on main then replaces the fix, as it does after a fast-forward.
When main took the fix back, so that the tag has the text from before it, the
change counts as missing. So does everything the script cannot decide.
"""

from __future__ import annotations

import argparse
import os
import subprocess
import sys
import tempfile
from collections.abc import Callable
from pathlib import Path

BRANCH = "docs/stable"


class Stop(Exception):
    """The branch stays where it is. The text says why."""


class Repo:
    def __init__(self, path: str | Path = "."):
        self.path = str(path)

    def run(self, *args: str, ok: tuple[int, ...] = (0,)) -> subprocess.CompletedProcess[bytes]:
        done = subprocess.run(["git", "-C", self.path, "--literal-pathspecs", *args], capture_output=True)
        if done.returncode not in ok:
            err = done.stderr.decode(errors="replace").strip()
            raise Stop(f"git {args[0]} failed ({done.returncode}): {err}")
        return done

    def text(self, *args: str) -> str:
        return self.run(*args).stdout.decode().strip()

    def lines(self, *args: str) -> list[str]:
        return self.text(*args).splitlines()

    def names(self, *args: str) -> set[str]:
        """The NUL-separated paths a command prints."""
        return {os.fsdecode(p) for p in self.run(*args).stdout.split(b"\0") if p}

    def changed(self, old: str, new: str) -> set[str]:
        return self.names("diff-tree", "-r", "-z", "--name-only", "--no-renames", old, new)

    def entry(self, commit: str, path: str) -> bytes:
        """Mode, type and object of a path at a commit; empty when absent."""
        return self.run("ls-tree", "-z", "--full-tree", commit, "--", path).stdout

    def has_change(self, have: bytes, old: bytes, new: bytes) -> bool:
        """Whether a file (an `entry`) has the whole change from old to new."""
        if have == new:
            return True
        if not (have and old and new):
            return False
        (have_mode, _, have_id), (old_mode, _, old_id), (new_mode, _, new_id) = (
            e.partition(b"\t")[0].decode().split() for e in (have, old, new))
        if old_mode != new_mode and have_mode != new_mode:
            return False
        if have_id == new_id or old_id == new_id:
            return True
        # Exit 1 to 127 counts conflicts; a binary file ends with 255.
        merged = self.run("merge-file", "-p", "-q", "--object-id", have_id, old_id, new_id,
                          ok=(*range(128), 255))
        return merged.returncode == 0 and merged.stdout == self.run("cat-file", "blob", have_id).stdout

    def merge(self, ours: str, theirs: str) -> tuple[str, set[str]]:
        """The tree of the merge and the paths in conflict. Writes no ref."""
        done = self.run("merge-tree", "--write-tree", "-z", "--name-only", "--no-messages",
                        ours, theirs, ok=(0, 1))
        tree, *conflicts = done.stdout.split(b"\0")
        return tree.decode().strip(), {os.fsdecode(p) for p in conflicts if p}


Lost = list[tuple[str, list[str]]]


def missing(repo: Repo, tag: str, branch: str) -> Lost:
    """The commits of `branch` whose change `tag` lacks, each with the files."""
    bases = repo.run("merge-base", "--all", tag, branch, ok=(0, 1)).stdout.decode().split()
    if len(bases) != 1:
        raise Stop(f"{BRANCH} and the tag have {len(bases)} nearest common commits; the check needs one.")
    base = bases[0]

    fixed = repo.changed(base, branch)
    if not fixed:
        return []
    own = repo.lines("rev-list", "--reverse", f"{tag}..{branch}")
    touched = {c: repo.changed(f"{c}^1", c) for c in own}

    if base == tag:
        # The branch has the tag already, so nothing it added is in the tag.
        return [(c, sorted(touched[c] & fixed)) for c in own if touched[c] & fixed]

    tree, conflicts = repo.merge(tag, branch)
    # A conflict in a binary file leaves the tag's copy in the merged tree, so
    # the conflicts count beside the differences.
    unsettled = repo.changed(tag, tree) | conflicts
    if not unsettled:
        return []

    check = unsettled & fixed
    unknown: list[str] = []
    if unsettled - fixed:
        # The merge put a change into a file the branch did not touch: main
        # moved the file that the branch changed. The change came from a file
        # the tag no longer has, so every such file is checked.
        gone = {p for p in fixed if not repo.entry(tag, p)}
        check |= gone
        if not gone:
            unknown = sorted(unsettled - fixed)

    lost: dict[str, list[str]] = {}
    for path in sorted(check):
        commits = [c for c in own if path in touched[c]]
        for c in not_in_history(repo, base, tag, branch, path, commits):
            lost.setdefault(c, []).append(path)
    out = [(c, lost[c]) for c in own if c in lost]
    return [*out, ("", unknown)] if unknown else out


def not_in_history(repo: Repo, base: str, tag: str, branch: str, path: str, commits: list[str]) -> list[str]:
    """Which of the branch's `commits` change `path` in a way that the tag's
    history since `base` does not have, or that the tag has taken back."""
    if not commits:
        raise Stop(f"{BRANCH} changes {path}, but none of its commits does.")
    # A merge commit counts with its difference from its first parent.
    steps = {c: (repo.entry(f"{c}^1", path), repo.entry(c, path)) for c in commits}
    tagged = repo.entry(tag, path)
    back = [c for c, (old, new) in steps.items() if repo.has_change(tagged, new, old)]
    if back:
        return back

    history = [repo.entry(c, path) for c in repo.lines("rev-list", "--full-history", f"{base}..{tag}", "--", path)]

    def had(old: bytes, new: bytes) -> bool:
        return any(repo.has_change(have, old, new) for have in history)

    if had(repo.entry(base, path), repo.entry(branch, path)):
        return []
    return [c for c, (old, new) in steps.items() if not had(old, new)]


def capped(items: list[str], limit: int, what: str, indent: str) -> list[str]:
    rest = len(items) - limit
    return items if rest <= 0 else [*items[:limit], f"{indent}and {rest} more {what}"]


def report(repo: Repo, tag_name: str, contains_tag: bool, lost: Lost) -> str:
    out: list[str] = []
    for commit, paths in lost:
        title = repo.text("show", "-s", "--format=%h %s", commit) if commit else "Changes of no single commit"
        files = capped([f"      {p}" for p in paths], 10, "files", "      ")
        out.append("\n".join([f"  {title}", *files]))
    if contains_tag:
        head = f"{BRANCH} has {tag_name} and changes made after it. Nothing moved."
        advice = "To publish the branch as it is, redeploy it by hand."
    else:
        head = f"{BRANCH} has changes that {tag_name} does not have. Nothing moved."
        advice = f"Keep them with a cherry-pick onto {tag_name}, or move the branch without them; then redeploy by hand."
    return "\n".join([head, *capped(out, 40, "commits", "  "), advice,
                      "See docs/internals/docs-release-channels.md."])


def move(repo: Repo, tag_name: str, remote: str = "origin",
         before_push: Callable[[], None] = lambda: None) -> str:
    """Move the branch on the remote. Returns what was done; raises Stop."""
    ref = f"refs/heads/{BRANCH}"
    target = repo.text("rev-parse", "--verify", f"refs/tags/{tag_name}^{{commit}}")
    current = repo.text("ls-remote", remote, ref).partition("\t")[0]
    if current == target:
        return f"{BRANCH} is already at {tag_name} ({target})."

    lease: list[str] = []
    if not current:
        done = f"Created {BRANCH} at {tag_name} ({target})."
    else:
        repo.run("fetch", "--no-tags", "--quiet", remote, current)
        done = f"Moved {BRANCH} from {current} to {tag_name} ({target})."
        if repo.run("merge-base", "--is-ancestor", current, target, ok=(0, 1)).returncode != 0:
            lost = missing(repo, target, current)
            if lost:
                behind = repo.run("merge-base", "--is-ancestor", target, current, ok=(0, 1)).returncode == 0
                raise Stop(report(repo, tag_name, behind, lost))
            own = repo.lines("log", "--reverse", "--format=%h %s", f"{target}..{current}")
            done += "\nThe tag has the changes of these commits of the branch:"
            done += "".join(f"\n  {line}" for line in own)
            lease = [f"--force-with-lease={ref}:{current}"]
    before_push()
    repo.run("push", *lease, remote, f"{target}:{ref}")
    return done


# ── Self-test ────────────────────────────────────────────────────────────────

PAGE = "".join(f"Line {i} of the page.\n" for i in range(1, 41))


class Scratch:
    """A clone with a bare remote. `main` is the product, `BRANCH` the site."""

    def __init__(self, root: str):
        self.remote = os.path.join(root, "remote.git")
        self.path = os.path.join(root, "clone")
        subprocess.run(["git", "init", "-q", "--bare", self.remote], check=True)
        subprocess.run(["git", "init", "-q", "-b", "main", self.path], check=True)
        self.repo = Repo(self.path)
        for key, value in (("user.name", "Test"), ("user.email", "test@example.com"),
                           ("commit.gpgsign", "false"), ("core.autocrlf", "false"),
                           ("core.hooksPath", os.path.join(root, "no-hooks"))):
            self.repo.run("config", key, value)
        self.repo.run("remote", "add", "origin", self.remote)
        self.commit("Start", {"page.md": PAGE, "other.md": "Other.\n"})
        self.repo.run("push", "-q", "origin", f"HEAD:refs/heads/{BRANCH}")
        self.repo.run("branch", "live")

    def commit(self, title: str, files: dict[str, str | bytes | None], on: str = "main") -> str:
        if self.repo.text("symbolic-ref", "--short", "HEAD") != on:
            self.repo.run("checkout", "-q", on)
        for name, body in files.items():
            path = Path(self.path, name)
            if body is None:
                path.unlink()
                continue
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(body if isinstance(body, bytes) else body.encode())
        self.repo.run("add", "-A")
        self.repo.run("commit", "-q", "--allow-empty", "-m", title)
        return self.repo.text("rev-parse", "HEAD")

    def live(self, title: str, files: dict[str, str | bytes | None]) -> str:
        """A commit on the site's branch, pushed as a person pushes it."""
        sha = self.commit(title, files, on="live")
        self.repo.run("push", "-q", "origin", f"live:refs/heads/{BRANCH}")
        return sha

    def tag(self, name: str = "v2") -> str:
        self.repo.run("checkout", "-q", "main")
        self.repo.run("tag", name)
        return self.repo.text("rev-parse", "HEAD")

    def at(self) -> str:
        return self.repo.text("ls-remote", "origin", f"refs/heads/{BRANCH}").partition("\t")[0]


def line(text: str, n: int, new: str) -> str:
    rows = text.splitlines(keepends=True)
    rows[n - 1] = new + "\n"
    return "".join(rows)


def self_test() -> int:
    failures: list[str] = []

    def case(name: str, build: Callable[[Scratch], object], moves: bool, *says: str) -> None:
        with tempfile.TemporaryDirectory() as root:
            s = Scratch(root)
            build(s)
            target = s.tag()
            before = s.at()
            try:
                text, moved = move(s.repo, "v2"), True
            except Stop as stop:
                text, moved = str(stop), False
            problems = []
            if moved != moves:
                problems.append("moved" if moved else "did not move")
            if s.at() != (target if moves else before):
                problems.append(f"the branch is at {s.at()[:10]}")
            problems += [f"no {want!r} in the output" for want in says if want not in text]
            if problems:
                failures.append(f"{name}: {'; '.join(problems)}\n{text}")

    fix = line(PAGE, 20, "Line 20, corrected.")

    case("a tag ahead of the branch is a fast-forward",
         lambda s: s.commit("Work", {"page.md": fix}), True, "Moved docs/stable")

    def same_with_other_work(s: Scratch) -> None:
        s.live("Fix (live)", {"page.md": fix})
        other = line(line(PAGE, 17, "Line 17, new."), 36, "Line 36, new.")
        s.commit("Other work", {"page.md": other, "new.md": "New.\n"})
        s.commit("Fix (main)", {"page.md": line(other, 20, "Line 20, corrected.")})
    case("the fix came through main, beside other work", same_with_other_work, True, "Fix (live)")

    def refined(s: Scratch) -> None:
        s.live("Fix (live)", {"page.md": fix})
        s.commit("Fix (main)", {"page.md": fix})
        s.commit("Refine", {"page.md": line(PAGE, 20, "Line 20, better still.")})
    case("main edited the same line again after the fix", refined, True, "Fix (live)")

    def refined_context(s: Scratch) -> None:
        s.live("Fix (live)", {"page.md": fix})
        ahead = line(PAGE, 36, "Line 36, new.")
        s.commit("Other work", {"page.md": ahead})
        s.commit("Fix (main)", {"page.md": line(ahead, 20, "Line 20, corrected.")})
        s.commit("Refine", {"page.md": line(ahead, 20, "Line 20, better still.")})
    case("the same change in a file that differs elsewhere, edited again", refined_context, True)

    def refined_beside_other_work(s: Scratch) -> None:
        # The surrounding lines differ, so the two fixes are different patches.
        s.live("Fix (live)", {"page.md": line(fix, 30, "Line 30, corrected.")})
        ahead = line(PAGE, 32, "Line 32, new.")
        s.commit("Other work", {"page.md": ahead})
        s.commit("Fix (main)", {"page.md": line(line(ahead, 20, "Line 20, corrected."), 30, "Line 30, corrected.")})
        s.commit("Refine", {"page.md": line(line(ahead, 20, "Line 20, better still."), 30, "Line 30, corrected.")})
    case("the fix has other lines around it on main, and was edited again", refined_beside_other_work, True)

    def in_turn(s: Scratch) -> None:
        # No commit of main has both changes as the branch has them.
        s.live("One", {"page.md": fix})
        s.live("Two", {"page.md": line(fix, 35, "Line 35, corrected.")})
        s.commit("One (main)", {"page.md": fix})
        s.commit("Refine", {"page.md": line(PAGE, 20, "Line 20, better still.")})
        s.commit("Two (main)", {"page.md": line(line(PAGE, 20, "Line 20, better still."), 35, "Line 35, corrected.")})
    case("main had the two changes one after the other", in_turn, True)

    def cut(s: Scratch) -> None:
        s.live("Fix (live)", {"page.md": fix})
        rows = PAGE.splitlines(keepends=True)
        s.commit("Remove the section", {"page.md": "".join(rows[:15] + rows[25:])})
    case("main removed the lines the branch corrected", cut, False, "Fix (live)")

    def squashed(s: Scratch) -> None:
        s.live("One", {"page.md": line(PAGE, 5, "Line 5, corrected.")})
        both = line(line(PAGE, 5, "Line 5, corrected."), 30, "Line 30, corrected.")
        s.live("Two", {"page.md": both})
        s.commit("Both", {"page.md": both})
        s.commit("Refine", {"page.md": line(both, 5, "Line 5, better still.")})
    case("two commits are one on main, edited again", squashed, True, "One", "Two")

    def corrected_twice(s: Scratch) -> None:
        # main never had the first wording, only the final one.
        s.live("First wording", {"page.md": line(PAGE, 20, "Line 20, first wording.")})
        s.live("Final wording", {"page.md": fix})
        s.commit("Fix (main)", {"page.md": fix})
        s.commit("Refine", {"page.md": line(PAGE, 20, "Line 20, better still.")})
    case("the branch corrected a line twice, main once", corrected_twice, True)

    case("a fix that main does not have",
         lambda s: (s.commit("Work", {"other.md": "More.\n"}), s.live("Only live", {"page.md": fix})),
         False, "Only live", "page.md", "Nothing moved")

    def one_of_two(s: Scratch) -> None:
        s.live("On both", {"page.md": fix})
        s.live("Only live", {"other.md": "Other, corrected.\n"})
        s.commit("Main", {"page.md": fix})
    with tempfile.TemporaryDirectory() as root:
        s = Scratch(root)
        one_of_two(s)
        s.tag()
        try:
            text = move(s.repo, "v2")
        except Stop as stop:
            text = str(stop)
        if "Only live" not in text or "On both" in text:
            failures.append(f"only the missing commit is listed:\n{text}")

    def missing_and_refined(s: Scratch) -> None:
        s.live("On both", {"page.md": fix})
        s.live("Only live", {"page.md": line(fix, 35, "Line 35, live only.")})
        s.commit("Main", {"page.md": fix})
        s.commit("Refine", {"page.md": line(PAGE, 20, "Line 20, better still.")})
    case("one of two changes to a file is missing", missing_and_refined, False, "Only live")

    case("the same words with other whitespace",
         lambda s: (s.live("Indent", {"page.md": line(PAGE, 20, "  - item")}),
                    s.commit("Main", {"page.md": line(PAGE, 20, "- item")})),
         False, "Indent")

    def undone(s: Scratch) -> None:
        s.live("Fix (live)", {"page.md": fix})
        s.commit("Fix (main)", {"page.md": fix})
        s.commit("Undo", {"page.md": PAGE})
    case("main took the change back", undone, False, "Fix (live)")

    def one_undone(s: Scratch) -> None:
        both = line(fix, 35, "Line 35, corrected.")
        s.live("Kept", {"page.md": fix})
        s.live("Taken back", {"page.md": both})
        s.commit("Both (main)", {"page.md": both})
        s.commit("Undo one, refine the other", {"page.md": line(PAGE, 20, "Line 20, better still.")})
    case("main took one of two changes back", one_undone, False, "Taken back")

    def tag_behind(s: Scratch) -> None:
        s.live("Later", {"page.md": fix})
    case("a tag behind the branch", tag_behind, False, "Later", "changes made after it")

    case("a commit and its reversal on the branch",
         lambda s: (s.live("Try", {"page.md": fix}), s.live("Undo", {"page.md": PAGE}),
                    s.commit("Work", {"other.md": "More.\n"})), True)

    case("another picture",
         lambda s: (s.live("Picture", {"a.png": b"\0one"}), s.commit("Main", {"a.png": b"\0two"})),
         False, "a.png")
    case("the same picture, replaced later",
         lambda s: (s.live("Picture", {"a.png": b"\0one"}), s.commit("Main", {"a.png": b"\0one"}),
                    s.commit("Newer", {"a.png": b"\0two"})), True)

    def binary_conflict(s: Scratch) -> None:
        # The merge keeps the tag's copy of a binary file in conflict.
        s.commit("Add", {"a.png": b"\0zero"})
        s.repo.run("checkout", "-q", "live")
        s.repo.run("merge", "-q", "--ff-only", "main")
        s.live("Picture", {"a.png": b"\0one"})
        s.commit("Main", {"a.png": b"\0two"})
    case("a conflict in a picture", binary_conflict, False, "Picture", "a.png")

    def deleted(s: Scratch) -> None:
        s.live("Remove", {"other.md": None})
        s.commit("Main", {"other.md": "Other, longer.\n"})
    case("a file the branch deleted and the tag has", deleted, False, "Remove", "other.md")

    def mode(s: Scratch) -> None:
        s.repo.run("checkout", "-q", "live")
        os.chmod(os.path.join(s.path, "other.md"), 0o755)
        s.live("Executable", {})
        s.commit("Main", {"other.md": "Other, longer.\n"})
    case("a file mode the tag lacks", mode, False, "Executable", "other.md")

    def mode_beside_text(s: Scratch) -> None:
        s.repo.run("checkout", "-q", "live")
        os.chmod(os.path.join(s.path, "page.md"), 0o755)
        s.live("Text and mode", {"page.md": fix})
        s.commit("Text (main)", {"page.md": fix})
        s.commit("Refine", {"page.md": line(PAGE, 20, "Line 20, better still.")})
    case("main has the text of a change but not its file mode", mode_beside_text, False, "Text and mode")

    moved_page = {"page.md": None, "guide/page.md": PAGE}
    case("main moved the file, then fixed it",
         lambda s: (s.live("Fix (live)", {"page.md": fix}), s.commit("Move", moved_page),
                    s.commit("Fix (main)", {"guide/page.md": fix})), True)
    case("main moved the file and has no fix",
         lambda s: (s.live("Fix (live)", {"page.md": fix}), s.commit("Move", moved_page)),
         False, "Fix (live)", "page.md")
    case("main fixed the file, then moved and edited it",
         lambda s: (s.live("Fix (live)", {"page.md": fix}), s.commit("Fix (main)", {"page.md": fix}),
                    s.commit("Move", {"page.md": None, "guide/page.md": line(PAGE, 20, "Line 20, better still.")})),
         True)

    def many(s: Scratch) -> None:
        for n in range(45):
            s.live(f"Live {n}", {"other.md": f"Other {n}.\n"})
    case("a long list is cut", many, False, "Live 0", "and 5 more commits")

    def merge_on_branch(s: Scratch) -> None:
        s.commit("Work", {"other.md": "More.\n"})
        s.repo.run("checkout", "-q", "live")
        s.commit("Fix (live)", {"page.md": fix}, on="live")
        s.repo.run("merge", "-q", "--no-commit", "main")
        s.live("Merge main", {"page.md": line(fix, 3, "Line 3, in the merge.")})
        s.commit("Fix (main)", {"page.md": fix})
        s.commit("Refine", {"page.md": line(PAGE, 20, "Line 20, better still.")})
    case("an edit in a merge commit", merge_on_branch, False, "Merge main", "page.md")

    def plain_merge(s: Scratch) -> None:
        s.live("Fix (live)", {"page.md": fix})
        s.commit("Work", {"other.md": "More.\n"})
        s.repo.run("checkout", "-q", "live")
        s.repo.run("merge", "-q", "--no-commit", "main")
        s.live("Merge main", {})
        s.commit("Fix (main)", {"page.md": fix})
        s.commit("Refine", {"page.md": line(PAGE, 20, "Line 20, better still.")})
    case("main merged into the branch", plain_merge, True)

    # The branch does not exist yet, and a second run finds nothing to do.
    with tempfile.TemporaryDirectory() as root:
        s = Scratch(root)
        s.repo.run("push", "-q", "origin", f":refs/heads/{BRANCH}")
        target = s.tag()
        if "Created" not in move(s.repo, "v2") or s.at() != target:
            failures.append("the branch is created at the tag")
        if "already" not in move(s.repo, "v2") or s.at() != target:
            failures.append("a second run changes nothing")

    # A commit pushed between the check and the move stays on the branch.
    with tempfile.TemporaryDirectory() as root:
        s = Scratch(root)
        s.live("Fix (live)", {"page.md": fix})
        s.commit("Fix (main)", {"page.md": fix})
        s.tag()
        late: list[str] = []
        try:
            move(s.repo, "v2", before_push=lambda: late.append(s.live("Late", {"other.md": "Late.\n"})))
            failures.append("a move over a commit pushed in the meantime")
        except Stop as stop:
            if "stale info" not in str(stop) or s.at() != late[0]:
                failures.append(f"the late commit stays on the branch:\n{stop}")

    # Two runs for two tags of one commit: when the other run has moved the
    # branch, git has nothing to push and the lease does not apply.
    with tempfile.TemporaryDirectory() as root:
        s = Scratch(root)
        s.live("Fix (live)", {"page.md": fix})
        s.commit("Fix (main)", {"page.md": fix})
        target = s.tag()
        try:
            move(s.repo, "v2", before_push=lambda: s.repo.run(
                "push", "-q", "--force", "origin", f"{target}:refs/heads/{BRANCH}"))
        except Stop as stop:
            failures.append(f"another run moved the branch to the same commit:\n{stop}")
        if s.at() != target:
            failures.append("the branch stays where the other run put it")

    for f in failures:
        print(f"FAIL {f}", file=sys.stderr)
    if failures:
        return 1
    print("move-docs-stable: self-test passed")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--tag", help="the tag of the final release, e.g. v1.2.0 or bowrain-v1.2.0")
    parser.add_argument("--remote", default="origin")
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    if args.self_test:
        return self_test()
    if not args.tag:
        parser.error("--tag is required")
    try:
        print(move(Repo(), args.tag, args.remote))
    except Stop as stop:
        first, _, rest = str(stop).partition("\n")
        print(f"::error::{first}")
        if rest:
            print(rest)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
