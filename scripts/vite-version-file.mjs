// @ts-check
// Writes version.json beside the built web app: the version, the commit and the
// commit's date, from Git. The settings of the app show it.
//
// Outside a Git checkout, as in a container build, it writes no file: there the
// Dockerfile writes one from its build arguments.

import { execFileSync } from "node:child_process";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

/**
 * What version.json contains, or undefined outside a Git checkout.
 *
 * @param {string} [cwd]  the checkout to read, this repository by default
 * @returns {import("./vite-version-file.mjs").VersionFile | undefined}
 */
export function versionFile(cwd = root) {
  /** @param {string[]} args */
  const git = (...args) =>
    execFileSync("git", args, {
      cwd,
      encoding: "utf8",
      env: { ...process.env, TZ: "UTC" },
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
  try {
    return {
      version: git("describe", "--tags", "--match", "v[0-9]*", "--always"),
      commit: git("rev-parse", "--short", "HEAD"),
      build_date: git("show", "-s", "--date=format-local:%Y-%m-%dT%H:%M:%SZ", "--format=%cd"),
      component: "web",
    };
  } catch {
    return undefined;
  }
}

/** A Vite plugin that adds version.json to a build. */
export default function versionFilePlugin() {
  return {
    name: "neokapi-version-file",
    /** @this {{ emitFile(file: { type: "asset", fileName: string, source: string }): void }} */
    generateBundle() {
      const version = versionFile();
      if (!version) return;
      this.emitFile({
        type: "asset",
        fileName: "version.json",
        source: `${JSON.stringify(version)}\n`,
      });
    },
  };
}
