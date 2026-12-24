// @vitest-environment jsdom
//
// The codes a text does not hold yet, and where a press puts one.
import { fireEvent, render, screen } from "@testing-library/react";
import {
  $createParagraphNode,
  $createTextNode,
  $getRoot,
  $getSelection,
  $isRangeSelection,
  createEditor,
  type TextNode,
} from "lexical";
import { describe, expect, it, vi } from "vite-plus/test";
import { MissingCodes, missingSpans } from "../components/editor/MissingCodes";
import { $placeCodes } from "../components/editor/placeCodes";
import { $createTagChipNode, $isTagChipNode, TagChipNode } from "../components/editor/TagChipNode";
import { validateTags } from "../components/editor/tagSemantics";
import type { SpanInfo } from "../types/span";

const code = (
  span_type: SpanInfo["span_type"],
  id: string,
  type: string,
  over: Partial<SpanInfo> = {},
): SpanInfo => ({ span_type, id, type, data: "", ...over });

const bold = [code("opening", "1", "fmt:bold"), code("closing", "1", "fmt:bold")] as const;
const link = [
  code("opening", "2", "link:hyperlink"),
  code("closing", "2", "link:hyperlink"),
] as const;
const count = code("placeholder", "3", "code:variable", { equiv_text: "count" });
const dash = code("placeholder", "4", "code:entity", { display_text: "—" });

describe("the codes a text does not hold", () => {
  it("are the ones of the original that are not in it", () => {
    expect(missingSpans([...bold, count], [bold[0], bold[1]])).toEqual([count]);
    expect(missingSpans([...bold, count], [...bold, count])).toEqual([]);
    expect(missingSpans([...bold], [bold[0]])).toEqual([bold[1]]);
  });

  it("are told by their type where the text numbers them in its own way", () => {
    const own = bold.map((s) => ({ ...s, id: "b7" }));
    expect(missingSpans([...bold, count], own)).toEqual([count]);
    // One of two links, and the text says which.
    const second = link.map((s) => ({ ...s, id: "5" }));
    expect(missingSpans([...link, ...second], second)).toEqual([...link]);
  });

  it("are never a character reference, which a person writes as they like", () => {
    expect(missingSpans([dash], [])).toEqual([]);
    const written = code("placeholder", "4", "code:html", { data: "&mdash;" });
    expect(missingSpans([written], [])).toEqual([]);
    expect(validateTags([dash], []).errors).toEqual([]);
  });

  it("stand in a row, a pair together, and give what is pressed", () => {
    const onPlace = vi.fn();
    const { rerender } = render(
      <MissingCodes wanted={[...bold, ...link, count]} held={[link[0]]} onPlace={onPlace} />,
    );
    const row = screen.getByRole("group", { name: "Codes that are missing" });
    const names = [...row.querySelectorAll("button")].map((b) => b.getAttribute("aria-label"));
    expect(names).toEqual(["Insert Bold", "Insert Hyperlink", "Insert count"]);
    for (const b of row.querySelectorAll("button")) fireEvent.click(b);
    expect(onPlace.mock.calls).toEqual([[[...bold]], [[link[1]]], [[count]]]);
    rerender(<MissingCodes wanted={[...bold]} held={[...bold]} onPlace={onPlace} />);
    expect(screen.queryByRole("group")).toBeNull();
  });
});

describe("placing a code", () => {
  /** A text of `words`, with a chip for each span among them, changed and read back. */
  function edited(content: (string | SpanInfo)[], change: (texts: TextNode[]) => void): string {
    const editor = createEditor({
      nodes: [TagChipNode],
      onError: (e) => {
        throw e;
      },
    });
    editor.update(
      () => {
        const paragraph = $createParagraphNode();
        $getRoot().append(paragraph);
        const nodes = content.map((c) =>
          typeof c === "string" ? $createTextNode(c) : $createTagChipNode(c),
        );
        paragraph.append(...nodes);
        change(nodes.filter((n) => !$isTagChipNode(n)) as TextNode[]);
        // What is typed next.
        const now = $getSelection();
        if ($isRangeSelection(now)) now.insertText("|");
      },
      { discrete: true },
    );
    return editor.getEditorState().read(() =>
      $getRoot()
        .getFirstChildOrThrow<ReturnType<typeof $createParagraphNode>>()
        .getChildren()
        .map((n) =>
          $isTagChipNode(n)
            ? `<${n.getSpanInfo().span_type === "closing" ? "/" : ""}${n.getSpanInfo().id}>`
            : n.getTextContent(),
        )
        .join(""),
    );
  }

  it("puts it at the cursor, and the cursor after it", () => {
    expect(
      edited(["You have files"], ([text]) => {
        text.select(9, 9);
        $placeCodes([count]);
      }),
    ).toBe("You have <3>|files");
  });

  it("puts a pair at the cursor, and the cursor between its halves", () => {
    expect(
      edited(["Read "], ([text]) => {
        text.select(5, 5);
        $placeCodes([...bold]);
      }),
    ).toBe("Read <1>|</1>");
  });

  it.each([
    ["forward", 5, 9],
    ["backward", 9, 5],
  ])("puts a pair around the words selected %s", (_, from, to) => {
    expect(
      edited(["Read this now"], ([text]) => {
        text.select(from, to);
        $placeCodes([...bold]);
      }),
    ).toBe("Read <1>this</1>| now");
  });

  it("puts a pair around words at the start, and keeps the codes among them", () => {
    expect(
      edited(["Read ", count, " now"], ([first, last]) => {
        const selection = first.select(0, 0);
        selection.focus.set(last.getKey(), 4, "text");
        $placeCodes([...bold]);
      }),
    ).toBe("<1>Read <3> now</1>|");
  });

  it("keeps the words that are selected when one code goes in", () => {
    const one = (span: SpanInfo) =>
      edited(["Read this now"], ([text]) => {
        text.select(5, 9);
        $placeCodes([span]);
      });
    expect(one(bold[0])).toBe("Read <1>|this now");
    expect(one(bold[1])).toBe("Read this</1>| now");
  });

  it("puts it at the end of a text the person has not been in", () => {
    expect(edited(["Read this"], () => $placeCodes([count]))).toBe("Read this<3>|");
  });
});
