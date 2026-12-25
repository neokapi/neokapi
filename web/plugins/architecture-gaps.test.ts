import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, posix } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vite-plus/test";
import { DECISIONS } from "./architecture-sidebar";

const root = join(dirname(fileURLToPath(import.meta.url)), "../docs", DECISIONS);
const files = readdirSync(root, { recursive: true, encoding: "utf8" })
  .map((file) => file.replaceAll("\\", "/"))
  .filter((file) => /\.mdx?$/.test(file) && posix.basename(file) !== "README.md");
const read = (file: string) => readFileSync(join(root, file), "utf8");

const ISSUE = /https:\/\/github\.com\/neokapi\/neokapi\/issues\/(\d+)/g;
const issuesIn = (text: string) => [...text.matchAll(ISSUE)].map((m) => m[1]);

/** The gaps a page marks, each as the page, its nearest heading and its issue. */
function marked(file: string): string[] {
  let heading = "";
  const out: string[] = [];
  const lines = read(file).split("\n");
  lines.forEach((line, i) => {
    heading = /^#+ .*\{#([^}]+)\}/.exec(line)?.[1] ?? heading;
    if (line !== ":::note[Not built yet]") return;
    const note = lines.slice(i + 1, lines.indexOf(":::", i)).join("\n");
    const issues = issuesIn(note);
    out.push(...(issues.length > 0 ? issues : ["no issue"]).map((n) => `${file}#${heading} ${n}`));
  });
  return out;
}

describe("the parts that are not built yet", () => {
  it("are listed on the overview as their pages mark them", () => {
    const list = read("README.md").split("{#not-built-yet}")[1].split("\n## ")[0];
    const listed = list.split("\n").flatMap((row) => {
      const page = /\]\(([^)]+\.mdx?#[^)]+)\)/.exec(row)?.[1];
      return page ? issuesIn(row).map((issue) => `${page} ${issue}`) : [];
    });
    expect(listed.length).toBeGreaterThan(0);
    expect(listed.sort()).toEqual(files.flatMap(marked).sort());
  });

  it("leaves no page with a section of open questions", () => {
    expect(files.filter((file) => /^#+ .*open (questions|issues)/im.test(read(file)))).toEqual([]);
  });
});
