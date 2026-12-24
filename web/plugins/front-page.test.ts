import { describe, expect, it } from "vite-plus/test";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { FAMILY_IDS, type FormatFamily } from "../src/components/home/formatFamilies";
import { LEVELS } from "../src/pages/format-maturity/_types";
import { frontPageFormats } from "./front-page.mjs";

const read = (file: string) => JSON.parse(readFileSync(file, "utf8"));
const maturity = read(join(import.meta.dirname, "../static/data/format-maturity.json"));
const reference = read(
  createRequire(import.meta.url).resolve("@neokapi/reference-data/data/formats.json"),
);

describe("the front page's formats", () => {
  const families = frontPageFormats(reference, maturity) as FormatFamily[];

  it("lists each format of the maturity dataset once, under a family the page names", () => {
    const listed = families.flatMap((family) => family.formats.map((format) => format.id));
    const ids = maturity.formats.map((row: { id: string }) => row.id);
    expect(listed.toSorted()).toEqual(ids.toSorted());
    for (const { id } of families) expect(FAMILY_IDS).toContain(id);
  });

  it("gives each a level of the maturity scale, the best supported first", () => {
    for (const { formats } of families) {
      const levels = formats.map((format) => format.level);
      expect(levels).toEqual(levels.toSorted((a, b) => b - a));
      for (const level of levels) expect(LEVELS[level]).toBe(`L${level}`);
    }
  });

  it("refuses a format the reference does not have", () => {
    expect(() => frontPageFormats({ entries: [] }, maturity)).toThrow("format maturity names");
  });
});
