#!/usr/bin/env python3
"""Guard: a manifest or title that says what a product is uses its approved line.

packaging/product-lines.json holds one line each for neokapi, kapi and Bowrain.
Both documentation sites read their taglines from it. A package manifest, an
installer's metadata, a cask, an email header or a page title cannot read a
file, so each holds a copy, and nothing else compares the copies.

SURFACES lists the places that say what a product is. For each one the guard
reads the field a user sees and requires the product's line in it. Case, line
wrapping, Markdown emphasis and the closing full stop are ignored: a Homebrew
desc may not end in a full stop, and a sentence may go on after the line. A
listed file that is gone, or that no longer has the field, fails too, so a move
cannot take a place out of the check. A row with a wildcard also covers a file
added beside the others.

A page title may be the product's name alone, with a note in parentheses, or
followed by a colon and the line.

A package that holds one part of a product, such as a client library or a
speech plugin, describes that part and has no row here. Nor has the mobile
app's package.json: Expo hashes its description into the runtime version, so a
new description would stop installed apps from taking updates.

  --self-test   prove the readers on fixtures, then replace the line in each
                place this repository lists and require a finding for each
"""

from __future__ import annotations

import fnmatch
import json
import re
import subprocess
import sys
from pathlib import Path
from typing import Callable, NamedTuple

ROOT = Path(__file__).resolve().parent.parent
LINES_FILE = "packaging/product-lines.json"
PRODUCTS = ("neokapi", "kapi", "bowrain")

# A reader takes a file's text and gives the values of the field a user sees.
Reader = Callable[[str], list[str]]


class Surface(NamedTuple):
    product: str
    path: str
    field: str
    read: Reader


def pattern(regex: str) -> Reader:
    compiled = re.compile(regex, re.MULTILINE | re.DOTALL)
    return lambda text: [m.group(1) for m in compiled.finditer(text)]


def json_at(*path: str) -> Reader:
    """Values at a key path. "*" steps into every element of a list or object."""

    def read(text: str) -> list[str]:
        nodes = [json.loads(text)]
        for key in path:
            following = []
            for node in nodes:
                if key == "*":
                    following += node.values() if isinstance(node, dict) else node
                elif key in node:
                    following.append(node[key])
            nodes = following
        return nodes

    return read


def whole(text: str) -> list[str]:
    return [text]


def info_plist(text: str) -> list[str]:
    return pattern(r"<key>CFBundleGetInfoString</key>\s*<string>(.*?)</string>")(text)


def formula_desc(section: str) -> Reader:
    """The first desc after a formula's section marker in the generator."""

    def read(text: str) -> list[str]:
        _, found, rest = text.partition(f"# ---- {section} ----\n")
        return pattern(r"^\s*echo '\s*desc \"([^\"]*)\"'$")(rest)[:1] if found else []

    return read


CASK_DESC = pattern(r"^\s+desc \"([^\"]*)\"$")
IMAGE_DESC = pattern(r"^\s*org\.opencontainers\.image\.description=([^\n]*)$")
YAML_TEXT = r":[ \t]*(?:\|[ \t]*\n((?:[ \t]+[^\n]*\n|\n)+)|\"([^\"\n]*)\"|([^\n]+))"


def yaml_text(key: str) -> Reader:
    """A block scalar, a quoted scalar or a plain one."""
    compiled = re.compile(rf"^[ \t]*{key}{YAML_TEXT}", re.MULTILINE)
    return lambda text: [next(g for g in m.groups() if g is not None) for m in compiled.finditer(text)]


SITE_TAGLINE = pattern(r"^\s*tagline: ([^\n]*),$")
TITLE = pattern(r"<title>(.*?)</title>")

SURFACES = [
    # The two documentation sites and the pages a machine reads.
    Surface("neokapi", "web/docusaurus.config.ts", "tagline", SITE_TAGLINE),
    Surface("bowrain", "bowrain/web/docs/docusaurus.config.ts", "tagline", SITE_TAGLINE),
    Surface("neokapi", "web/static/llms.txt", "text", whole),
    Surface("kapi", "web/static/llms.txt", "text", whole),
    # READMEs.
    Surface("neokapi", "README.md", "text", whole),
    Surface("kapi", "README.md", "text", whole),
    Surface("bowrain", "README.md", "text", whole),
    Surface("bowrain", "bowrain/README.md", "text", whole),
    Surface("neokapi", "packages/engine/README.md", "text", whole),
    # The command line.
    Surface("kapi", "cli/kapicmds.go", "KapiRootShort", pattern(r"KapiRootShort\s*=\s*\"([^\"]*)\"")),
    Surface("kapi", "cli/kapicmds.go", "KapiRootLong", pattern(r"KapiRootLong\s*=\s*`([^`]*)`")),
    # Packages: Linux, Homebrew, the container image, npm.
    Surface("kapi", "packaging/nfpm.yaml", "description", yaml_text("description")),
    Surface("kapi", "scripts/gen-brew-formula.sh", "kapi-cli desc", formula_desc("kapi-cli")),
    Surface("bowrain", "scripts/gen-brew-formula.sh", "bowrain-cli desc", formula_desc("bowrain-cli")),
    Surface("kapi", ".github/workflows/release.yml", "cask desc", CASK_DESC),
    Surface("kapi", ".github/workflows/release.yml", "image description", IMAGE_DESC),
    Surface("neokapi", "packages/engine/package.json", "description", json_at("description")),
    # Plugins.
    Surface("bowrain", "bowrain/plugin/cmd/kapi-bowrain/manifest.json", "description", json_at("description")),
    Surface(
        "neokapi",
        "packages/kapi-claude-plugin/.claude-plugin/marketplace.json",
        "metadata.description",
        json_at("metadata", "description"),
    ),
    Surface(
        "kapi",
        "packages/kapi-claude-plugin/.claude-plugin/marketplace.json",
        "plugins.*.description",
        json_at("plugins", "*", "description"),
    ),
    Surface(
        "kapi",
        "packages/kapi-claude-plugin/plugins/kapi/.claude-plugin/plugin.json",
        "description",
        json_at("description"),
    ),
    # The desktop apps: what the bundle, the installer and the file properties say.
    Surface("kapi", "apps/*/build/config.yml", "description", yaml_text("description")),
    Surface("kapi", "apps/*/build/config.yml", "comments", yaml_text("comments")),
    Surface("kapi", "apps/*/build/windows/info.json", "Comments", json_at("info", "*", "Comments")),
    Surface("kapi", "apps/*/build/darwin/Info*.plist", "CFBundleGetInfoString", info_plist),
    Surface("bowrain", "bowrain/apps/*/build/config.yml", "description", yaml_text("description")),
    Surface("bowrain", "bowrain/apps/*/build/config.yml", "comments", yaml_text("comments")),
    Surface("bowrain", "bowrain/apps/*/build/windows/info.json", "Comments", json_at("info", "*", "Comments")),
    Surface("bowrain", "bowrain/apps/*/build/darwin/Info*.plist", "CFBundleGetInfoString", info_plist),
    # Bowrain's front page: the browser tab and the title of a shared link.
    Surface("bowrain", "bowrain/web/landing/index.html", "title", TITLE),
    Surface(
        "bowrain",
        "bowrain/web/landing/index.html",
        "og:title",
        pattern(r'property="og:title"\s+content="([^"]*)"'),
    ),
    Surface("bowrain", "bowrain/apps/*/build/linux/nfpm/nfpm.yaml", "description", yaml_text("description")),
    Surface("bowrain", "bowrain/apps/*/build/linux/Taskfile.yml", "COMMENT", yaml_text("COMMENT")),
    Surface("bowrain", ".github/workflows/release-bowrain.yml", "cask desc", CASK_DESC),
    # The header of every email.
    Surface(
        "bowrain", "bowrain/emails/src/*.tsx", "header tagline", pattern(r"<Text style=\{tagline\}>(.*?)</Text>")
    ),
    Surface("bowrain", "bowrain/mailer/templates/*.html", "rendered email", whole),
]

# Page titles have a rule of their own: the name alone is a title.
TITLES = [
    ("kapi", "apps/*/frontend/*.html", ("Kapi Desktop", "Kapi")),
    ("bowrain", "bowrain/apps/*/index.html", ("Bowrain Control Plane", "Bowrain")),
    ("bowrain", "bowrain/apps/*/frontend/*.html", ("Bowrain",)),
]


def plain(text: str) -> str:
    """The text as a reader sees it, for comparison."""
    return re.sub(r"\s+", " ", text.replace("**", "")).strip().casefold()


class Tree:
    """The repository's files. An override stands in for a file's content."""

    def __init__(self, files: dict[str, str] | None = None, override: dict[str, str] | None = None):
        self.files = files
        self.override = override or {}
        if files is None:
            listed = subprocess.run(
                ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"],
                cwd=ROOT,
                check=True,
                capture_output=True,
                text=True,
            ).stdout.split("\0")
            self.names = sorted({n for n in listed if n and (ROOT / n).is_file()})
        else:
            self.names = sorted(files)

    def match(self, path: str) -> list[str]:
        if "*" not in path:
            return [path] if path in self.names else []
        # A wildcard stays within one directory level, as a shell glob does.
        depth = path.count("/")
        return [n for n in self.names if n.count("/") == depth and fnmatch.fnmatchcase(n, path)]

    def read(self, name: str) -> str:
        if name in self.override:
            return self.override[name]
        if self.files is not None:
            return self.files[name]
        return (ROOT / name).read_text(encoding="utf-8")


def load_lines(tree: Tree) -> dict[str, str]:
    lines = json.loads(tree.read(LINES_FILE))
    if sorted(lines) != sorted(PRODUCTS):
        sys.exit(f"check-product-lines: {LINES_FILE} must hold {', '.join(PRODUCTS)}; got {', '.join(lines)}")
    return {product: lines[product]["line"] for product in PRODUCTS}


def resolve(value: str) -> str:
    """A site config that reads the lines file names the product it takes."""
    m = re.fullmatch(r"productLines\.(\w+)\.line", value.strip())
    return f"\0{m.group(1)}" if m else value


def findings(tree: Tree, surfaces: list[Surface], titles: list) -> list[str]:
    lines = load_lines(tree)
    out = []
    for surface in surfaces:
        names = tree.match(surface.path)
        if not names:
            out.append(f"{surface.path}: no such file. Point the row in {Path(__file__).name} at its new place.")
            continue
        want = plain(lines[surface.product]).rstrip(".")
        read = 0
        for name in names:
            for value in surface.read(tree.read(name)):
                read += 1
                value = resolve(value)
                if value == f"\0{surface.product}" or want in plain(value):
                    continue
                shown = "" if surface.read is whole else f": {plain(value)[:90]!r}"
                out.append(f"{name}: {surface.field} does not hold {surface.product}'s line{shown}")
        if not read:
            out.append(f"{surface.path}: no {surface.field} found")
    for product, path, known in titles:
        names = tree.match(path)
        if not names:
            out.append(f"{path}: no such file. Point the row in {Path(__file__).name} at its new place.")
        line = re.escape(lines[product].rstrip("."))
        allowed = re.compile(rf"(?:{'|'.join(map(re.escape, known))})(?: \([^)]*\))?(?:: {line}\.?)?")
        for name in names:
            for title in TITLE(tree.read(name)):
                if not allowed.fullmatch(title.strip()):
                    out.append(f"{name}: title is neither the name nor the name and {product}'s line: {title!r}")
    return out


def self_test() -> int:
    lines = {
        "neokapi": {"line": "The engine for tests"},
        "kapi": {"line": "tests on your machine"},
        "bowrain": {"line": "Your tests, in order."},
    }
    failed = []

    def case(name: str, files: dict[str, str], surfaces: list[Surface], titles: list, want: int) -> None:
        tree = Tree({LINES_FILE: json.dumps(lines), **files})
        got = findings(tree, surfaces, titles)
        if len(got) != want:
            failed.append(f"{name}: want {want} findings, got {len(got)}: {got}")

    row = Surface("kapi", "pkg/nfpm.yaml", "description", yaml_text("description"))
    case("a block scalar that wraps", {"pkg/nfpm.yaml": "description: |\n  Tests on\n  your machine.\n"}, [row], [], 0)
    case("a quoted scalar", {"pkg/nfpm.yaml": 'description: "tests on your machine"\n'}, [row], [], 0)
    case("another description", {"pkg/nfpm.yaml": 'description: "A content workbench"\n'}, [row], [], 1)
    case("a field that is gone", {"pkg/nfpm.yaml": "name: kapi\n"}, [row], [], 1)
    case("a file that is gone", {}, [row], [], 1)

    row = Surface("bowrain", "mail/*.tsx", "header", pattern(r"<b>(.*?)</b>"))
    good, bad = "<b>Your tests, in order.</b>", "<b>The test platform</b>"
    case("a wildcard covers every file", {"mail/a.tsx": good, "mail/b.tsx": bad}, [row], [], 1)
    case("a wildcard stays in its directory", {"mail/a.tsx": good, "mail/old/b.tsx": bad}, [row], [], 0)

    row = Surface("neokapi", "site.ts", "tagline", SITE_TAGLINE)
    case("a site that reads the file", {"site.ts": "  tagline: productLines.neokapi.line,\n"}, [row], [], 0)
    case("a site that takes another product", {"site.ts": "  tagline: productLines.kapi.line,\n"}, [row], [], 1)

    rows = [("bowrain", "app/*.html", ("Bowrain",))]
    for title, want in (
        ("Bowrain", 0),
        ("Bowrain (recording)", 0),
        ("Bowrain: Your tests, in order.", 0),
        ("Bowrain - Test Workbench", 1),
        ("Bowrain: the test platform", 1),
    ):
        case(f"the title {title!r}", {"app/index.html": f"<title>{title}</title>"}, [], rows, want)

    # Each place this repository lists must be able to fail.
    tree = Tree()
    approved = load_lines(tree)
    places = 0
    for surface in SURFACES:
        words = [re.escape(w) for w in approved[surface.product].rstrip(".").split()]
        line = re.compile(r"\s+".join(words) + rf"|productLines\.{surface.product}\.line", re.IGNORECASE)
        for name in tree.match(surface.path):
            if not surface.read(tree.read(name)):
                continue
            places += 1
            changed = Tree.__new__(Tree)
            changed.files, changed.names = None, tree.names
            changed.override = {name: line.sub("another line", tree.read(name))}
            if not any(f.startswith(f"{name}: {surface.field}") for f in findings(changed, [surface], [])):
                failed.append(f"{name}: a changed {surface.field} was not reported")

    if failed:
        print("check-product-lines self-test failed:", file=sys.stderr)
        for f in failed:
            print(f"  {f}", file=sys.stderr)
        return 1
    print(f"✓ self-test: the readers hold on fixtures, and a changed line is reported in each of {places} places")
    return 0


def main() -> int:
    if sys.argv[1:] == ["--self-test"]:
        return self_test()
    if sys.argv[1:]:
        print(__doc__, file=sys.stderr)
        return 2
    found = findings(Tree(), SURFACES, TITLES)
    if found:
        print("check-product-lines: these places describe a product in other words:", file=sys.stderr)
        for f in found:
            print(f"  {f}", file=sys.stderr)
        print(f"\nThe approved lines are in {LINES_FILE}. Use the line there; a sentence", file=sys.stderr)
        print("about the package itself may follow it. After an email template changes, run", file=sys.stderr)
        print("`make -C bowrain email-build`.", file=sys.stderr)
        return 1
    print("✓ every manifest and title that says what a product is uses its approved line")
    return 0


if __name__ == "__main__":
    sys.exit(main())
