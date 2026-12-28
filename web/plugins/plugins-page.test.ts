import { existsSync, readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vite-plus/test";

interface Manifest {
  plugin: string;
  models?: { id: string; default?: boolean; bundled?: boolean; files: { size?: number }[] }[];
}

const root = join(import.meta.dirname, "../..");
const page = readFileSync(join(root, "web/docs/kapi/plugins.mdx"), "utf8");

const manifests: Manifest[] = [
  ...readdirSync(join(root, "plugins")).map((name) => join(root, "plugins", name, "manifest.json")),
  join(root, "bowrain/plugin/cmd/kapi-bowrain/manifest.json"),
]
  .filter((file) => existsSync(file))
  .map((file) => JSON.parse(readFileSync(file, "utf8")));

/** Its manifest is in a repository of its own. */
const ELSEWHERE = ["okapi-bridge"];

describe("the page Plugins", () => {
  it("lists the plugins of the repository, each with its install command", () => {
    const listed = [...page.matchAll(/kapi plugin install ([\w-]+)/g)].map((match) => match[1]);
    const plugins = [...manifests.map((manifest) => manifest.plugin), ...ELSEWHERE];
    expect([...new Set(listed)].toSorted()).toEqual(plugins.toSorted());
  });

  it("gives the size of each model that kapi downloads", () => {
    for (const { plugin, models = [] } of manifests) {
      for (const model of models) {
        const onPage = model.default || page.includes(`${plugin}/${model.id}`);
        if (model.bundled || !onPage) continue;
        const bytes = model.files.reduce((sum, file) => sum + (file.size ?? 0), 0);
        const rows = page.split("\n").filter((row) => row.includes(`plugin install ${plugin}\``));
        expect(rows.join("\n"), `${plugin}/${model.id}`).toContain(`${Math.round(bytes / 1e6)} MB`);
      }
    }
  });
});
