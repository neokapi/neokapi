// @vitest-environment jsdom
// A workbook: one text in several cells, cells that are hidden, and the texts
// of the file that no sheet shows.
import type { Passage, PassageAddress } from "@neokapi/contract-types";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { PassageView } from "../components/passage";
import { passage, repeatedCell, unit, workbook } from "../stories/preview/passages";

afterEach(cleanup);

const at = (id: string) =>
  within(document.querySelector<HTMLElement>(`[data-passage-unit="${id}"]`)!);
const place = () => within(document.querySelector<HTMLElement>("[data-passage-place]")!);
const OTHERS = "Other texts in this file";

describe("PassageView: a workbook", () => {
  it("shows a text in each of its cells, and says at the first how many others there are", () => {
    render(<PassageView passage={workbook} />);
    for (const id of ["plan:2:2", "plan:3:2", "old:1:2"]) {
      expect(document.querySelector(`[data-passage-unit="${id}"]`)?.textContent).toContain(
        "Marit på vakt",
      );
    }
    expect(place().getByText("Also in 2 other cells")).toBeTruthy();
    // What is recorded about the text is on the first of them alone.
    expect(document.querySelectorAll("[data-passage-mark]")).toHaveLength(1);
  });

  it("goes to the first cell from any other", () => {
    const onPlace = vi.fn<(at: PassageAddress) => void>();
    const ref = { doc: workbook.ref.doc, block: "plan:4:1", edition: "nb" };
    render(<PassageView passage={{ ...workbook, ref }} onPlace={onPlace} />);
    fireEvent.click(at("old:1:2").getByText("Marit på vakt"));
    expect(onPlace).toHaveBeenLastCalledWith({ ...ref, block: "plan:2:2" });
  });

  it("goes past the cells that repeat a text with the arrow keys", () => {
    const onPlace = vi.fn<(at: PassageAddress) => void>();
    const ref = { doc: workbook.ref.doc, block: "plan:3:1", edition: "nb" };
    render(<PassageView passage={{ ...workbook, ref }} onPlace={onPlace} />);
    const from = document.querySelector<HTMLElement>("[data-passage-place]")!;
    fireEvent.keyDown(from, { key: "ArrowDown" });
    expect(onPlace).toHaveBeenLastCalledWith({ ...ref, block: "plan:3:3" });
  });

  it("opens at a cell that repeats a text, and leads to the text", () => {
    const onPlace = vi.fn<(at: PassageAddress) => void>();
    render(<PassageView passage={repeatedCell} onPlace={onPlace} />);
    expect(place().getByText("The same text as in an earlier cell")).toBeTruthy();
    expect(place().queryByText("The same in every language")).toBeNull();
    fireEvent.click(place().getByRole("button", { name: "Go to that cell" }));
    expect(onPlace).toHaveBeenLastCalledWith({ ...repeatedCell.ref, block: "plan:2:2" });
  });

  it("says what is hidden, once for a row and for a sheet", () => {
    render(<PassageView passage={workbook} />);
    const said = screen
      .getAllByText("Hidden")
      .map((e) => e.closest("[data-passage-unit]")?.getAttribute("data-passage-unit"));
    expect(said).toEqual(["plan:3:1", "tab:old"]);
    cleanup();
    render(<PassageView passage={repeatedCell} />);
    expect(place().getByText("Hidden in the document")).toBeTruthy();
  });

  it("puts the texts that no sheet shows after the sheets, under a heading", () => {
    render(<PassageView passage={workbook} />);
    const heading = screen.getByRole("heading", { name: OTHERS });
    const after = [...document.querySelectorAll("[data-passage-unit]")]
      .filter((u) => heading.compareDocumentPosition(u) & Node.DOCUMENT_POSITION_FOLLOWING)
      .map((u) => u.getAttribute("data-passage-unit"));
    expect(after).toEqual(["left", "title"]);
  });

  it("has no such heading over the head of a web page or of a chapter", () => {
    const head = (id: string) => unit(id, "paragraph", id, { outside: true });
    const body = (id: string) => unit(id, "paragraph", id);
    const page = (units: Passage["units"], more_before = false) =>
      passage({
        units,
        container: { kind: "document", title: "Alerts", more_before, more_after: false },
      });
    render(<PassageView passage={page([head("t1"), body("p1"), head("t2"), body("p2")])} />);
    expect(screen.queryByText(OTHERS)).toBeNull();
    cleanup();
    render(<PassageView passage={page([head("t1")])} />);
    expect(screen.queryByText(OTHERS)).toBeNull();
    cleanup();
    // The rest of a long list, with the page before it not read yet.
    render(<PassageView passage={page([head("t1")], true)} />);
    expect(screen.getByText(OTHERS)).toBeTruthy();
  });
});
