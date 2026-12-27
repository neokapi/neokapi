#!/usr/bin/env node
//
// Guard: this repository's English texts pass kapi's plain-wording check ("the
// file says" describes a thing as a person), also for the verbs this repository
// avoids for a thing ("the file holds").
//
// `make check-docs-prose` runs `kapi check` over the documentation under the
// project's voice, which it pulls from Bowrain. Other texts are in no file that
// it covers. Those of the apps and the landing page are in TSX, and the
// extractor writes them to catalogs that git ignores. Those of the pages under
// `src/` of the two documentation sites are in <Translate>. The l10n job has
// the catalogs on disk and no sign-in, so this guard needs neither the voice
// nor the terms.
//
// It copies the texts into a throwaway project and runs `kapi check` there. The
// manifest has `defaults.wording` of the root kapi.yaml, and the `avoid` verbs
// of scripts/verb-sweep/verbs.yaml as `defaults.wording.verbs`: the released
// kapi that the workflows use does not accept that key in the root manifest
// yet. Each run also checks a planted sentence for the built-in verbs and one
// for ours. Both have to fail, so a run whose setting or reader is broken
// cannot pass.
//
// Usage:
//     node scripts/check-app-wording.mjs --kapi bin/kapi --dir DIR --surface DIR...
//     node scripts/check-app-wording.mjs --kapi bin/kapi --dir DIR --docs
//
// Run it through `make check-app-wording`, after `make l10n-extract`. With
// --docs it checks the documentation and the READMEs (`make check-docs-wording`).

import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { spawnSync } from "node:child_process";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..");

// The documentation sites, whose pages mark their texts with <Translate> and
// translate(). bowrain/web/docs is outside the pnpm workspace, so both are read
// with the Docusaurus installed for web/.
const SITES = ["web", "bowrain/web/docs"];

// The documentation and the READMEs. The scripts of the walkthrough videos are
// not here: their words change when a video is recorded again.
const DOCS = ["web/docs", "bowrain/web/docs/docs", "README.md", "bowrain/README.md"];

const { values } = parseArgs({
  options: {
    kapi: { type: "string", default: "bin/kapi" },
    dir: { type: "string" },
    surface: { type: "string", multiple: true, default: [] },
    docs: { type: "boolean", default: false },
  },
});
if (!values.dir || values.docs === values.surface.length > 0) {
  console.error("usage: check-app-wording.mjs --kapi BIN --dir DIR (--docs | --surface DIR...)");
  process.exit(2);
}
const kapi = resolve(ROOT, values.kapi);
const work = resolve(ROOT, values.dir);

const name = values.docs ? "check-docs-wording" : "check-app-wording";

function fail(message) {
  console.error(`${name}: ${message}`);
  process.exit(1);
}

function filesUnder(dir, matches) {
  return readdirSync(dir, { recursive: true, withFileTypes: true })
    .filter((e) => e.isFile() && matches(e.name))
    .map((e) => join(e.parentPath, e.name));
}

async function siteTexts() {
  const require = createRequire(join(ROOT, "web/package.json"));
  const core = createRequire(require.resolve("@docusaurus/core/package.json"));
  const { extractAllSourceCodeFileTranslations, getBabelOptions } = core("@docusaurus/babel");
  const texts = {};
  for (const site of SITES) {
    const files = filesUnder(join(ROOT, site, "src"), (n) => /\.[jt]sx?$/.test(n));
    const found = await extractAllSourceCodeFileTranslations(files, getBabelOptions({ isServer: true }));
    let count = 0;
    for (const { sourceCodeFilePath, translations } of found) {
      for (const [id, { message }] of Object.entries(translations)) {
        texts[`${relative(ROOT, sourceCodeFilePath)}#${id}`] = message;
        count++;
      }
    }
    if (count === 0) fail(`no text found in ${site}/src`);
  }
  return texts;
}

rmSync(work, { recursive: true, force: true });
mkdirSync(work, { recursive: true });

for (const surface of values.surface) {
  const catalogs = join(ROOT, surface, "i18n");
  if (!existsSync(catalogs) || filesUnder(catalogs, (n) => n.endsWith(".kbf.json")).length === 0) {
    fail(`${surface}/i18n contains no catalog. Run \`make l10n-extract\` first.`);
  }
  cpSync(catalogs, join(work, "apps", surface), { recursive: true });
}
if (values.docs) {
  for (const path of DOCS) cpSync(join(ROOT, path), join(work, path), { recursive: true });
} else {
  mkdirSync(join(work, "cli"), { recursive: true });
  cpSync(join(ROOT, "host/i18n/commands.json"), join(work, "cli/commands.json"));
  cpSync(join(ROOT, "core/i18n/builtins/metadata.json"), join(work, "cli/metadata.json"));
  writeFileSync(join(work, "sites.json"), JSON.stringify(await siteTexts(), null, 2));
}
const PLANTED = "planted.json";
const planted = {
  "wording.thing-as-person": "The file says which language it is in.",
  "wording.project-verb": "The file holds the terms.",
};
writeFileSync(join(work, PLANTED), JSON.stringify(planted));

// The manifest is written as JSON, which is YAML too. The two command
// inventories are read the way the root manifest declares them.
const yaml = createRequire(import.meta.url)("js-yaml");
const root = yaml.load(readFileSync(join(ROOT, "kapi.yaml"), "utf8"));
const { avoid } = yaml.load(readFileSync(join(ROOT, "scripts/verb-sweep/verbs.yaml"), "utf8"));
const formatOf = (collection, path) => {
  const item = root.collections.find((c) => c.name === collection)?.content.find((i) => i.path === path);
  if (!item) fail(`kapi.yaml has no ${path} in ${collection}`);
  return item.format;
};
if (!root.defaults.wording?.fails) fail("kapi.yaml has no `defaults.wording.fails: true`");
const content = values.docs
  ? [{ path: "**/*.md" }, { path: "**/*.mdx" }]
  : [
      { path: "apps/**/*.kbf.json" },
      { path: "cli/commands.json", format: formatOf("neokapi-cli", "commands.json") },
      { path: "cli/metadata.json", format: formatOf("neokapi-engine", "builtins/metadata.json") },
      { path: "sites.json", format: { name: "json", config: { use_key_as_name: true } } },
    ];
writeFileSync(
  join(work, "kapi.yaml"),
  JSON.stringify(
    {
      version: root.version,
      name,
      defaults: {
        source_language: "en",
        target_languages: [],
        wording: { ...root.defaults.wording, verbs: avoid },
      },
      collections: [
        {
          name: "texts",
          source_only: true,
          content: [...content, { path: PLANTED }],
        },
      ],
    },
    null,
    2,
  ),
);

const run = spawnSync(kapi, ["check", "-p", join(work, "kapi.yaml"), "--json"], {
  cwd: work,
  encoding: "utf8",
  maxBuffer: 1 << 28,
});
if (run.error) fail(`${kapi}: ${run.error.message}`);
// 0 passed and 3 found something. Any other code means that the check did not run.
if (run.status !== 0 && run.status !== 3) fail(`kapi check stopped with ${run.status}\n${run.stderr}${run.stdout}`);
const report = JSON.parse(run.stdout);
const isPlanted = (f) => f.location.file === PLANTED;
for (const [rule, sentence] of Object.entries(planted)) {
  if (!report.findings.some((f) => isPlanted(f) && f.rule === rule && f.fails)) {
    fail(`no finding for the planted sentence "${sentence}"`);
  }
}
const failing = report.findings.filter((f) => f.fails && !isPlanted(f));
for (const { message, suggestion, location } of failing) {
  // The block of an app's text and the key of a site's are the place in the
  // source file.
  const place = ["sites.json", "cli/commands.json", "cli/metadata.json"].includes(location.file)
    ? location.block
    : `${location.file.replace(/^apps\//, "")}: ${location.block}`;
  console.error(`${place}\n    ${message}. ${suggestion}.`);
}
const texts = report.target.blocks - Object.keys(planted).length;
if (failing.length > 0) fail(`${failing.length} findings in ${texts} texts`);
console.log(`${name}: ${texts} texts passed`);
