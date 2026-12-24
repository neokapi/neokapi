/**
 * What the front page says that the build knows: the formats, from the
 * generated reference, and the size of the engine it downloads.
 *
 * Each format has its name and whether kapi writes it (packages/reference-data),
 * and how well it is supported (the format maturity dataset). Handing the page
 * these few fields keeps both datasets, several hundred kilobytes, out of what a
 * visitor's browser downloads.
 */

import { existsSync, readFileSync, statSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";

const require = createRequire(import.meta.url);
const read = (file) => JSON.parse(readFileSync(file, "utf8"));

/**
 * One row for each format of the maturity dataset, grouped by family, the best
 * supported first. A format of a plugin carries no family and is listed last.
 */
export function frontPageFormats(reference, maturity) {
  const entries = new Map(reference.entries.map((entry) => [entry.id, entry]));
  const families = new Map();
  for (const row of maturity.formats) {
    const entry = entries.get(row.id);
    if (!entry) throw new Error(`format maturity names ${row.id}, which the reference does not`);
    const family = entry.family ?? "plugin";
    const format = {
      id: row.id,
      name: entry.displayName,
      level: Number(row.level.slice(1)),
      writes: entry.hasWriter === true,
    };
    families.set(family, [...(families.get(family) ?? []), format]);
  }
  return [...families].map(([id, formats]) => ({
    id,
    formats: formats.sort((a, b) => b.level - a.level || a.name.localeCompare(b.name, "en")),
  }));
}

/** The engine's download in whole megabytes, or null in a site without one. */
function engineMegabytes(siteDir) {
  const engine = statSync(path.join(siteDir, "static/wasm/kapi-cli.wasm.gz"), {
    throwIfNoEntry: false,
  });
  return engine ? Math.ceil(engine.size / 1_000_000) : null;
}

export default function frontPagePlugin(context) {
  return {
    name: "neokapi-front-page",

    async contentLoaded({ actions }) {
      const dir = path.dirname(require.resolve("@neokapi/reference-data/data/formats.json"));
      const local = path.join(dir, context.i18n.currentLocale, "formats.json");
      actions.setGlobalData({
        families: frontPageFormats(
          read(existsSync(local) ? local : path.join(dir, "formats.json")),
          read(path.join(context.siteDir, "static/data/format-maturity.json")),
        ),
        engineMegabytes: engineMegabytes(context.siteDir),
      });
    },
  };
}
