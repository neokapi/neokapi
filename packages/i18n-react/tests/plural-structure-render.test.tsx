// @vitest-environment jsdom
/**
 * A plural message from the JSX that declares it to the strings a reader sees,
 * through each shape a translation editor writes:
 *
 *   JSX source → extract → translations as the change service stores them
 *   → compile → __tx at render time (set directly, and loaded over the wire)
 *
 * The translations are the ones the shared edition editor sends: Norwegian
 * edited a form at a time, Polish written first in its four categories,
 * Japanese in its one, a flat `{count} files` made plural in Norwegian and
 * then flattened back, and a select whose case holds a code. Each code a
 * translation holds is the source's code of the same id, as the change service
 * resolves it.
 */
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vite-plus/test";

import type { Block, Run } from "@neokapi/kapi-format";
import {
  marshalFile,
  newFile,
  projectRuns,
  sourceRuns,
  type ModelRunSpec,
} from "@neokapi/kapi-format";

import { runCompile } from "../src/commands/compile.ts";
import { extractDocument } from "../src/extract/index.ts";
import { transform } from "../src/plugin/transform.ts";
import { __tx, loadTranslations, setTranslations } from "../src/runtime/index.ts";
import { tempDir } from "./temp-dir.ts";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const FILES = `
export function Files({ count, role }) {
  return (
    <div>
      <p>
        <Plural count={count}>
          <One>One <strong>file</strong></One>
          <Other>{count} <strong>files</strong></Other>
        </Plural>
      </p>
      <span>{count} files</span>
      <h2>
        <Select value={role}>
          <Case when="admin"><em>Admin</em> view</Case>
          <Other>Guest view</Other>
        </Select>
      </h2>
    </div>
  );
}
`;

const COUNTS = [0, 1, 2, 5, 22, 1.5];

let plural: Block;
let flat: Block;
let select: Block;

/** The source's code of an id, as the change service resolves a code a translation names. */
function code(block: Block, token: string): Run {
  const found = codeRuns(sourceRuns(block)).find(([t]) => t === token);
  if (!found) throw new Error(`no ${token} in ${block.hash}`);
  return found[1];
}

/** Each code of runs, branches included, under the token placeholder text names it by. */
function codeRuns(runs: readonly Run[]): [string, Run][] {
  return projectRuns(runs, CODE_RUNS).flat();
}

const CODE_RUNS: ModelRunSpec<[string, Run][]> = {
  text: () => [],
  ph: (r) => [[`${r.ph.id}/`, r]],
  pcOpen: (r) => [[r.pcOpen.id, r]],
  pcClose: (r) => [[`/${r.pcClose.id}`, r]],
  sub: (r) => [[`sub:${r.sub.id}`, r]],
  plural: ({ plural }) => Object.values(plural.forms).flatMap((f) => codeRuns(f ?? [])),
  select: ({ select }) => Object.values(select.cases).flatMap((c) => codeRuns(c)),
  fallback: () => [],
};

/** A branch as placeholder text, its codes the source's: `<x id="2/"/> <x id="2"/>filer<x id="/2"/>`. */
function branch(block: Block, text: string): Run[] {
  const out: Run[] = [];
  let last = 0;
  for (const m of text.matchAll(/<x id="([^"]+)"\/>/g)) {
    if ((m.index ?? 0) > last) out.push({ text: text.slice(last, m.index) });
    out.push(code(block, m[1]));
    last = (m.index ?? 0) + m[0].length;
  }
  if (last < text.length) out.push({ text: text.slice(last) });
  return out;
}

function pluralOf(block: Block, forms: Record<string, string>): Run[] {
  return [
    {
      plural: {
        pivot: "count",
        forms: Object.fromEntries(Object.entries(forms).map(([f, t]) => [f, branch(block, t)])),
      },
    } as Run,
  ];
}

beforeAll(() => {
  const doc = extractDocument(FILES, { filename: "Files.tsx" })!;
  [plural, flat, select] = doc.blocks;
});

/** Compile the blocks with these translations for one language, as the runtime gets it. */
async function compiled(
  locale: string,
  targets: Map<Block, Run[]>,
): Promise<{ dict: Record<string, string>; path: string }> {
  const blocks = [plural, flat, select].map((b) => {
    const runs = targets.get(b);
    return runs ? { ...b, editions: { ...b.editions, [locale]: { runs } } } : b;
  });
  const dir = tempDir("plural-structure");
  mkdirSync(join(dir, "i18n"), { recursive: true });
  const file = newFile({
    generator: { id: "test", version: "1" },
    project: { id: "files", sourceLocale: "en" },
    documents: [{ id: "Files", documentType: "jsx", path: "Files.tsx", blocks }],
  });
  writeFileSync(join(dir, "i18n", "Files.kbf.json"), marshalFile(file));
  const out = join(dir, "out");
  const log = vi.spyOn(console, "log").mockImplementation(() => {});
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  try {
    await runCompile([join(dir, "i18n"), "--locale", locale, "--out", out]);
  } finally {
    log.mockRestore();
    warn.mockRestore();
  }
  const path = join(out, `${locale}.json`);
  return { dict: JSON.parse(readFileSync(path, "utf8")) as Record<string, string>, path };
}

function text(node: ReactNode): string {
  const container = document.createElement("div");
  const root = createRoot(container);
  act(() => root.render(<>{node}</>));
  const out = container.textContent ?? "";
  act(() => root.unmount());
  return out;
}

// The calls the build plugin writes for FILES, asserted against its output so
// the render below is the one the app makes.
function calls() {
  return {
    plural: (count: number) =>
      __tx(
        plural.hash,
        "{count, plural, one {One {=m0}file{/=m0}} other {{count} {=m2}files{/=m2}}}",
        { "=m0": <strong>file</strong>, "=m2": <strong>files</strong> },
        { count },
      ),
    flat: (count: number) => __tx(flat.hash, "{count} files", {}, { count }),
    select: (role: string) =>
      __tx(
        select.hash,
        "{role, select, admin {{=m0}Admin{/=m0} view} other {Guest view}}",
        { "=m0": <em>Admin</em> },
        { role },
      ),
  };
}

const rendered = (f: (count: number) => ReactNode) => COUNTS.map((n) => text(f(n)));

afterEach(() => setTranslations("", {}));

describe("a plural message through each shape the editor writes", () => {
  it("renders the calls the build plugin writes", () => {
    const code = transform(FILES, "Files.tsx", { mode: "runtime" })?.code ?? "";
    expect(code).toContain(`__tx("${plural.hash}", "{count, plural, one {One {=m0}file{/=m0}}`);
    expect(code).toContain(`__tx("${flat.hash}", "{count} files"`);
    expect(code).toContain(`__tx("${select.hash}", "{role, select, admin {{=m0}Admin{/=m0} view}`);
  });

  it("Norwegian, a form at a time, with the select's code", async () => {
    const { dict } = await compiled(
      "nb",
      new Map([
        [
          plural,
          pluralOf(plural, {
            one: 'Én <x id="0"/>fil<x id="/0"/>',
            other: '<x id="2/"/> <x id="2"/>filer<x id="/2"/>',
          }),
        ],
        [
          select,
          [
            {
              select: {
                pivot: "role",
                cases: {
                  admin: branch(select, '<x id="0"/>Admin<x id="/0"/>-visning'),
                  other: [{ text: "Visning for gjester" }],
                },
              },
            } as Run,
          ],
        ],
      ]),
    );
    setTranslations("nb", dict);
    const c = calls();
    expect(rendered(c.plural)).toEqual([
      "0 filer",
      "Én fil",
      "2 filer",
      "5 filer",
      "22 filer",
      "1,5 filer",
    ]);
    expect(text(c.select("admin"))).toBe("Admin-visning");
    expect(text(c.select("guest"))).toBe("Visning for gjester");
  });

  it("Polish, first written in its four categories", async () => {
    const { dict } = await compiled(
      "pl",
      new Map([
        [
          plural,
          pluralOf(plural, {
            one: 'Jeden <x id="0"/>plik<x id="/0"/>',
            few: '<x id="2/"/> <x id="2"/>pliki<x id="/2"/>',
            many: '<x id="2/"/> <x id="2"/>plików<x id="/2"/>',
            other: '<x id="2/"/> <x id="2"/>pliku<x id="/2"/>',
          }),
        ],
      ]),
    );
    setTranslations("pl", dict);
    expect(rendered(calls().plural)).toEqual([
      "0 plików",
      "Jeden plik",
      "2 pliki",
      "5 plików",
      "22 pliki",
      "1,5 pliku",
    ]);
  });

  it("Japanese, in its one category", async () => {
    const { dict } = await compiled(
      "ja",
      new Map([
        [plural, pluralOf(plural, { other: '<x id="2/"/> 個の<x id="2"/>ファイル<x id="/2"/>' })],
      ]),
    );
    setTranslations("ja", dict);
    expect(rendered(calls().plural)).toEqual([
      "0 個のファイル",
      "1 個のファイル",
      "2 個のファイル",
      "5 個のファイル",
      "22 個のファイル",
      "1.5 個のファイル",
    ]);
  });

  it("a flat message made plural in Norwegian, and flattened back", async () => {
    const made = await compiled(
      "nb",
      new Map([[flat, pluralOf(flat, { one: '<x id="1/"/> fil', other: '<x id="1/"/> filer' })]]),
    );
    expect(made.dict[flat.hash]).toBe("{count, plural, one {{count} fil} other {{count} filer}}");
    setTranslations("nb", made.dict);
    expect(rendered(calls().flat)).toEqual([
      "0 filer",
      "1 fil",
      "2 filer",
      "5 filer",
      "22 filer",
      "1,5 filer",
    ]);

    const back = await compiled("nb", new Map([[flat, branch(flat, '<x id="1/"/> filer')]]));
    setTranslations("nb", back.dict);
    expect(text(calls().flat(1))).toBe("1 filer");
  });

  it("loads the compiled catalog over the wire, as an app updated in place does", async () => {
    const { path } = await compiled(
      "pl",
      new Map([
        [
          plural,
          pluralOf(plural, {
            one: 'Jeden <x id="0"/>plik<x id="/0"/>',
            few: '<x id="2/"/> <x id="2"/>pliki<x id="/2"/>',
            many: '<x id="2/"/> <x id="2"/>plików<x id="/2"/>',
            other: '<x id="2/"/> <x id="2"/>pliku<x id="/2"/>',
          }),
        ],
      ]),
    );
    const body = readFileSync(path, "utf8");
    const fetch = vi.fn(
      async () => new Response(body, { headers: { "content-type": "application/json" } }),
    );
    vi.stubGlobal("fetch", fetch);
    try {
      await loadTranslations("pl", "/translations/pl.json");
    } finally {
      vi.unstubAllGlobals();
    }
    expect(fetch).toHaveBeenCalledWith("/translations/pl.json");
    expect(text(calls().plural(22))).toBe("22 pliki");
  });
});
