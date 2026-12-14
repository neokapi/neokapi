/**
 * The `t()` calls of a `.ts` or `.js` file that imports the runtime, through
 * the unplugin adapter every bundler but Metro uses (Vite, webpack, Rollup,
 * esbuild). A file like this holds the words for values a server sends, and
 * a call the transform passed over rendered its English in every language.
 */
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { build } from "esbuild";
import { describe, expect, it } from "vite-plus/test";

import neokapiEsbuild from "../src/plugin/esbuild.ts";
import { transformsFile } from "../src/plugin/files.ts";
import { hashKey } from "../src/plugin/hash.ts";
import { unpluginFactory } from "../src/plugin/index.ts";
import { CONTEXT_SEPARATOR } from "../src/types.ts";
import { tempDir } from "./temp-dir.ts";

const USES_T = `import { t } from "@neokapi/i18n-react/runtime";\n`;
const LABELS =
  USES_T +
  `export const kindLabel = (kind: string): string =>\n` +
  `  kind === "block" ? t("Block") : t("{count, plural, one {# card} other {# cards}}", { count: 2 });\n`;

const BLOCK = hashKey("Block", `t${CONTEXT_SEPARATOR}`);

describe("transformsFile", () => {
  it("takes every JSX and TSX file", () => {
    expect(transformsFile("src/App.tsx")).toBe(true);
    expect(transformsFile("src/App.jsx", "export {}")).toBe(true);
    expect(transformsFile("/app/src/App.tsx?v=1a2b")).toBe(true);
  });

  it("takes a .ts or .js file that imports the runtime", () => {
    for (const ext of ["ts", "js", "mts", "mjs", "cts", "cjs"]) {
      expect([ext, transformsFile(`src/labels.${ext}`, USES_T)]).toEqual([ext, true]);
    }
    expect(transformsFile("/app/src/labels.ts?import", USES_T)).toBe(true);
  });

  it("asks for the source of a .ts file before it decides", () => {
    expect(transformsFile("src/labels.ts")).toBe(true);
    expect(transformsFile("src/labels.ts", "export const a = 1;\n")).toBe(false);
  });

  it("leaves out declarations, dependencies and other files", () => {
    expect(transformsFile("src/types.d.ts", USES_T)).toBe(false);
    expect(transformsFile("src/types.d.mts", USES_T)).toBe(false);
    expect(transformsFile("/app/node_modules/lib/index.js", USES_T)).toBe(false);
    expect(transformsFile("node_modules/lib/index.js", USES_T)).toBe(false);
    expect(transformsFile("src/styles.css", USES_T)).toBe(false);
    expect(transformsFile("src/data.json", USES_T)).toBe(false);
  });
});

describe("the unplugin adapter", () => {
  const plugin = unpluginFactory({ mode: "runtime" }) as unknown as {
    transformInclude(id: string): boolean;
    transform(code: string, id: string): { code: string } | null;
  };

  it("includes .ts and .js files", () => {
    expect(plugin.transformInclude("/app/src/labels.ts")).toBe(true);
    expect(plugin.transformInclude("/app/src/labels.js?v=3")).toBe(true);
    expect(plugin.transformInclude("/app/src/styles.css")).toBe(false);
  });

  it("rewrites the t() calls of a .ts file that imports the runtime", () => {
    const out = plugin.transform(LABELS, "/app/src/labels.ts");
    expect(out?.code).toContain(`__t("${BLOCK}", "Block")`);
    expect(out?.code).toContain("(kind: string): string");
  });

  it("passes over a .ts file that does not import the runtime", () => {
    const local = `const t = (s: string) => s;\nexport const a = t("Block");\n`;
    expect(plugin.transform(local, "/app/src/local.ts")).toBeNull();
  });

  it("bakes a translation into a .ts file in inline mode", () => {
    const dir = tempDir("ts-files-inline");
    mkdirSync(join(dir, "translations"));
    writeFileSync(join(dir, "translations", "nb.json"), JSON.stringify({ [BLOCK]: "Blokk" }));
    const inline = unpluginFactory({
      locale: "nb",
      translationsDir: join(dir, "translations"),
      strict: false,
    }) as unknown as typeof plugin;
    expect(inline.transform(LABELS, "/app/src/labels.ts")?.code).toContain(`"Blokk"`);
  });
});

describe("an esbuild bundle", () => {
  it("rewrites a .ts file's t() calls", async () => {
    const dir = tempDir("ts-files-esbuild");
    writeFileSync(join(dir, "labels.ts"), LABELS);
    writeFileSync(join(dir, "entry.ts"), `export { kindLabel } from "./labels.ts";\n`);
    const out = join(dir, "out.js");
    await build({
      entryPoints: [join(dir, "entry.ts")],
      bundle: true,
      format: "esm",
      external: ["@neokapi/i18n-react/runtime"],
      outfile: out,
      plugins: [neokapiEsbuild({ mode: "runtime" })],
      logLevel: "silent",
    });
    expect(readFileSync(out, "utf8")).toContain(`__t("${BLOCK}", "Block")`);
  });
});
