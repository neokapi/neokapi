import { describe, expect, it } from "vite-plus/test";
import cases from "../../../core/model/testdata/page-text.json";
import type { Run } from "./block.ts";
import { codeDisplays, codeWord } from "./code-display.ts";
import { pageTexts } from "./page-text.ts";

// The same cases as model.PageTexts, so that a page and the server agree.
describe.each(cases)("$name", ({ runs, page }) => {
  const placeholders = (runs as Run[]).flatMap((r) => ("ph" in r ? [r.ph] : []));

  it("is what the page shows for each code", () => {
    const text = pageTexts(runs);
    expect(placeholders.map((ph) => text(ph) ?? null)).toEqual(page);
  });

  it("is on the display of each code, which never says styled text for it", () => {
    const code = codeDisplays(runs as Run[]);
    const displays = placeholders.map((ph) => code.ph(ph));
    expect(displays.map((d) => d.page ?? null)).toEqual(page);
    for (const d of displays) expect(codeWord(d)).not.toBe("");
  });
});

describe("a code of a field on its own", () => {
  const word = (data: string) => {
    const ph = { id: "1", type: "struct:field", subType: "openxml:fldChar", data };
    return codeWord(codeDisplays([{ ph }]).ph(ph));
  };
  it("is named by its result, else as a field", () => {
    expect(word("<w:r><w:t>1</w:t></w:r>")).toBe("1");
    expect(word('<w:r><w:fldChar w:fldCharType="begin"/></w:r>')).toBe("field");
  });
});
