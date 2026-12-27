/**
 * A catalog under --out holds the translations of its blocks, and an extract
 * keeps them for every text that has not changed.
 */

import { describe, expect, it, vi } from "vite-plus/test";
import { mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

import type { Edition, File } from "@neokapi/kapi-format";
import { SourceEdition, marshalFile, sourceRuns } from "@neokapi/kapi-format";

import { runExtract } from "../src/commands/extract.ts";
import { tempDir } from "./temp-dir.ts";

const TITLE = "<h1>Welcome</h1>";
const BUTTON = "<button>Get started</button>";

function write(root: string, file: string, ...elements: string[]): void {
  const path = join(root, file);
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, `<main>${elements.join("")}</main>;`);
}

async function extractIn(root: string, args: string[] = []): Promise<void> {
  const cwd = process.cwd();
  const log = vi.spyOn(console, "log").mockImplementation(() => {});
  process.chdir(root);
  try {
    await runExtract(["--src", "src/**/*.tsx", "--out", "i18n", ...args]);
  } finally {
    process.chdir(cwd);
    log.mockRestore();
  }
}

const read = (path: string) => JSON.parse(readFileSync(path, "utf8")) as File;

/** Writes a translation beside the source of every block, as kapi does. */
function translate(path: string, locale: string, mark = locale, out = path): void {
  const file = read(path);
  for (const doc of file.documents) {
    for (const block of doc.blocks) {
      const edition: Edition = {
        runs: [{ text: `${mark}:` }, ...sourceRuns(block)],
        status: "draft",
        origin: { kind: "ai", engine: "demo" },
        derived: { from: SourceEdition, rev: "r:1" },
      };
      block.editions = { ...block.editions, [locale]: edition };
    }
  }
  mkdirSync(dirname(out), { recursive: true });
  writeFileSync(out, marshalFile(file));
}

/** The languages of each text in a catalog, with the first run of each. */
function translations(path: string): Record<string, Record<string, unknown>> {
  const out: Record<string, Record<string, unknown>> = {};
  for (const block of read(path).documents.flatMap((d) => d.blocks)) {
    const { [SourceEdition]: source, ...rest } = block.editions;
    out[JSON.stringify(source.runs)] = Object.fromEntries(
      Object.entries(rest).map(([k, e]) => [k, (e.runs[0] as { text: string }).text]),
    );
  }
  return out;
}

const text = (t: string) => JSON.stringify([{ text: t }]);

describe("extract keeps the translations of a text that has not changed", () => {
  it("writes the same bytes over a translated tree whose source is the same", async () => {
    const root = tempDir("i18n-react-keep");
    write(root, "src/App.tsx", TITLE, BUTTON);
    await extractIn(root);
    const path = join(root, "i18n/src/App.kbf.json");
    translate(path, "fr");
    translate(path, "de");
    const before = readFileSync(path, "utf8");

    await extractIn(root);

    expect(readFileSync(path, "utf8")).toBe(before);
  });

  it("drops only the translations of the text that changed", async () => {
    const root = tempDir("i18n-react-keep");
    write(root, "src/App.tsx", TITLE, BUTTON);
    await extractIn(root);
    const path = join(root, "i18n/src/App.kbf.json");
    translate(path, "fr");

    write(root, "src/App.tsx", TITLE, "<button>Start now</button>");
    await extractIn(root);

    expect(translations(path)).toEqual({
      [text("Welcome")]: { fr: "fr:" },
      [text("Start now")]: {},
    });
  });

  it("keeps them when the component moves to another file", async () => {
    const root = tempDir("i18n-react-keep");
    write(root, "src/App.tsx", TITLE, BUTTON);
    await extractIn(root);
    translate(join(root, "i18n/src/App.kbf.json"), "fr");

    mkdirSync(join(root, "src/pages"));
    renameSync(join(root, "src/App.tsx"), join(root, "src/pages/Home.tsx"));
    await extractIn(root);

    expect(translations(join(root, "i18n/src/pages/Home.kbf.json"))).toEqual({
      [text("Welcome")]: { fr: "fr:" },
      [text("Get started")]: { fr: "fr:" },
    });
  });

  it("prefers the translation of the document itself, language by language", async () => {
    const root = tempDir("i18n-react-keep");
    write(root, "src/A.tsx", TITLE);
    write(root, "src/B.tsx", TITLE);
    await extractIn(root);
    translate(join(root, "i18n/src/A.kbf.json"), "fr", "A");
    translate(join(root, "i18n/src/A.kbf.json"), "de", "A");
    translate(join(root, "i18n/src/B.kbf.json"), "fr", "B");

    await extractIn(root);

    expect(translations(join(root, "i18n/src/A.kbf.json"))).toEqual({
      [text("Welcome")]: { fr: "A:", de: "A:" },
    });
    expect(translations(join(root, "i18n/src/B.kbf.json"))).toEqual({
      [text("Welcome")]: { fr: "B:", de: "A:" },
    });
  });

  it("writes nothing when it cannot read a catalog", async () => {
    const root = tempDir("i18n-react-keep");
    write(root, "src/A.tsx", TITLE);
    write(root, "src/B.tsx", TITLE);
    await extractIn(root);
    const [a, b] = ["A", "B"].map((name) => join(root, `i18n/src/${name}.kbf.json`));
    const conflict = `<<<<<<< HEAD\n${readFileSync(b!, "utf8")}`;
    writeFileSync(b!, conflict);
    write(root, "src/A.tsx", TITLE.replace("Welcome", "Hello"));
    const before = readFileSync(a!, "utf8");

    await expect(extractIn(root)).rejects.toThrow("B.kbf.json, and writing it again would lose");

    expect(readFileSync(a!, "utf8")).toBe(before);
    expect(readFileSync(b!, "utf8")).toBe(conflict);
  });

  it("leaves the source tree of a project source only", async () => {
    const root = tempDir("i18n-react-keep");
    write(root, "src/App.tsx", TITLE);
    await extractIn(root);
    const path = join(root, "i18n/src/App.kbf.json");
    const target = join(root, "i18n/fr/src/App.kbf.json");
    translate(path, "fr", "fr", target);
    const before = [path, target].map((p) => readFileSync(p, "utf8"));

    await extractIn(root);

    expect([path, target].map((p) => readFileSync(p, "utf8"))).toEqual(before);
    expect(translations(path)).toEqual({ [text("Welcome")]: {} });
  });
});
