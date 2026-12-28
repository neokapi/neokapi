// @vitest-environment jsdom
//
// The document page as a reader uses it: open at a place, go on to another,
// read further, and take a link to a place or to words of it.
import type { Passage, PassageAddress, PassageUnit } from "@neokapi/contract-types";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import {
  DocumentView,
  type DocumentPanel,
  PassageAt,
  type PassageRead,
  type PlaceText,
} from "../components/passage";
import { chosenWords } from "../components/passage/selection";
import { longDocument, readerOf } from "../stories/preview/documents";
import { DOC, mark, text, unit, variable, wordsAt } from "../stories/preview/passages";

afterEach(() => {
  cleanup();
  document.getSelection()?.removeAllRanges();
  vi.unstubAllGlobals();
});

const place = () => document.querySelector<HTMLElement>("[data-passage-place]")!;
const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key });
const units = () => document.querySelectorAll("[data-passage-unit]").length;
const linkOf = (at: PassageAddress) => JSON.stringify(at);

/** The page a host has: its address follows the reader. */
function Page({
  open,
  read,
  went,
}: {
  open: PassageAddress;
  read: PassageRead;
  went?: (at: PassageAddress) => void;
}) {
  const [at, setAt] = React.useState(open);
  return (
    <DocumentView
      at={at}
      read={read}
      linkOf={linkOf}
      onPlace={(next) => {
        went?.(next);
        setAt(next);
      }}
    />
  );
}

/** Selects part of what the place says, by its characters on screen. */
function select(words: string, saying = 1) {
  const drawn = place().querySelector("[data-passage-side]")!;
  const nodes = document.createTreeWalker(drawn, NodeFilter.SHOW_TEXT);
  let left = saying;
  for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
    const said = node.textContent ?? "";
    for (let at = said.indexOf(words); at >= 0; at = said.indexOf(words, at + 1)) {
      if (--left > 0) continue;
      const range = document.createRange();
      range.setStart(node, at);
      range.setEnd(node, at + words.length);
      const selection = document.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
      act(() => void document.dispatchEvent(new Event("selectionchange")));
      return;
    }
  }
  throw new Error(`"${words}" is not on screen`);
}

describe("DocumentView", () => {
  let copied: string[] = [];
  const clipboard = (writeText: (text: string) => Promise<void>) =>
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
  beforeEach(() => {
    copied = [];
    clipboard((link) => {
      copied.push(link);
      return Promise.resolve();
    });
  });
  const copy = async (name: string) => {
    fireEvent.click(await screen.findByRole("button", { name }));
    return JSON.parse(copied[copied.length - 1]) as PassageAddress;
  };

  it("opens the document at the place, under the document's own name", async () => {
    const { read, asked } = readerOf(longDocument);
    render(<Page open={{ doc: DOC, block: "p-12" }} read={read} />);
    await waitFor(() => expect(place()?.textContent).toContain("reads the log of export 12"));
    expect(asked).toHaveLength(1);
    expect(asked[0]).toMatchObject({ ref: { doc: DOC, block: "p-12" }, extent: "document" });
    await waitFor(() => expect(document.querySelector("h1")?.textContent).toBe("Alerts"));
    expect(screen.getByText(DOC)).toBeTruthy();
  });

  it("says how a translation stands, and nothing of the kind on the original", async () => {
    const stands = { source: text("Send an alert.", { status: "authored" }) };
    const edition = text("Send et varsel.", { status: "translated" });
    const { read } = readerOf([unit("p1", "paragraph", "", { ...stands, edition })], { marks: [] });
    const { rerender } = render(<Page open={{ doc: DOC, block: "p1" }} read={read} />);
    await waitFor(() => expect(place()?.textContent).toBe("Send an alert.Copy link"));
    rerender(<Page key="nb" open={{ doc: DOC, block: "p1", edition: "nb" }} read={read} />);
    await waitFor(() => expect(place()?.textContent).toContain("Send et varsel."));
    expect(place()?.textContent).toContain("Translated");
  });

  it("gives the panel beside it the text at the place", async () => {
    const { read } = readerOf(longDocument);
    const panel = {
      label: "About",
      render: vi.fn((_: () => void, at?: PlaceText) => at?.ref.block),
    };
    render(<DocumentView at={{ doc: DOC }} read={read} onPlace={vi.fn()} panel={panel} />);
    fireEvent.click(await screen.findByRole("button", { name: "About" }));
    expect(panel.render.mock.lastCall?.[1]).toBeUndefined();
    cleanup();
    render(
      <DocumentView at={{ doc: DOC, block: "p-12" }} read={read} onPlace={vi.fn()} panel={panel} />,
    );
    fireEvent.click(await screen.findByRole("button", { name: "About" }));
    expect(await screen.findByText("p-12")).toBeTruthy();
  });

  it("goes on from the text once the panel over it is gone", async () => {
    const { read } = readerOf(longDocument);
    let open: boolean | undefined;
    const next = vi.fn(() => {
      open = !!screen.queryByRole("dialog");
      place().focus();
    });
    const panel: DocumentPanel = {
      label: "About",
      render: (close, _, closeThen) => (
        <>
          <button onClick={close}>Close it</button>
          <button onClick={() => closeThen(next)}>Go on</button>
        </>
      ),
    };
    render(
      <DocumentView at={{ doc: DOC, block: "p-12" }} read={read} onPlace={vi.fn()} panel={panel} />,
    );
    const about = await screen.findByRole("button", { name: "About" });
    fireEvent.click(about);
    fireEvent.click(await screen.findByRole("button", { name: "Go on" }));
    await waitFor(() => expect(next).toHaveBeenCalledOnce());
    expect(open).toBe(false);
    expect(document.activeElement).toBe(place());
    // Closed without going on, the focus is back at the button it came from.
    fireEvent.click(about);
    fireEvent.click(await screen.findByRole("button", { name: "Close it" }));
    await waitFor(() => expect(document.activeElement).toBe(about));
    expect(next).toHaveBeenCalledOnce();
  });

  it("goes on to a text that is on screen without reading it again", async () => {
    const { read, asked } = readerOf(longDocument);
    const went = vi.fn();
    render(<Page open={{ doc: DOC, block: "p-12" }} read={read} went={went} />);
    fireEvent.click(await screen.findByText(/reads the log of export 13/));
    expect(went).toHaveBeenCalledExactlyOnceWith({ doc: DOC, block: "p-13" });
    expect(place()?.textContent).toContain("export 13");
    expect(document.querySelectorAll("[data-passage-place]")).toHaveLength(1);
    expect(asked).toHaveLength(1);
  });

  it("goes on with the arrow keys, and the focus goes along", async () => {
    const { read, asked } = readerOf(longDocument);
    render(<Page open={{ doc: DOC, block: "p-12" }} read={read} />);
    await waitFor(() => expect(place()).toBeTruthy());
    place().focus();
    press("ArrowDown");
    expect(place()?.textContent).toContain("Read the log from the top.");
    expect(document.activeElement).toBe(place());
    press("ArrowUp");
    press("ArrowUp");
    expect(place()?.textContent).toContain("When export 12 stops");
    expect(document.activeElement).toBe(place());
    expect(asked).toHaveLength(1);
  });

  it("takes the focus along for a key pressed the moment the page is there", async () => {
    const { read } = readerOf(longDocument);
    render(<Page open={{ doc: DOC, block: "p-12" }} read={read} />);
    // waitFor looks as soon as the page is drawn, before React runs its effects.
    let pressed = false;
    await waitFor(() => {
      expect(place()).toBeTruthy();
      if (pressed) return;
      pressed = true;
      place().focus();
      press("ArrowDown");
    });
    expect(place()?.textContent).toContain("Read the log from the top.");
    expect(document.activeElement).toBe(place());
  });

  it("moves the page as little as it can for the reader, and shows what is around a place it is led to", async () => {
    const { read } = readerOf(longDocument);
    // Where each text stands on a page of 768 px.
    const tops: Record<string, number> = { "p-11": 100, "p-12": 300, "p-13": 760, "p-14": 1400 };
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
      this: HTMLElement,
    ) {
      return new DOMRect(0, tops[this.dataset.passageUnit ?? ""] ?? 0, 600, 40);
    });
    const moved: unknown[] = [];
    Element.prototype.scrollIntoView ??= () => {};
    vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation((to) => {
      moved.push((to as ScrollIntoViewOptions).block);
    });
    const led = (block: string) => fireEvent.click(screen.getByRole("button", { name: block }));
    function Led() {
      const [at, setAt] = React.useState<PassageAddress>({ doc: DOC, block: "p-12" });
      return (
        <>
          {["p-11", "p-14"].map((block) => (
            <button key={block} onClick={() => setAt({ doc: DOC, block })}>
              {block}
            </button>
          ))}
          <DocumentView at={at} read={read} onPlace={setAt} />
        </>
      );
    }
    render(<Led />);
    await waitFor(() => expect(moved).toEqual(["center"]));
    fireEvent.click(screen.getByText(/reads the log of export 13/));
    expect(moved).toEqual(["center", "nearest"]);
    led("p-14");
    expect(moved).toEqual(["center", "nearest", "center"]);
    led("p-11");
    expect(place()?.textContent).toContain("export 11");
    expect(moved).toHaveLength(3);
    vi.restoreAllMocks();
  });

  it("lets the keys start at the top of a document opened without a place", async () => {
    const { read } = readerOf(longDocument);
    render(<Page open={{ doc: DOC }} read={read} />);
    await waitFor(() => expect(units()).toBe(40));
    const first = document.querySelector<HTMLElement>("[data-passage-unit]")!;
    expect(document.querySelectorAll('[data-passage-unit][tabindex="0"]')).toHaveLength(1);
    first.focus();
    press("ArrowDown");
    expect(place()?.textContent).toContain("Alerts");
    expect(document.activeElement).toBe(place());
    press("ArrowDown");
    expect(place()?.textContent).toContain("Send an alert");
  });

  it("opens the details of a mark without making its text the place", async () => {
    const { read } = readerOf(longDocument);
    render(<Page open={{ doc: DOC, block: "p-13" }} read={read} />);
    await screen.findByText(/reads the log of export 13/);
    const marked = document.querySelector('[data-passage-unit$="p-12"]')!;
    fireEvent.click(marked.querySelector("button, [role=button]")!);
    expect(await screen.findByText(/on call, not on duty/)).toBeTruthy();
    fireEvent.click(screen.getByText(/on call, not on duty/));
    expect(place()?.textContent).toContain("export 13");
  });

  it("keeps the place when what is recorded comes later, on a text edited since", async () => {
    const { read } = readerOf(longDocument);
    const now = text("Edited since.", { rev: "r:1111111111111111" });
    const edited = longDocument.map((u) => (u.ref.block === "p-12" ? { ...u, source: now } : u));
    const later = readerOf(edited);
    const twice: PassageRead = (request) => (request.marks ? read(request) : later.read(request));
    const Host = () => {
      const [at, setAt] = React.useState<PassageAddress>({ doc: DOC, block: "p-12" });
      return <DocumentView at={at} read={twice} textFirst onPlace={setAt} />;
    };
    render(<Host />);
    fireEvent.click(await screen.findByText(/reads the log of export 13/));
    expect(await screen.findByText("Edited since.")).toBeTruthy();
    expect(place()?.textContent).toContain("export 13");
  });

  it("reads a place that is not on screen, and what it reads has its name", async () => {
    const { read, asked } = readerOf(longDocument);
    const { rerender } = render(
      <DocumentView at={{ doc: DOC, block: "p-12" }} read={read} onPlace={() => {}} />,
    );
    await waitFor(() => expect(place()?.textContent).toContain("export 12"));
    rerender(<DocumentView at={{ doc: DOC, block: "p-39" }} read={read} onPlace={() => {}} />);
    await waitFor(() => expect(place()?.textContent).toContain("export 39"));
    expect(asked).toHaveLength(2);
  });

  it("opens from its start when the place has gone, and says so", async () => {
    const { read, asked } = readerOf(longDocument);
    render(<Page open={{ doc: DOC, block: "p-99", edition: "nb" }} read={read} />);
    expect(await screen.findByRole("heading", { name: "Send an alert" })).toBeTruthy();
    expect(place()).toBeNull();
    const said = "The block this link leads to is no longer in the document.";
    expect(screen.getByText(said)).toBeTruthy();
    expect(asked.map((r) => r.ref)).toEqual([
      { doc: DOC, block: "p-99", edition: "nb" },
      { doc: DOC, edition: "nb" },
    ]);
    // What comes after it is asked for without the text that is gone.
    fireEvent.click(screen.getByRole("button", { name: "Show more after" }));
    await waitFor(() => expect(asked).toHaveLength(3));
    expect(asked[2].ref).toEqual({ doc: DOC, edition: "nb" });
    expect(screen.getByText(said)).toBeTruthy();
    // Another text in it is a place like any other.
    fireEvent.click(screen.getByText(/reads the log of export 3/));
    await waitFor(() => expect(place()).toBeTruthy());
    expect(screen.queryByText(said)).toBeNull();
  });

  it("marks all of the page as content, its title and a place that is gone too", async () => {
    const { read } = readerOf(longDocument);
    const at = { doc: DOC, block: "p-99", words: "merger on Friday" };
    const { container } = render(<Page open={at} read={read} />);
    await screen.findByText(/merger on Friday/);
    const outside = [...container.querySelectorAll("*")].filter(
      (el) => el.textContent && !el.closest("[data-sensitive]"),
    );
    expect(outside).toEqual([]);
    expect(document.querySelector("h1")?.closest("[data-sensitive]")).not.toBeNull();
  });

  describe("Copy link", () => {
    it("names the place, and the words a link opened it with", async () => {
      const { read } = readerOf(longDocument);
      render(<Page open={{ doc: DOC, block: "p-12", words: "the export" }} read={read} />);
      expect(await copy("Copy link")).toEqual({ doc: DOC, block: "p-12", words: "the export" });
      expect(await screen.findByRole("button", { name: "Link copied" })).toBeTruthy();
      fireEvent.click(screen.getByText(/reads the log of export 13/));
      expect(await copy("Copy link")).toEqual({ doc: DOC, block: "p-13" });
    });

    it("names the selected words, and which saying of them", async () => {
      const { read } = readerOf(longDocument);
      render(<Page open={{ doc: DOC, block: "p-13" }} read={read} />);
      await waitFor(() => expect(place()).toBeTruthy());
      select("first error");
      const words = "Copy link to these words";
      expect(await copy(words)).toEqual({ doc: DOC, block: "p-13", words: "first error" });
      select("export", 2);
      expect(await copy(words)).toEqual({
        doc: DOC,
        block: "p-13",
        words: "export",
        occurrence: 2,
      });
      act(() => {
        document.getSelection()!.removeAllRanges();
        document.dispatchEvent(new Event("selectionchange"));
      });
      expect(screen.queryByRole("button", { name: words })).toBeNull();
    });

    it("names words whose selection made their text the place", async () => {
      const { read } = readerOf(longDocument);
      render(<Page open={{ doc: DOC, block: "p-12" }} read={read} />);
      const other = await screen.findByText(/reads the log of export 13/);
      const range = document.createRange();
      range.setStart(other.firstChild!, 4);
      range.setEnd(other.firstChild!, 10);
      const told = new Promise((r) =>
        document.addEventListener("selectionchange", r, { once: true }),
      );
      document.getSelection()!.addRange(range);
      await told;
      fireEvent.click(other);
      expect(await copy("Copy link to these words")).toMatchObject({
        block: "p-13",
        words: "person",
      });
    });

    it("counts the words as the reader of the document does, across codes and marks", async () => {
      const runs = [
        { text: "Tell " },
        variable("1", "name"),
        { text: " to tell name twice. Tell" },
      ];
      const one: PassageUnit[] = [unit("p1", "paragraph", runs)];
      const marks = [mark("term", "p1", "say it", { span: wordsAt(runs, "to tell") })];
      const { read } = readerOf(one, { marks });
      render(<Page open={{ doc: DOC, block: "p1" }} read={read} />);
      await waitFor(() => expect(place()).toBeTruthy());
      // The chip of the variable says "name" too, and is no word of the text.
      const chip = place().querySelector("[data-inline-code]");
      expect(chip?.textContent).toContain("name");
      const said = [...place().querySelectorAll("[data-passage-side]")][0];
      const last = document.createTreeWalker(said, NodeFilter.SHOW_TEXT);
      let node = last.nextNode();
      while (node && !node.textContent?.includes("name twice")) node = last.nextNode();
      const range = document.createRange();
      const from = node!.textContent!.indexOf("name twice");
      range.setStart(node!, from);
      range.setEnd(node!, from + "name".length);
      document.getSelection()!.addRange(range);
      act(() => void document.dispatchEvent(new Event("selectionchange")));
      expect(await copy("Copy link to these words")).toMatchObject({ words: "name" });
      expect(copied[copied.length - 1]).not.toContain("occurrence");
      select("Tell", 2);
      expect(await copy("Copy link to these words")).toMatchObject({
        words: "Tell",
        occurrence: 2,
      });
    });

    it("names no words where the text is drawn as other than it is", () => {
      const drawn = document.body.appendChild(document.createElement("p"));
      drawn.textContent = "Send it … now";
      const range = document.createRange();
      range.selectNodeContents(drawn);
      const selection = document.getSelection()!;
      selection.addRange(range);
      expect(chosenWords(drawn, "Send it … now", selection)).toEqual({ words: "Send it … now" });
      expect(chosenWords(drawn, "Send it to Ada now", selection)).toBeUndefined();
      drawn.remove();
    });

    it("leaves the edition out for words of the original, and keeps it for its own", async () => {
      const both: PassageUnit[] = [
        unit("p1", "paragraph", "Send an alert.", { edition: text("Send et varsel.") }),
        unit("p2", "paragraph", "Wait for the answer.", {
          edition: { rev: "absent", runs: [] },
        }),
      ];
      const { read } = readerOf(both, { marks: [] });
      render(<Page open={{ doc: DOC, block: "p1", edition: "nb" }} read={read} />);
      await waitFor(() => expect(place()?.textContent).toContain("Send et varsel."));
      select("varsel");
      const words = "Copy link to these words";
      expect(await copy(words)).toEqual({ doc: DOC, block: "p1", edition: "nb", words: "varsel" });
      fireEvent.click(screen.getByText("Wait for the answer."));
      select("answer");
      expect(await copy(words)).toEqual({ doc: DOC, block: "p2", words: "answer" });
    });

    it("shows the link where the browser does not let the page copy it", async () => {
      clipboard(() => Promise.reject(new Error("not allowed")));
      const { read } = readerOf(longDocument);
      render(<Page open={{ doc: DOC, block: "p-12" }} read={read} />);
      fireEvent.click(await screen.findByRole("button", { name: "Copy link" }));
      const field = await screen.findByRole("textbox", { name: "Copy this link" });
      expect((field as HTMLInputElement).value).toBe(linkOf({ doc: DOC, block: "p-12" }));
      expect(document.activeElement).toBe(field);
    });
  });

  describe("reading on", () => {
    /** The edges of the document that are near the reader, as the browser tells of them. */
    let near: (() => void)[] = [];
    beforeEach(() => {
      near = [];
      vi.stubGlobal(
        "IntersectionObserver",
        class {
          constructor(private readonly tell: (entries: unknown[]) => void) {}
          readonly see = () => this.tell([{ isIntersecting: true }]);
          observe() {
            near.push(this.see);
          }
          disconnect() {
            near = near.filter((see) => see !== this.see);
          }
        },
      );
    });
    const comeNear = async (edge: "before" | "after") => {
      await waitFor(() => expect(near.length).toBeGreaterThan(0));
      await act(async () => near[edge === "before" ? 0 : near.length - 1]());
    };

    it("adds a page when the reader comes near the end of what is here", async () => {
      const { read, asked } = readerOf(longDocument);
      render(<Page open={{ doc: DOC, block: "p-12" }} read={read} />);
      await waitFor(() => expect(units()).toBe(40));
      await comeNear("after");
      await waitFor(() => expect(units()).toBe(80));
      expect(asked).toHaveLength(2);
      expect(place()?.textContent).toContain("export 12");
    });

    it("leaves the rest of a document to a press where it is not the page itself", async () => {
      const { read, asked } = readerOf(longDocument);
      render(<PassageAt at={{ doc: DOC, block: "p-12" }} read={read} extent="document" />);
      await waitFor(() => expect(units()).toBe(40));
      expect(near).toHaveLength(0);
      fireEvent.click(screen.getByRole("button", { name: "Show more after" }));
      await waitFor(() => expect(units()).toBe(80));
      expect(asked).toHaveLength(2);
      fireEvent.click(screen.getByText(/reads the log of export 13/));
      expect(place()?.textContent).toContain("export 12");
    });

    it("asks once for a page that cannot be read, and leaves the next try to the reader", async () => {
      const { read } = readerOf(longDocument);
      let tries = 0;
      const failing: PassageRead = (request) => {
        if (!request.cursor || tries++ > 0) return read(request);
        return Promise.reject(new Error("offline"));
      };
      render(<Page open={{ doc: DOC, block: "p-12" }} read={failing} />);
      await waitFor(() => expect(units()).toBe(40));
      await comeNear("after");
      await comeNear("after");
      expect(tries).toBe(1);
      fireEvent.click(screen.getByRole("button", { name: "Show more after" }));
      await waitFor(() => expect(units()).toBe(80));
    });

    it("keeps the page that is on its way when the reader goes on to another place", async () => {
      const { read } = readerOf(longDocument);
      let arrive = () => {};
      const slow: PassageRead = async (request) => {
        if (request.cursor) await new Promise<void>((r) => (arrive = r));
        return read(request);
      };
      render(<Page open={{ doc: DOC, block: "p-12" }} read={slow} />);
      await waitFor(() => expect(units()).toBe(40));
      await comeNear("after");
      fireEvent.click(screen.getByText(/reads the log of export 13/));
      await act(async () => arrive());
      await waitFor(() => expect(units()).toBe(80));
      expect(place()?.textContent).toContain("export 13");
    });

    it("reads again as far as the reader had come, and changes the text at once", async () => {
      const { read } = readerOf(longDocument);
      const view = (reader: PassageRead) => (
        <DocumentView at={{ doc: DOC, block: "p-12" }} read={reader} onPlace={() => {}} />
      );
      const { rerender } = render(view(read));
      await waitFor(() => expect(units()).toBe(40));
      await comeNear("after");
      await waitFor(() => expect(units()).toBe(80));
      const edited = longDocument.map((u) =>
        u.ref.block === "p-12" ? unit("p-12", "paragraph", "Edited since.") : u,
      );
      const seen = new Set<number>();
      const again = readerOf(edited, { marks: [] });
      const watched: PassageRead = async (request): Promise<Passage> => {
        seen.add(units());
        return again.read(request);
      };
      rerender(view(watched));
      await waitFor(() => expect(place()?.textContent).toContain("Edited since."));
      expect(units()).toBe(80);
      expect([...seen]).toEqual([80]);
    });

    it("reads again as far for a reader who has gone on while it was reading", async () => {
      const { read } = readerOf(longDocument);
      const view = (reader: PassageRead, block: string) => (
        <DocumentView at={{ doc: DOC, block }} read={reader} onPlace={() => {}} />
      );
      const { rerender } = render(view(read, "p-12"));
      await waitFor(() => expect(units()).toBe(40));
      await comeNear("after");
      await waitFor(() => expect(units()).toBe(80));
      const saying = (text: string) =>
        readerOf(
          longDocument.map((u) => (u.ref.block === "p-13" ? unit("p-13", "paragraph", text) : u)),
        ).read;
      let arrive = () => {};
      const first = saying("Edited once.");
      const slow: PassageRead = async (request) => {
        if (!request.cursor) await new Promise<void>((r) => (arrive = r));
        return first(request);
      };
      rerender(view(slow, "p-12"));
      rerender(view(slow, "p-13"));
      await act(async () => arrive());
      await waitFor(() => expect(place()?.textContent).toContain("Edited once."));
      rerender(view(saying("Edited twice."), "p-13"));
      await waitFor(() => expect(place()?.textContent).toContain("Edited twice."));
      expect(units()).toBeGreaterThanOrEqual(80);
    });

    it("tells the host once of a text that arrives after the reader has gone on", async () => {
      let arrive = () => {};
      const { read } = readerOf(longDocument);
      const slow: PassageRead = async (request) => {
        await new Promise<void>((r) => (arrive = r));
        return read(request);
      };
      const onRead = vi.fn();
      const view = (reader: PassageRead, block: string) => (
        <PassageAt at={{ doc: DOC, block }} read={reader} extent="document" onRead={onRead} />
      );
      const { rerender } = render(view(read, "p-12"));
      await waitFor(() => expect(units()).toBe(40));
      rerender(view(slow, "p-12"));
      rerender(view(slow, "p-13"));
      onRead.mockClear();
      await act(async () => arrive());
      expect(onRead).toHaveBeenCalledOnce();
      rerender(view(slow, "p-13"));
      expect(onRead).toHaveBeenCalledOnce();
      expect(onRead.mock.calls[0][0].ref.block).toBe("p-13");
    });

    it("comes near the end by the box that scrolls the document", async () => {
      const roots: unknown[] = [];
      const Told = IntersectionObserver;
      vi.stubGlobal(
        "IntersectionObserver",
        class extends Told {
          constructor(tell: IntersectionObserverCallback, how?: IntersectionObserverInit) {
            super(tell, how);
            roots.push(how?.root);
          }
        },
      );
      const tall = vi.spyOn(Element.prototype, "scrollHeight", "get").mockReturnValue(4000);
      onTestFinished(() => tall.mockRestore());
      const { read } = readerOf(longDocument);
      render(
        <main style={{ overflowY: "auto" }}>
          <Page open={{ doc: DOC, block: "p-12" }} read={read} />
        </main>,
      );
      await waitFor(() => expect(roots.length).toBeGreaterThan(0));
      expect(roots.every((root) => root === screen.getByRole("main"))).toBe(true);
    });

    it("is told how tall the box that scrolls it is, and not the window", async () => {
      const tall = vi.spyOn(Element.prototype, "scrollHeight", "get").mockReturnValue(4000);
      const high = vi.spyOn(Element.prototype, "clientHeight", "get").mockImplementation(function (
        this: Element,
      ) {
        return this.tagName === "MAIN" ? 600 : 900;
      });
      onTestFinished(() => [tall, high].forEach((held) => held.mockRestore()));
      const { read } = readerOf(longDocument);
      render(
        <main style={{ overflowY: "auto" }}>
          <Page open={{ doc: DOC, block: "p-12" }} read={read} />
        </main>,
      );
      await waitFor(() => expect(place()).toBeTruthy());
      const page = document.querySelector<HTMLElement>("[data-slot=document-view]")!;
      expect(page.style.getPropertyValue("--document-area")).toBe("600px");
    });

    it("shows the text it has when it cannot read again as far", async () => {
      const { read } = readerOf(longDocument);
      const view = (reader: PassageRead) => (
        <DocumentView at={{ doc: DOC, block: "p-12" }} read={reader} onPlace={() => {}} />
      );
      const { rerender } = render(view(read));
      await waitFor(() => expect(units()).toBe(40));
      await comeNear("after");
      await waitFor(() => expect(units()).toBe(80));
      const broken: PassageRead = (request) =>
        request.cursor ? Promise.reject(new Error("offline")) : read(request);
      rerender(view(broken));
      await waitFor(() => expect(units()).toBe(40));
      expect(place()?.textContent).toContain("export 12");
      expect(screen.getByRole("button", { name: "Show more after" })).toBeTruthy();
    });
  });
});
