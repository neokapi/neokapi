// @vitest-environment jsdom
//
// Putting right what a check found, in the document it was found in: what a
// reader is told a fix does, what is sent, and what the text says afterwards.
import type { PassageAddress } from "@neokapi/contract-types";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { DocumentView, type DocumentPanel } from "../components/passage";
import { useFixableDocument, type FixableOptions } from "../stories/preview/fixes";
import { DOC } from "../stories/preview/passages";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

type Sent = ReturnType<typeof useFixableDocument>["sent"];

function open(options: FixableOptions = {}, block = "b3") {
  let sent!: Sent;
  const went = vi.fn();
  function Page() {
    const doc = useFixableDocument(options);
    const [at, setAt] = React.useState<PassageAddress>({ doc: DOC, block });
    sent = doc.sent;
    return (
      <DocumentView
        at={at}
        read={doc.read}
        fixes={doc.fixes}
        onPlace={(to) => {
          went(to);
          setAt(to);
        }}
      />
    );
  }
  render(<Page />);
  return { sent: () => sent.current, went };
}

const unit = (block: string) =>
  document.querySelector<HTMLElement>(`[data-passage-unit*="${block}"]`)!;
/** What stands beneath a text: each fix as "words → words: what became of it". */
const lines = (block: string) =>
  [...unit(block).querySelectorAll<HTMLElement>("[data-passage-fix]")].map((li) => {
    const said = li.querySelector("[role=status]")?.textContent;
    const [from, to] = [li.querySelector("del")!, li.querySelector("ins")!];
    return `${from.textContent} → ${to.textContent}${said ? `: ${said}` : ""}`;
  });
const fix = (block: string, words: RegExp) =>
  within(unit(block)).getByRole<HTMLButtonElement>("button", { name: words });

describe("a fix at its text", () => {
  it("says which words it replaces with which, beneath the text they are in", async () => {
    open({ how: "write" });
    await screen.findByText("Invoices");
    expect(lines("b2")).toEqual(["Login → Sign in", "utilize → use"]);
    expect(lines("b3")).toEqual([]);
    expect(lines("b4")).toEqual(["utilize → use"]);
    // One in a table stands in its cell.
    expect(lines("c11")).toEqual(["utilize → use"]);
    expect(unit("c11").closest("td")).toBeTruthy();
    expect(fix("b2", /write “Sign in” in place of “Login”/)).toBeTruthy();
  });

  it("writes the operation its mark carries, and shows the text afterwards", async () => {
    const { sent, went } = open({ how: "write", outdated: 2 });
    await screen.findByText("Invoices");
    fireEvent.click(fix("b2", /in place of “utilize”/));
    await waitFor(() =>
      expect(lines("b2")).toEqual([
        "Login → Sign in",
        "utilize → use: Fixed. 2 translations need an update.",
      ]),
    );
    expect(sent()).toHaveLength(1);
    expect(sent()[0]).toMatchObject([{ op: "replace_text", at: { doc: DOC, block: "b2" } }]);
    await waitFor(() =>
      expect(unit("b2").textContent).toContain("then use the export to download them."),
    );
    // Fixing a text is no step to another place, and the keyboard stays with it.
    expect(went).not.toHaveBeenCalled();
    expect(unit("b2").contains(document.activeElement)).toBe(true);
  });

  it("waits with the next fix of a text until the last one is in the text", async () => {
    open({ how: "write", wait: 30 });
    await screen.findByText("Invoices");
    fireEvent.click(fix("b2", /in place of “Login”/));
    expect(fix("b2", /in place of “utilize”/).disabled).toBe(true);
    expect(fix("b4", /in place of “utilize”/).disabled).toBe(false);
    await waitFor(() => expect(fix("b2", /in place of “utilize”/).disabled).toBe(false));
    fireEvent.click(fix("b2", /in place of “utilize”/));
    await waitFor(() =>
      expect(unit("b2").textContent).toMatch(/^Sign in to see your invoices, then use the export/),
    );
    expect(lines("b2")).toEqual(["Login → Sign in: Fixed", "utilize → use: Fixed"]);
  });

  it("holds the text it changes where it is on the screen, and not the place", async () => {
    open({ how: "write" }, "b4");
    await screen.findByText("Invoices");
    // Fixing the text above it makes room, and the place moves up a line.
    const plain = Element.prototype.getBoundingClientRect;
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (
      this: Element,
    ) {
      if (this !== unit("b4")) return plain.call(this);
      return new DOMRect(0, unit("b2").textContent!.startsWith("Login") ? 200 : 170, 500, 20);
    });
    const scrolled = vi.fn();
    const page = Object.assign(document.createElement("div"), { scrollBy: scrolled });
    Object.defineProperty(document, "scrollingElement", { configurable: true, value: page });
    fireEvent.click(fix("b2", /in place of “Login”/));
    await waitFor(() => expect(unit("b2").textContent).toMatch(/^Sign in/));
    expect(scrolled).not.toHaveBeenCalled();
    Reflect.deleteProperty(document, "scrollingElement");
  });

  it("says why a fix was turned down, and lets the reader send it again", async () => {
    open({ how: "write", refuse: "Somebody changed this text." });
    await screen.findByText("Invoices");
    fireEvent.click(fix("b4", /in place of “utilize”/));
    expect((await screen.findByRole("alert")).textContent).toBe("Somebody changed this text.");
    expect(lines("b4")).toEqual(["utilize → use"]);
    expect(fix("b4", /in place of “utilize”/).disabled).toBe(false);
  });

  it("suggests the changes of a text together, for a reader who may not write them", async () => {
    const { sent } = open({ how: "propose" });
    await screen.findByText("Invoices");
    fireEvent.click(fix("b2", /Suggest these changes/));
    await waitFor(() =>
      expect(lines("b2")).toEqual([
        "Login → Sign in: Suggested. It waits for approval.",
        "utilize → use: Suggested. It waits for approval.",
      ]),
    );
    expect(sent().map((ops) => ops.length)).toEqual([2]);
    expect(unit("b2").textContent).toContain("Login to see your invoices");
    expect(within(unit("b2")).queryByRole("button", { name: /Suggest/ })).toBeNull();
    expect(fix("b4", /Suggest this change/)).toBeTruthy();
  });

  it("offers nothing to a reader who may do neither, who still sees what was found", async () => {
    open();
    await screen.findByText("Invoices");
    expect(document.querySelector("[data-passage-fix]")).toBeNull();
    expect(screen.queryByRole("button", { name: /Fix|Suggest/ })).toBeNull();
    expect(unit("b2").querySelectorAll("[data-passage-mark]").length).toBeGreaterThan(0);
  });
});

describe("the panel of a document", () => {
  const panel: DocumentPanel = {
    label: "Rules",
    render: (close) => (
      <button type="button" onClick={close}>
        Address the reader as you.
      </button>
    ),
  };
  function page(width: number) {
    vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(width);
    function Page() {
      const { read } = useFixableDocument();
      return <DocumentView at={{ doc: DOC }} read={read} onPlace={() => {}} panel={panel} />;
    }
    render(<Page />);
  }

  it("stands beside the text where the page has room", async () => {
    page(1100);
    await screen.findByText("Invoices");
    expect(screen.getByRole("complementary", { name: "Rules" }).textContent).toBe(
      "Address the reader as you.",
    );
    expect(screen.queryByRole("button", { name: "Rules" })).toBeNull();
  });

  it("opens from one button where it has none, and leads back to the text", async () => {
    page(366);
    await screen.findByText("Invoices");
    expect(screen.queryByText("Address the reader as you.")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Rules" }));
    const sheet = await screen.findByRole("dialog", { name: "Rules" });
    expect(sheet.closest("[data-sensitive]")).toBeTruthy();
    fireEvent.click(within(sheet).getByText("Address the reader as you."));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });
});
