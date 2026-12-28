import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vite-plus/test";

import versionFilePlugin, { versionFile } from "../../../../../scripts/vite-version-file.mjs";

let dir: string;
beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), "version-file-"));
});
afterEach(() => rmSync(dir, { recursive: true, force: true }));

/** Git in the test's own directory, without the settings of the machine. */
function git(...args: string[]): string {
  return execFileSync("git", args, {
    cwd: dir,
    encoding: "utf8",
    env: {
      PATH: process.env.PATH,
      GIT_CONFIG_GLOBAL: "/dev/null",
      GIT_CONFIG_NOSYSTEM: "1",
      GIT_AUTHOR_NAME: "a",
      GIT_AUTHOR_EMAIL: "a@example.com",
      GIT_COMMITTER_NAME: "a",
      GIT_COMMITTER_EMAIL: "a@example.com",
      GIT_COMMITTER_DATE: "2026-12-28T01:30:00+01:00",
    },
  }).trim();
}

describe("version.json", () => {
  it("has the commit and its date in UTC, and the commit as version without a tag", () => {
    git("init", "-q");
    git("commit", "-q", "--allow-empty", "-m", "one");
    const commit = git("rev-parse", "--short", "HEAD");
    expect(versionFile(dir)).toEqual({
      version: commit,
      commit,
      build_date: "2026-12-28T00:30:00Z",
      component: "web",
    });
  });

  it("has the release tag as version, and no tag of a plugin", () => {
    git("init", "-q");
    git("commit", "-q", "--allow-empty", "-m", "one");
    git("tag", "v1.2.3");
    git("tag", "check-v9.0.0");
    expect(versionFile(dir)?.version).toBe("v1.2.3");
  });

  it("is not made outside a Git checkout", () => {
    expect(versionFile(dir)).toBeUndefined();
  });

  it("is a file of the build with a fixed name", () => {
    const files: { fileName: string; source: string }[] = [];
    versionFilePlugin().generateBundle.call({ emitFile: (file) => void files.push(file) });
    expect(files.map((f) => f.fileName)).toEqual(["version.json"]);
    expect(JSON.parse(files[0].source)).toEqual(versionFile());
  });
});
