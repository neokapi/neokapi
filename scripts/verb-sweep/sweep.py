# /// script
# requires-python = ">=3.11,<3.14"
# dependencies = [
#   "spacy==3.8.14",
#   "click<8.2",
#   "pyyaml==6.0.3",
#   "en-core-web-md @ https://github.com/explosion/spacy-models/releases/download/en_core_web_md-3.8.0/en_core_web_md-3.8.0-py3-none-any.whl",
# ]
# ///
"""List the verbs that have a thing as their subject and that nobody has judged.

kapi's plain-wording check (core/check/wording.go) finds the verbs on its list:
"the file says". It cannot find a verb that nobody thought of. This sweep reads
the English texts of the repository with a sentence parser, takes the subject of
each verb, and prints every verb with a thing as its subject that verbs.yaml
does not hold, with examples.

Judge each one and add it to verbs.yaml: under `things` when it fits a file or a
program, or under `people` when it fits only a person. A verb under `people`
also goes into core/check/wording.go. The sweep reports and decides nothing: a
parser misreads some sentences, and whether "two programs share a cache" is fine
is a question of style.

It runs before a release (RELEASE.md), on a developer's machine and not in CI.
The parser and its model are downloaded by uv on the first run (about 200 MB)
and are no part of kapi.

    make verb-sweep
    make verb-sweep ARGS="--show travel,live"   every use of these verbs
"""

import argparse
import collections
import html
import json
import re
import subprocess
import sys
from pathlib import Path

import spacy
import yaml

ROOT = Path(__file__).resolve().parents[2]
JUDGED = Path(__file__).with_name("verbs.yaml")

# Words for people, agents and groups of people. The parser's own names of
# persons ("Ada") are left out too.
PEOPLE = set(
    """agent assistant reviewer translator user reader author team member person people owner admin
    administrator developer company organization proposer approver editor colleague contributor maintainer
    viewer writer customer founder visitor issuer manager somebody someone anyone anybody everyone everybody
    nobody claude codex client human operator teacher student expert teammate speaker""".split()
)

# What is read, by the kind a reader of the report knows it as.
SOURCES = [
    ("architecture and notes", r"web/docs/contribute/.*\.mdx?"),
    ("neokapi docs", r"web/docs/.*\.mdx?"),
    ("Bowrain docs", r"bowrain/web/docs/docs/.*\.mdx?"),
    ("READMEs", r"(bowrain/)?README\.md"),
    ("video scripts", r"harness/demos/(?!_retired/)[^/]+/demo\.yaml"),
    ("command help", r"host/i18n/commands\.json"),
    ("site pages", r"(web|bowrain/web/docs|bowrain/web/landing)/src/(?!.*test).*\.tsx"),
]


def clean(text):
    text = re.sub(r"!\[[^\]]*\]\([^)]*\)", "", text)
    text = re.sub(r"\[([^\]]+)\]\([^)]*\)", r"\1", text)
    text = re.sub(r"`[^`\n]+`", "CODE", text)
    text = re.sub(r"\{#[^}]*\}", "", text)
    text = re.sub(r"<[^>\n]+>", " ", text)
    text = re.sub(r"\{=?m?\d+\}|\{/?\w+\}", "CODE", text)
    text = re.sub(r"[*_]{1,3}(?=\S)|(?<=\S)[*_]{1,3}", "", text)
    return re.sub(r"\s+", " ", html.unescape(text)).strip()


def markdown_texts(source):
    front = re.match(r"---\n(.*?)\n---\n", source, re.S)
    if front:
        for line in re.findall(r"^description:\s*(.+)$", front[1], re.M):
            yield line.strip("\"'")
        source = source[front.end() :]
    source = re.sub(r"```.*?```", "\n\n", source, flags=re.S)
    source = re.sub(r"^(import|export) .*$", "", source, flags=re.M)
    for part in re.split(r"\n\s*\n|\n(?=\s*(?:[-*]|\d+\.) )|\n(?=\|)|\n(?=#)", source):
        if re.match(r"\s*\|[\s:|-]+$", part):
            continue
        if part.lstrip().startswith("|"):
            yield from part.strip().strip("|").split("|")
        else:
            yield re.sub(r"^\s*(?:[-*]|\d+\.|#+|>|:::\w*)\s*", "", part)


def script_texts(source):
    source = re.sub(r"/\*.*?\*/", "", source, flags=re.S)
    source = re.sub(r"(?m)(^|\s)//.*$", "", source)
    for text in re.findall(r'"((?:[^"\\\n]|\\.){20,})"', source):
        # A class list is a string too, and has no sentence in it.
        if re.search(r"[a-z]{2,} [a-z]{2,}", text) and not re.search(r"\b(flex|grid|text-\w+|border|px-\d)\b", text):
            yield text.replace('\\"', '"')
    yield from re.findall(r">\s*([A-Z][^<>{}]{20,}?)\s*<", source)


def strings(value):
    if isinstance(value, dict):
        for v in value.values():
            yield from strings(v)
    elif isinstance(value, list):
        for v in value:
            yield from strings(v)
    elif isinstance(value, str):
        yield from re.split(r"\n\s*\n", value)


def texts():
    """Yield (kind, file, text) for each English text, each text once."""
    files = subprocess.run(["git", "ls-files"], cwd=ROOT, capture_output=True, text=True, check=True).stdout.splitlines()
    catalogs = [str(p.relative_to(ROOT)) for d in ("apps", "bowrain") for p in (ROOT / d).glob("**/i18n/**/*.kbf.json") if "node_modules" not in p.parts]
    if not catalogs:
        print("The app texts are left out: run `make l10n-extract` first to read them too.", file=sys.stderr)
    seen = set()
    for file in files + catalogs:
        kind = "app texts" if file.endswith(".kbf.json") else next((k for k, p in SOURCES if re.fullmatch(p, file)), None)
        path = ROOT / file
        if kind is None or not path.is_file() or "testdata" in file:
            continue
        source = path.read_text(encoding="utf-8")
        if kind == "app texts":
            found = (
                "".join(run.get("text", "CODE") for run in block["editions"][""]["runs"])
                for document in json.loads(source).get("documents", [])
                for block in document["blocks"]
            )
        elif file.endswith((".md", ".mdx")):
            found = markdown_texts(source)
        elif file.endswith(".tsx"):
            found = script_texts(source)
        else:
            found = strings(json.loads(source) if file.endswith(".json") else yaml.safe_load(source))
        for text in found:
            text = clean(text)
            if len(text.split()) >= 3 and text not in seen:
                seen.add(text)
                yield kind, file, text


def is_thing(token):
    return token.pos_ != "PRON" and token.lemma_.lower() not in PEOPLE and token.ent_type_ != "PERSON"


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--show", default="", help="print every use of these verbs, separated by commas")
    parser.add_argument("--all", action="store_true", help="print every verb with its number of uses")
    args = parser.parse_args()

    judged = yaml.safe_load(JUDGED.read_text()) if JUDGED.exists() else {}
    known = {verb for group in judged.values() for verb in group.split()}

    nlp = spacy.load("en_core_web_md")
    uses = collections.defaultdict(list)
    count = 0
    for doc, (kind, file) in nlp.pipe(((t, (k, f)) for k, f, t in texts()), as_tuples=True, batch_size=256, n_process=4):
        count += 1
        for token in doc:
            verb = token.head
            if token.dep_ == "nsubj" and verb.pos_ == "VERB" and token.i < verb.i and verb.is_alpha and is_thing(token):
                start = max(0, token.idx - 30)
                uses[verb.lemma_.lower()].append((kind, file, doc.text[start : verb.idx + 60]))

    print(f"{count} texts, {len(uses)} verbs with a thing as their subject")
    if args.all:
        print(" ".join(f"{v}:{len(u)}" for v, u in sorted(uses.items(), key=lambda x: (-len(x[1]), x[0]))))
        return
    show = [v for v in args.show.split(",") if v] or sorted(set(uses) - known, key=lambda v: (-len(uses[v]), v))
    for verb in show:
        print(f"\n{verb} ({len(uses[verb])})")
        for kind, file, text in uses[verb] if args.show else uses[verb][:4]:
            print(f"  [{kind}] {file}\n      …{text}…")
    if args.show:
        return
    if show:
        print(f"\nTo judge: {len(show)}. Add each to {JUDGED.relative_to(ROOT)}.")
    else:
        print("Every verb is judged.")


if __name__ == "__main__":
    main()
