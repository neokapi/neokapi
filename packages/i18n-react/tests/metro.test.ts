/**
 * The Metro adapter: the config `withNeokapi` returns, and the Babel
 * transformer it installs, run against a stand-in for the transformer it
 * replaced.
 */
import { writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, it } from "vite-plus/test";

import { METRO_SETTINGS_ENV, withNeokapi } from "../src/plugin/metro.ts";
import { getCacheKey, rewritesFile, transform } from "../src/plugin/metro-transformer.ts";
import { tempDir } from "./temp-dir.ts";

const packageRoot = dirname(dirname(fileURLToPath(import.meta.url)));

/** A Babel transformer that hands back the source it was given. */
function fakeUpstream(): string {
  const dir = tempDir("metro-upstream");
  const path = join(dir, "upstream.cjs");
  writeFileSync(
    path,
    `module.exports = {
      transform: (args) => ({ src: args.src, filename: args.filename }),
      getCacheKey: () => "upstream-key",
    };`,
  );
  return path;
}

afterEach(() => {
  delete process.env[METRO_SETTINGS_ENV];
});

describe("withNeokapi", () => {
  it("refuses a config that names no Babel transformer", () => {
    expect(() => withNeokapi({ transformer: {} })).toThrow(/babelTransformerPath/);
  });

  it("puts the transformer in front of the one the config named", () => {
    const config = withNeokapi(
      {
        projectRoot: "/app",
        transformer: { babelTransformerPath: "/up.js", other: 1 },
        extra: true,
      },
      { componentMap: { Card: "div" } },
    );
    expect(config.transformer?.babelTransformerPath).toMatch(/metro-transformer\.(ts|js)$/);
    expect(config.transformer?.other).toBe(1);
    expect(config.extra).toBe(true);
    expect(JSON.parse(process.env[METRO_SETTINGS_ENV]!)).toEqual({
      upstream: "/up.js",
      projectRoot: "/app",
      options: { componentMap: { Card: "div" } },
    });
  });

  it("resolves react from the project for this package's modules only", () => {
    const seen: string[] = [];
    const previous = (
      ctx: { originModulePath: string },
      name: string,
      _platform: string | null,
    ) => {
      seen.push(`${name} from ${ctx.originModulePath}`);
      return null;
    };
    const config = withNeokapi({
      projectRoot: "/app",
      transformer: { babelTransformerPath: "/up.js" },
      resolver: { resolveRequest: previous },
    });
    const resolve = config.resolver!.resolveRequest!;
    const ctx = (origin: string) => ({ originModulePath: origin, resolveRequest: previous });
    const runtime = join(packageRoot, "dist", "runtime", "index.js");
    resolve(ctx(runtime), "react", "ios");
    resolve(ctx(runtime), "react/jsx-runtime", "ios");
    resolve(ctx(runtime), "./icu.js", "ios");
    resolve(ctx("/app/src/App.tsx"), "react", "ios");
    expect(seen).toEqual([
      "react from /app/package.json",
      "react/jsx-runtime from /app/package.json",
      `./icu.js from ${runtime}`,
      "react from /app/src/App.tsx",
    ]);
  });
});

describe("the Metro transformer", () => {
  const source = `import { Text } from "react-native";\nexport const A = () => <Text>Save</Text>;\n`;

  it("rewrites the application's own JSX and hands the result on", async () => {
    withNeokapi({ projectRoot: "/app", transformer: { babelTransformerPath: fakeUpstream() } });
    const out = (await transform({
      filename: "src/app/a.tsx",
      src: source,
      options: { projectRoot: "/app" },
    })) as { src: string };
    expect(out.src).toContain("__t(");
    expect(out.src).toContain("@neokapi/i18n-react/runtime");
  });

  it("passes every other file through untouched", async () => {
    withNeokapi({ projectRoot: "/app", transformer: { babelTransformerPath: fakeUpstream() } });
    for (const filename of [
      "node_modules/lib/a.tsx",
      "../../packages/ui/src/a.tsx",
      "src/lib/a.ts",
    ]) {
      const out = (await transform({
        filename,
        src: source,
        options: { projectRoot: "/app" },
      })) as {
        src: string;
      };
      expect(out.src, filename).toBe(source);
    }
  });

  it("names the files it rewrites", () => {
    expect(rewritesFile("src/a.tsx", "/app")).toBe(true);
    expect(rewritesFile("/app/src/a.jsx", "/app")).toBe(true);
    expect(rewritesFile("/elsewhere/a.tsx", "/app")).toBe(false);
    expect(rewritesFile("src/node_modules/x/a.tsx", "/app")).toBe(false);
    expect(rewritesFile("src/a.js", "/app")).toBe(false);
    const usesT = `import { t } from "@neokapi/i18n-react/runtime";\n`;
    expect(rewritesFile("src/lib/a.ts", "/app", usesT)).toBe(true);
    expect(rewritesFile("src/lib/a.js", "/app", usesT)).toBe(true);
    expect(rewritesFile("src/lib/a.ts", "/app", `export const a = 1;\n`)).toBe(false);
    expect(rewritesFile("src/types.d.ts", "/app", usesT)).toBe(false);
    expect(rewritesFile("node_modules/x/a.ts", "/app", usesT)).toBe(false);
  });

  it("rewrites the t() calls of a .ts file that imports the runtime", async () => {
    withNeokapi({ projectRoot: "/app", transformer: { babelTransformerPath: fakeUpstream() } });
    const src =
      `import { t } from "@neokapi/i18n-react/runtime";\n` +
      `export const label = (n: number): string => t("{count, plural, one {# card} other {# cards}}", { count: n });\n`;
    const out = (await transform({
      filename: "src/lib/labels.ts",
      src,
      options: { projectRoot: "/app" },
    })) as { src: string };
    expect(out.src).toContain("__t(");
    expect(out.src).toContain("(n: number): string");
  });

  it("refuses to run without the settings withNeokapi writes", async () => {
    await expect(
      transform({ filename: "src/a.tsx", src: source, options: { projectRoot: "/app" } }),
    ).rejects.toThrow(/withNeokapi/);
  });

  it("keys the cache by the upstream key and the options", () => {
    const upstream = fakeUpstream();
    withNeokapi({ projectRoot: "/app", transformer: { babelTransformerPath: upstream } });
    const plain = getCacheKey({});
    expect(plain.startsWith("upstream-key$")).toBe(true);
    withNeokapi(
      { projectRoot: "/app", transformer: { babelTransformerPath: upstream } },
      { componentMap: { Card: "div" } },
    );
    expect(getCacheKey({})).not.toBe(plain);
  });
});
