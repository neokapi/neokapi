// @vitest-environment jsdom
//
// A field of a Word document as a reader meets it. Word writes "Figure 1" as five
// codes, and only the number is on the page. Every surface that shows the
// document shows the number once, and nothing for the codes around it.
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vite-plus/test";
import type { Run as ModelRun } from "@neokapi/kapi-format";
import { InlineCodeChip } from "../components/preview/inlineContent";
import FormatPreview from "../components/preview/FormatPreview";
import KeyedTable from "../components/preview/KeyedTable";
import RenderedDocument from "../components/preview/RenderedDocument";
import { runsCodes, runsText } from "../components/preview/documentRuns";
import { runSummary } from "../components/preview/runSummary";
import type { ContentTree, Run } from "../components/preview/types";
import { semanticLabel } from "../components/editor/tagSemantics";
import { RunText } from "../components/ui/run-text";

afterEach(cleanup);

const field = (id: string, markup: string): Run => ({
  ph: { id, type: "struct:field", subType: "openxml:fldChar", data: `<w:r>${markup}</w:r>` },
});
const mark = (id: string, type: string, data: string): Run => ({ ph: { id, type, data } });
const char = (type: string) => `<w:fldChar w:fldCharType="${type}"/>`;

const CAPTION: Run[] = [
  mark("0", "struct:bookmark", '<w:bookmarkStart w:id="1" w:name="_Ref1"/>'),
  { text: "Figure " },
  field("1", char("begin")),
  field("2", "<w:instrText> SEQ Figure </w:instrText>"),
  field("3", char("separate")),
  field("4", "<w:t>1</w:t>"),
  field("5", char("end")),
  mark("6", "struct:bookmark", '<w:bookmarkEnd w:id="1"/>'),
  { text: ": Costs per month" },
  { ph: { id: "7", type: "struct:break", subType: "openxml:br", data: "<w:br/>", equiv: "\n" } },
];
const SHOWN = "Figure 1: Costs per month";

const tree = (source: Run[], more: Partial<ContentTree["root"][number]> = {}): ContentTree => ({
  format: "openxml",
  root: [{ kind: "block", id: "b1", name: "p", source, ...more }],
  stats: { layers: 0, groups: 0, blocks: 1, data: 0, media: 0, runs: source.length },
});

/** The text on the page, with no chip and no line end drawn beside it. */
function expectShown(root: HTMLElement, text = SHOWN) {
  expect(root.textContent).toContain(text);
  expect(root.textContent).not.toMatch(/styled text|field|bookmark|line break/i);
  expect(root.querySelector("br, [data-code]")).toBeNull();
}

describe("a field of a Word document", () => {
  it("shows its result in the document", () => {
    const node = { role: "paragraph", runs: CAPTION };
    expectShown(render(<RenderedDocument node={node} />).container);
    expectShown(render(<FormatPreview tree={tree(CAPTION)} />).container);
  });

  it("shows its result in a table of texts and in a text on its own", () => {
    expectShown(render(<KeyedTable tree={tree(CAPTION)} />).container);
    expectShown(render(<RunText runs={CAPTION as ModelRun[]} />).container);
    expect(runSummary(CAPTION)).toBe(SHOWN);
  });

  it("takes no room in the text a mark is measured in", () => {
    expect(runsText(CAPTION)).toBe("Figure : Costs per month");
    const codes = runsCodes(CAPTION);
    expect(codes.map(({ offset, span }) => [offset, span.page_text])).toEqual([[7, "1"]]);
    // "Costs" is at 9 in that text, whatever the page shows before it.
    const marked = tree(CAPTION, {
      overlays: [
        {
          type: "qa",
          side: "source",
          spans: [
            {
              id: "o1",
              range: { kind: "range", start: { run: 8, offset: 2 }, end: { run: 8, offset: 7 } },
              text: "Costs",
              props: { message: "Say it" },
            },
          ],
        },
      ],
    } as Partial<ContentTree["root"][number]>);
    const { container } = render(<FormatPreview tree={marked} />);
    const words = [...container.querySelectorAll("mark")];
    expect(words.map((m) => m.textContent)).toEqual(["Costs"]);
    expect(container.textContent).toContain(SHOWN);
  });

  it("is named where a chip stands for it in an editor", () => {
    const label = (run: Run) =>
      semanticLabel({
        span_type: "placeholder",
        type: run.ph!.type!,
        sub_type: run.ph!.subType,
        id: run.ph!.id!,
        data: run.ph!.data!,
      });
    expect(label(CAPTION[2])).toBe("Field");
    expect(label(CAPTION[5])).toBe("1");
    expect(label(CAPTION[0])).toBe("Bookmark");
  });

  it("says field while Word has not worked it out", () => {
    const page = [{ text: "Page " }, field("1", char("begin")), field("2", char("end"))];
    const { container } = render(<RenderedDocument node={{ role: "paragraph", runs: page }} />);
    expect(container.textContent).toMatch(/^Page\s+field\s*$/);
  });
});

describe("a line break", () => {
  const lines = [{ text: "First" }, CAPTION[9], { text: "Second" }];

  it("ends the line with nothing drawn for it", () => {
    for (const { container } of [
      render(<RenderedDocument node={{ role: "paragraph", runs: lines }} />),
      render(<RunText runs={lines as ModelRun[]} />),
    ]) {
      expect(container.querySelectorAll("br")).toHaveLength(1);
      expect(container.textContent).toBe("FirstSecond");
    }
  });

  it("keeps its chip where a mark is about it", () => {
    const [code] = runsCodes(lines);
    const { container } = render(<InlineCodeChip code={code} marked />);
    expect(container.textContent).not.toBe("");
    expect(container.querySelector("br")).not.toBeNull();
  });
});
