#!/usr/bin/env node
import { build } from "esbuild";
import { rmSync, readFileSync, writeFileSync, readdirSync, statSync, existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { execFileSync } from "node:child_process";

rmSync("dist", { recursive: true, force: true });

const entryPoints = [
  "src/cli.ts",
  "src/commands/extract.ts",
  "src/commands/compile.ts",
  "src/commands/split.ts",
  "src/commands/explain.ts",
  "src/extract/index.ts",
  "src/extract/walker.ts",
  "src/extract/runs.ts",
  "src/extract/translatable.ts",
  "src/extract/jsx-path.ts",
  "src/extract/ast.ts",
  // The one reading of a conditional's branches, shared by the extractor and
  // the transform so the two cannot name a branch slot differently.
  "src/extract/branches.ts",
  "src/extract/plural.ts",
  "src/extract/messages.ts",
  "src/extract/head.ts",
  "src/extract/warnings.ts",
  // The render-location collector: the page half and the map it writes.
  "src/locations/index.ts",
  "src/locations/browser.ts",
  "src/locations/report.ts",
  "src/locations/metro.ts",
  "src/types.ts",
  // The one answer to "how is this file parsed", shared by the extractor and
  // the transform so the two halves cannot disagree about what TypeScript is.
  "src/parse-syntax.ts",
  "src/plugin/index.ts",
  "src/plugin/vite.ts",
  "src/plugin/webpack.ts",
  // The plain-loader entry, for hosts that cannot load the unplugin adapter.
  "src/plugin/loader.ts",
  // The Metro adapter and the Babel transformer it installs (React Native).
  "src/plugin/metro.ts",
  "src/plugin/metro-transformer.ts",
  "src/plugin/native-defaults.ts",
  "src/plugin/rollup.ts",
  "src/plugin/esbuild.ts",
  "src/plugin/files.ts",
  "src/plugin/transform.ts",
  "src/plugin/defaults.ts",
  "src/plugin/hash.ts",
  "src/plugin/manifests.ts",
  "src/plugin/chunk-manifest.ts",
  "src/runtime/index.ts",
  "src/runtime/locale.ts",
  "src/runtime/bundle.ts",
  "src/runtime/icu.ts",
  "src/runtime/markers.ts",
  "src/runtime/keymarks.ts",
  "src/runtime/plural.tsx",
  "src/runtime/plural-rules.ts",
  "src/runtime/plural-rules.data.ts",
  "src/runtime/pseudo.ts",
  "src/runtime/pseudo-tables.gen.ts",
  "src/runtime/hash.ts",
  "src/runtime/head.ts",
  "src/head/index.tsx",
  "src/storybook/index.ts",
  "src/review/index.ts",
  "src/review/store.ts",
  "src/review/manifest.ts",
  "src/review/hosted.ts",
  "src/ship/index.ts",
  "src/ship/react.tsx",
];

// Rewrites ./foo.ts → ./foo.js in relative imports so the emitted JS
// resolves at runtime. esbuild with bundle:false preserves import
// specifiers as-is, so we rewrite them in a transform step.
const rewriteTsExtensions = {
  name: "rewrite-ts-extensions",
  setup(b) {
    b.onLoad({ filter: /\.tsx?$/ }, (args) => {
      const raw = readFileSync(args.path, "utf8");
      const contents = raw
        // static imports: from './foo.ts' → from './foo.js'
        .replace(/from\s+(['"])(\.\.?\/[^'"]+?)\.tsx?\1/g, "from $1$2.js$1")
        // dynamic imports: import('./foo.ts') → import('./foo.js')
        .replace(/import\(\s*(['"])(\.\.?\/[^'"]+?)\.tsx?\1\s*\)/g, "import($1$2.js$1)");
      return {
        contents,
        loader: args.path.endsWith(".tsx") ? "tsx" : "ts",
      };
    });
  },
};

await build({
  entryPoints,
  outdir: "dist",
  outbase: "src",
  bundle: false,
  format: "esm",
  platform: "node",
  target: "node22",
  sourcemap: true,
  plugins: [rewriteTsExtensions],
});

execFileSync("vpx", ["tsc", "-p", "tsconfig.build.json"], { stdio: "inherit" });

// tsc's rewriteRelativeImportExtensions rewrites .ts → .js in JS output
// but not consistently in .d.ts output (type-only imports and dynamic
// import() type queries retain .ts). Fix up .d.ts files here.
function walk(dir) {
  for (const entry of readdirSync(dir)) {
    const p = join(dir, entry);
    if (statSync(p).isDirectory()) walk(p);
    else if (p.endsWith(".d.ts")) {
      const raw = readFileSync(p, "utf8");
      const fixed = raw
        .replace(/from\s+(['"])(\.\.?\/[^'"]+?)\.tsx?\1/g, "from $1$2.js$1")
        .replace(/import\((['"])(\.\.?\/[^'"]+?)\.tsx?\1\)/g, "import($1$2.js$1)");
      if (fixed !== raw) writeFileSync(p, fixed);
    }
  }
}
walk("dist");

// Every relative import in the emitted JS has to land on a file. `bundle: false`
// emits one output per entry point and copies import specifiers through, so a
// module missing from `entryPoints` produces a specifier pointing at nothing.
// Nothing fails at build time and nothing fails at import time either until the
// branch that needs the module runs, in an app several packages away.
const dangling = [];
function checkImports(dir) {
  for (const entry of readdirSync(dir)) {
    const p = join(dir, entry);
    if (statSync(p).isDirectory()) {
      checkImports(p);
      continue;
    }
    if (!p.endsWith(".js")) continue;
    const source = readFileSync(p, "utf8");
    const specifiers = [...source.matchAll(/(?:from|import)\s*\(?\s*(['"])(\.\.?\/[^'"]+)\1/g)].map(
      (m) => m[2],
    );
    for (const spec of specifiers) {
      if (!existsSync(resolve(dirname(p), spec))) dangling.push(`${p} -> ${spec}`);
    }
  }
}
checkImports("dist");
if (dangling.length > 0) {
  console.error("Emitted imports that resolve to nothing:");
  for (const line of dangling) console.error(`  ${line}`);
  console.error("Add the missing module to entryPoints in build.mjs.");
  process.exit(1);
}

console.log("Built dist/");
