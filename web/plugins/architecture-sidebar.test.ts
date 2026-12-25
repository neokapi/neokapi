import { describe, expect, it } from "vite-plus/test";
import { architectureItems, DECISIONS, NOTES, type Doc } from "./architecture-sidebar";

const doc = (path: string, title: string, position: number, architecture?: unknown) =>
  ({
    id: path.replace(/\.mdx?$/, ""),
    source: `@site/docs/${path}`,
    title,
    sidebarPosition: position,
    frontMatter: { architecture },
  }) as unknown as Doc;

const decisions = [
  doc(`${DECISIONS}/README.md`, "Architecture", 0),
  doc(`${DECISIONS}/engine/tools.md`, "Tools", 2),
  doc(`${DECISIONS}/engine/formats.md`, "Formats", 1),
  doc(`${DECISIONS}/basis/model.md`, "The model", 1),
];
const areas = {
  [`${DECISIONS}/engine`]: { label: "Engine", key: "architecture-engine", position: 2 },
  [`${DECISIONS}/basis`]: { label: "Basis", key: "architecture-basis", position: 1 },
};

/** The menu as indented lines; `->` marks a link to a page that stands elsewhere. */
function lines(items: ReturnType<typeof architectureItems>, depth = 0): string[] {
  return items.flatMap((item) => {
    const mark = item.type === "ref" ? "-> " : "";
    const line = "  ".repeat(depth) + mark + ("label" in item ? item.label : "");
    return item.type === "category" ? [line, ...lines(item.items, depth + 1)] : [line];
  });
}

describe("the Architecture menu", () => {
  it("lists areas, decisions and notes in their order, a shared note once as a page", () => {
    const notes = [
      doc(`${NOTES}/README.md`, "All notes", 0),
      doc(`${NOTES}/engine/writers.md`, "Writers (core/format)", 2, [
        "../../architecture/engine/formats.md",
        "../../architecture/engine/tools.md",
      ]),
      doc(`${NOTES}/engine/readers.md`, "Readers", 1, "../../architecture/engine/formats.md"),
    ];
    expect(lines(architectureItems([...notes, ...decisions], areas))).toEqual([
      "Basis",
      "  The model",
      "Engine",
      "  Formats",
      "    Readers",
      "    Writers",
      "  Tools",
      "    -> Writers",
    ]);
  });

  it("keeps a note that implements no decision", () => {
    const alone = doc(`${NOTES}/repo/assets.md`, "Assets", 1, "none");
    expect(lines(architectureItems([alone, ...decisions], areas)).slice(-2)).toEqual([
      "Other notes",
      "  Assets",
    ]);
  });

  it("refuses a note whose decision does not exist", () => {
    const lost = doc(`${NOTES}/engine/x.md`, "X", 1, "../../architecture/engine/gone.md");
    expect(() => architectureItems([lost, ...decisions], areas)).toThrow("engine/gone.md");
  });
});
