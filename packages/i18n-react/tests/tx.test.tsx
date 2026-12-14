// @vitest-environment jsdom
/**
 * `tx()`: a message outside JSX whose parameter may be a React node, such as
 * an actor's name drawn in bold inside a feed sentence. The translator reads
 * one sentence with `{actor}` in it; the node is drawn where the translation
 * puts the token. It is extracted into the catalog entry `t()` uses for the
 * same text and context, rewritten to `__tx` by the plugin, and resolves the
 * source text when the plugin does not run, as a jest suite does.
 */
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it } from "vite-plus/test";

import { extractDocument } from "../src/extract/index.ts";
import { hashKey } from "../src/plugin/hash.ts";
import { transform } from "../src/plugin/transform.ts";
import { __tx, setTranslations, tx } from "../src/runtime/index.ts";
import { CONTEXT_SEPARATOR } from "../src/types.ts";
import { tempDir } from "./temp-dir.ts";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function render(node: ReactNode): { container: HTMLDivElement; unmount: () => void } {
  const container = document.createElement("div");
  const root = createRoot(container);
  act(() => {
    root.render(node);
  });
  return { container, unmount: () => act(() => root.unmount()) };
}

const PUSHED =
  "{count, plural, one {{actor} pushed {count, number} block} other {{actor} pushed {count, number} blocks}}";
const PUSHED_HASH = hashKey(PUSHED, `t${CONTEXT_SEPARATOR}`);
const Bold = ({ children }: { children: ReactNode }) => <b data-testid="actor">{children}</b>;

const RUNTIME = 'import { t, tx } from "@neokapi/i18n-react/runtime";\n';
const FEED =
  RUNTIME +
  `export const plain = t(${JSON.stringify(PUSHED)}, { actor: "Ana", count: 2 });\n` +
  `export const rich = (actor: unknown) => tx(${JSON.stringify(PUSHED)}, { actor, count: 2 });\n` +
  `export const ctx = tx("Open", "feed action");\n`;

afterEach(() => {
  setTranslations("", {});
});

describe("tx() without the plugin", () => {
  it("answers with a string when every parameter is text", () => {
    const out: string = tx(PUSHED, { actor: "Ana", count: 12 });
    expect(out).toBe("Ana pushed 12 blocks");
    expect(tx(PUSHED, { actor: "Ana", count: 1 })).toBe("Ana pushed 1 block");
    expect(tx("Open", "feed action")).toBe("Open");
  });

  it("draws a node parameter inside the sentence", () => {
    const { container, unmount } = render(
      <p>{tx(PUSHED, { actor: <Bold>Ana</Bold>, count: 3 })}</p>,
    );
    expect(container.querySelector("[data-testid=actor]")?.textContent).toBe("Ana");
    expect(container.textContent).toBe("Ana pushed 3 blocks");
    unmount();
  });

  it("takes a context before the parameters", () => {
    const { container, unmount } = render(
      <p>{tx("{actor} opened it", "feed", { actor: <Bold>Bo</Bold> })}</p>,
    );
    expect(container.innerHTML).toBe('<p><b data-testid="actor">Bo</b> opened it</p>');
    unmount();
  });
});

describe("tx() through the plugin's lookup", () => {
  it("draws the node where the translation puts its token", () => {
    setTranslations("nb", {
      [PUSHED_HASH]:
        "{count, plural, one {{count, number} blokk sendt av {actor}} other {{count, number} blokker sendt av {actor}}}",
    });
    const { container, unmount } = render(
      <p>{__tx(PUSHED_HASH, PUSHED, {}, { actor: <Bold>Ana</Bold>, count: 4 })}</p>,
    );
    expect(container.textContent).toBe("4 blokker sendt av Ana");
    expect(container.querySelector("p")?.lastElementChild?.textContent).toBe("Ana");
    unmount();
  });
});

describe("the transform", () => {
  const run = (options = {}) =>
    transform(FEED, "feed.ts", { mode: "runtime", ...options })?.code ?? "";

  it("rewrites a tx() call to __tx and a t() call to __t", () => {
    const out = run();
    expect(out).toContain(
      `__tx("${PUSHED_HASH}", ${JSON.stringify(PUSHED)}, {}, { actor, count: 2 })`,
    );
    expect(out).toContain(
      `__t("${PUSHED_HASH}", ${JSON.stringify(PUSHED)}, { actor: "Ana", count: 2 })`,
    );
    expect(out).toContain(
      `__tx("${hashKey("Open", `t${CONTEXT_SEPARATOR}feed action`)}", "Open", {})`,
    );
    expect(out).toContain("import { __t, __tx } from '@neokapi/i18n-react/runtime'");
  });

  it("keeps a runtime call with the translation baked in, in inline mode", () => {
    const dir = tempDir("tx-inline");
    mkdirSync(join(dir, "translations"));
    writeFileSync(
      join(dir, "translations", "nb.json"),
      JSON.stringify({ [PUSHED_HASH]: "{actor} sendte {count} blokker" }),
    );
    const out = run({
      mode: undefined,
      locale: "nb",
      translationsDir: join(dir, "translations"),
      strict: false,
    });
    expect(out).toContain(
      `__tx("${PUSHED_HASH}", "{actor} sendte {count} blokker", {}, { actor, count: 2 })`,
    );
  });
});

describe("extraction", () => {
  it("puts tx() and t() of the same text and context in one catalog entry", () => {
    const doc = extractDocument(FEED, { filename: "feed.ts" });
    const blocks = (doc?.blocks ?? []).filter((b) => b.type === "js:t");
    const hashes = blocks.map((b) => b.hash);
    expect(hashes).toContain(PUSHED_HASH);
    expect(hashes.filter((h) => h === PUSHED_HASH)).toHaveLength(1);
    expect(hashes).toContain(hashKey("Open", `t${CONTEXT_SEPARATOR}feed action`));
  });

  it("extracts a tx() call alone, under an alias too", () => {
    const src =
      'import { tx as rich } from "@neokapi/i18n-react/runtime";\n' +
      `export const a = (actor: unknown) => rich("{actor} kept it", { actor });\n`;
    const doc = extractDocument(src, { filename: "alias.ts" });
    expect(doc?.blocks.map((b) => b.hash)).toEqual([
      hashKey("{actor} kept it", `t${CONTEXT_SEPARATOR}`),
    ]);
  });
});
