#!/usr/bin/env node
//
// Check that packed npm packages work for a person who installs them.
//
// In this repository every @neokapi package uses the source of the others, so
// no test here fails when a package needs something that the published version
// of another one does not have. This installs the tarballs in an empty project,
// with everything else from the public registry, then imports each entry point
// and runs each command with --help.
//
// Usage:
//     node scripts/check-npm-package.mjs TARBALL...
//
// publish-npm.yml runs it on a package before it publishes it. Give several
// tarballs to test versions together that are not on npm yet.

import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const tarballs = process.argv.slice(2).map((path) => resolve(path));
if (tarballs.length === 0) {
  console.error("usage: check-npm-package.mjs TARBALL...");
  process.exit(2);
}

const nameOf = (tarball) =>
  JSON.parse(execFileSync("tar", ["-xzOf", tarball, "package/package.json"], { encoding: "utf8" })).name;

const project = mkdtempSync(join(tmpdir(), "neokapi-npm-"));
const problems = [];
try {
  const names = tarballs.map(nameOf);
  const local = Object.fromEntries(names.map((name, i) => [name, `file:${tarballs[i]}`]));
  // The overrides make a tarball also the version that another one depends on.
  writeFileSync(
    join(project, "package.json"),
    JSON.stringify({ name: "npm-package-check", private: true, type: "module", dependencies: local, overrides: local }),
  );
  const install = spawnSync(
    "npm",
    ["install", "--no-audit", "--no-fund", "--ignore-scripts", "--prefer-online", "--@neokapi:registry=https://registry.npmjs.org/"],
    { cwd: project, encoding: "utf8" },
  );
  if (install.status !== 0) {
    problems.push(`npm install failed\n${install.stderr}`);
  } else {
    for (const name of names) {
      const root = join(project, "node_modules", name);
      const manifest = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
      const entries = Object.keys(manifest.exports ?? { ".": "" }).filter((path) => path !== "./package.json");
      for (const entry of entries) {
        const specifier = name + entry.slice(1);
        const run = spawnSync(
          process.execPath,
          ["--input-type=module", "-e", `await import(${JSON.stringify(specifier)})`],
          { cwd: project, encoding: "utf8" },
        );
        if (run.status !== 0) problems.push(`import "${specifier}" failed\n${run.stderr}`);
      }
      const bin = typeof manifest.bin === "string" ? { [name.split("/").pop()]: manifest.bin } : (manifest.bin ?? {});
      for (const [command, file] of Object.entries(bin)) {
        const run = spawnSync(process.execPath, [join(root, file), "--help"], { cwd: project, encoding: "utf8" });
        if (run.status !== 0) problems.push(`${command} --help failed\n${run.stderr}`);
      }
      console.log(`${name}@${manifest.version}: ${entries.length} entry points, ${Object.keys(bin).length} commands`);
    }
  }
} finally {
  rmSync(project, { recursive: true, force: true });
}
if (problems.length > 0) {
  for (const problem of problems) console.error(`check-npm-package: ${problem}`);
  process.exit(1);
}
