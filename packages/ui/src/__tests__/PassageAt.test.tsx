// @vitest-environment jsdom
//
// PassageAt as a reader meets it: the shape while the text is on its way, the
// text, more of it on request, and what is said about a place that is gone.
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { ChangeError, Passage, PassageRequest } from "@neokapi/contract-types";
import { PassageAt, PassageRefused, PassageView } from "../components/passage";
import {
  documentPage,
  everyKind,
  guide,
  passage,
  tableStart,
  tableWindow,
  unit,
  wordsGone,
} from "../stories/preview/passages";

afterEach(cleanup);

const place = () => document.querySelector<HTMLElement>("[data-passage-place]");
const reading = () => document.querySelector("[data-passage-reading]");
const refusal = (over: Partial<ChangeError>): PassageRefused =>
  new PassageRefused({ code: "not_found", message: "not there", ...over } as ChangeError);

/** A reader whose answers the test gives when it wants to. */
function later() {
  const asked: {
    request: PassageRequest;
    answer: (p: Passage) => void;
    fail: (e: unknown) => void;
  }[] = [];
  const read = vi.fn(
    (request: PassageRequest) =>
      new Promise<Passage>((answer, fail) => asked.push({ request, answer, fail })),
  );
  return { asked, read };
}

describe("the words asked for, in a session recording", () => {
  const at = { doc: "docs/secret.md", block: "p1", words: "merger on Friday" };
  const shown = (says: RegExp) => screen.findAllByText(says);
  const refuse = (error: unknown) => () => Promise.reject(error);

  it.each([
    ["a text that is gone", refusal({ field: "block" }), /merger on Friday/],
    ["a document that is gone", refusal({ field: "doc" }), /merger on Friday/],
    [
      "a place that is refused",
      refusal({ code: "invalid", message: "no “merger on Friday” here" }),
      /no “merger on Friday” here/,
    ],
    ["a failure", new Error("reading “merger on Friday” failed"), /merger on Friday/],
  ])("are masked in %s", async (_, error, says) => {
    render(<PassageAt at={at} read={refuse(error)} />);
    for (const el of await shown(says)) expect(el.closest("[data-sensitive]")).not.toBeNull();
  });

  it("are masked in the message about more text that could not be read", async () => {
    const page = documentPage(13, 18);
    const read = (request: PassageRequest) =>
      request.cursor ? Promise.reject(new Error("merger on Friday")) : Promise.resolve(page);
    render(<PassageAt at={page.ref} read={read} />);
    fireEvent.click(await screen.findByRole("button", { name: "Show more after" }));
    for (const el of await shown(/merger on Friday/)) {
      expect(el.closest("[data-sensitive]")).not.toBeNull();
    }
  });
});

describe("PassageAt", () => {
  it("asks for the text around the place, and shows its shape until it is here", async () => {
    const { asked, read } = later();
    render(<PassageAt at={guide.ref} read={read} marks={["term"]} />);
    expect(asked[0].request).toEqual({ ref: guide.ref, extent: "container", marks: ["term"] });
    expect(reading()).toBeTruthy();
    await act(async () => asked[0].answer(guide));
    expect(reading()).toBeNull();
    expect(place()!.textContent).toContain("An alert reaches one person.");
  });

  it("asks for every kind of mark when none is named", () => {
    const { asked, read } = later();
    render(<PassageAt at={guide.ref} read={read} />);
    expect(asked[0].request).not.toHaveProperty("marks");
  });

  it("does not read again when the same address is built afresh", async () => {
    const read = vi.fn(() => Promise.resolve(guide));
    const view = render(<PassageAt at={{ ...guide.ref }} read={read} marks={["term"]} />);
    await waitFor(() => expect(place()).toBeTruthy());
    view.rerender(<PassageAt at={{ ...guide.ref }} read={read} marks={["term"]} />);
    expect(read).toHaveBeenCalledTimes(1);
  });

  it("drops an answer to a place the reader has left", async () => {
    const { asked, read } = later();
    const view = render(<PassageAt at={{ doc: "a.md", block: "1" }} read={read} />);
    view.rerender(<PassageAt at={{ doc: "b.md", block: "2" }} read={read} />);
    const one = (doc: string, says: string) =>
      passage({ ref: { doc, block: "x" }, units: [unit("x", "paragraph", says, {}, doc)] });
    await act(async () => asked[1].answer(one("b.md", "The second place.")));
    await act(async () => asked[0].answer(one("a.md", "The first place.")));
    expect(place()!.textContent).toBe("The second place.");
  });

  it("keeps the text on screen while it reads the place again", async () => {
    const view = render(<PassageAt at={guide.ref} read={() => Promise.resolve(guide)} />);
    await waitFor(() => expect(place()).toBeTruthy());
    const { asked, read } = later();
    view.rerender(<PassageAt at={guide.ref} read={read} />);
    expect(asked).toHaveLength(1);
    expect(reading()).toBeNull();
    expect(place()!.textContent).toContain("An alert reaches one person.");
    await act(async () => asked[0].answer(wordsGone));
    expect(place()!.textContent).toContain("The wording has changed.");
  });

  it("reads the headings of a table whose rows are from the middle", async () => {
    const read = vi.fn((r: PassageRequest) =>
      Promise.resolve(r.extent === "document" ? tableStart : tableWindow),
    );
    render(<PassageAt at={tableWindow.ref} read={read} />);
    await waitFor(() => expect(screen.getAllByRole("columnheader").length).toBeGreaterThan(0));
    expect(read).toHaveBeenCalledTimes(2);
  });

  describe("with the text first", () => {
    const bare = { ...guide, marks: [] };
    const marks = () => document.querySelectorAll("[data-passage-mark]").length;
    const kinds = (request: PassageRequest) => request.marks?.length ?? "every kind";
    /** The reader stays on the place long enough for its marks to be asked for. */
    const rest = () => act(() => vi.advanceTimersByTimeAsync(300));
    const pass = () => act(() => vi.advanceTimersByTimeAsync(40));

    beforeEach(() => void vi.useFakeTimers());
    afterEach(() => void vi.useRealTimers());

    it("asks for the marks of the last place only when the reader moves through ten", async () => {
      const read = vi.fn((_: PassageRequest) => Promise.resolve(bare));
      const at = (n: number) => ({ doc: "guide.md", block: `p${n}` });
      const view = render(<PassageAt at={at(1)} read={read} textFirst />);
      for (let n = 2; n <= 10; n++) {
        await pass();
        view.rerender(<PassageAt at={at(n)} read={read} textFirst />);
      }
      await rest();
      const checks = read.mock.calls.map(([r]) => r).filter((r) => kinds(r) !== 0);
      expect(checks).toEqual([{ ref: at(10), extent: "container" }]);
      expect(read).toHaveBeenCalledTimes(11);
    });

    it("asks nothing more for a place the reader left before its text was here", async () => {
      const { asked, read } = later();
      const view = render(<PassageAt at={tableWindow.ref} read={read} textFirst />);
      view.rerender(<PassageAt at={guide.ref} read={read} textFirst />);
      await act(async () => asked[0].answer(tableWindow));
      await rest();
      expect(asked).toHaveLength(2);
    });

    it("asks for the marks of one place at a time", async () => {
      const { asked, read } = later();
      const at = (n: number) => ({ doc: "guide.md", block: `p${n}` });
      const view = render(<PassageAt at={at(1)} read={read} textFirst />);
      await act(async () => asked[0].answer(bare));
      await rest();
      expect(asked).toHaveLength(2);
      for (const n of [2, 3]) {
        view.rerender(<PassageAt at={at(n)} read={read} textFirst />);
        await act(async () => asked[n].answer(bare));
        await rest();
      }
      expect(asked.map((a) => kinds(a.request))).toEqual([0, "every kind", 0, 0]);
      await act(async () => asked[1].answer(guide));
      expect(asked.slice(4).map((a) => a.request)).toEqual([{ ref: at(3), extent: "container" }]);
    });

    it("asks for the marks of a table's headings when the reader rests there", async () => {
      const head = tableStart.units[0].ref;
      const start = {
        ...tableStart,
        marks: [{ kind: "note" as const, id: "n1", ref: head, text: "Asked about", by: "Ada" }],
      };
      const read = vi.fn((r: PassageRequest) => {
        const all = r.extent === "document" ? start : tableWindow;
        return Promise.resolve(kinds(r) === 0 ? { ...all, marks: [] } : all);
      });
      render(<PassageAt at={tableWindow.ref} read={read} textFirst />);
      await pass();
      expect(screen.getAllByRole("columnheader").length).toBeGreaterThan(0);
      expect(read.mock.calls.map(([r]) => kinds(r))).toEqual([0, 0]);
      const before = marks();
      await rest();
      expect(read.mock.calls.map(([r]) => kinds(r))).toEqual([0, 0, "every kind", "every kind"]);
      expect(marks()).toBeGreaterThan(before);
    });

    it("shows the text while the marks are gathered, then the marks on it", async () => {
      const { asked, read } = later();
      render(<PassageAt at={everyKind.ref} read={read} marks={["term"]} textFirst />);
      expect(asked[0].request.marks).toEqual([]);
      await act(async () => asked[0].answer({ ...everyKind, marks: [] }));
      expect(place()).toBeTruthy();
      expect(marks()).toBe(0);
      expect(asked).toHaveLength(1);
      await rest();
      expect(asked[1].request.marks).toEqual(["term"]);
      await act(async () => asked[1].answer(everyKind));
      expect(marks()).toBeGreaterThan(0);
    });

    it("keeps what the reader has added when the marks arrive", async () => {
      const [text, page] = [documentPage(14, 17), documentPage(17, 20)];
      const { asked, read } = later();
      render(<PassageAt at={text.ref} read={read} textFirst />);
      await act(async () => asked[0].answer(text));
      await rest();
      fireEvent.click(screen.getByRole("button", { name: "Show more after" }));
      await act(async () => asked[2].answer(page));
      await act(async () => asked[1].answer(text));
      expect(screen.getByRole("heading", { name: "Step 19" })).toBeTruthy();
    });

    it("says what was not checked when the marks cannot be gathered", async () => {
      const { asked, read } = later();
      render(<PassageAt at={guide.ref} read={read} marks={["term", "voice"]} textFirst />);
      await act(async () => asked[0].answer(bare));
      await rest();
      expect(screen.queryByRole("button", { name: /Not checked/ })).toBeNull();
      await act(async () => asked[1].fail(new Error("offline")));
      expect(screen.getByRole("button", { name: "Not checked: terms and voice" })).toBeTruthy();
      expect(place()).toBeTruthy();
    });

    it("takes the newer text when it changed between the two", async () => {
      const { asked, read } = later();
      render(<PassageAt at={guide.ref} read={read} textFirst />);
      await act(async () => asked[0].answer(bare));
      await rest();
      const newer = {
        ...guide,
        words: undefined,
        units: guide.units.map((u) =>
          u.ref.block === guide.ref.block
            ? { ...u, source: { rev: "r:2", runs: [{ text: "Newer words." }] } }
            : u,
        ),
      };
      await act(async () => asked[1].answer(newer));
      expect(place()!.textContent).toContain("Newer words.");
    });

    it("reads text and marks together when the text is on screen already", async () => {
      const view = render(
        <PassageAt at={guide.ref} read={() => Promise.resolve(guide)} textFirst />,
      );
      await rest();
      expect(place()).toBeTruthy();
      const { asked, read } = later();
      view.rerender(<PassageAt at={guide.ref} read={read} textFirst />);
      expect(asked).toHaveLength(1);
      expect(asked[0].request).not.toHaveProperty("marks");
    });
  });

  it("adds the page it asked for, on that side", async () => {
    const pages: Record<string, Passage> = { "17": documentPage(17, 20) };
    const read = vi.fn((r: PassageRequest) =>
      Promise.resolve(r.cursor ? pages[r.cursor] : documentPage(14, 17)),
    );
    render(<PassageAt at={documentPage(14, 17).ref} read={read} />);
    fireEvent.click(await screen.findByRole("button", { name: "Show more after" }));
    expect(await screen.findByRole("heading", { name: "Step 19" })).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Step 14" })).toBeTruthy();
    expect(read).toHaveBeenLastCalledWith({ ref: documentPage(14, 17).ref, cursor: "17" });
  });

  it("reads the place again when the page it continues from has gone", async () => {
    const read = vi.fn((r: PassageRequest) =>
      r.cursor
        ? Promise.reject(refusal({ code: "stale", field: "cursor" }))
        : Promise.resolve(guide),
    );
    render(<PassageAt at={guide.ref} read={read} />);
    fireEvent.click(await screen.findByRole("button", { name: "Show more after" }));
    await waitFor(() => expect(read).toHaveBeenCalledTimes(3));
    expect(read.mock.calls[2][0]).toEqual({ ref: guide.ref, extent: "container" });
    expect(place()).toBeTruthy();
  });

  it("keeps the text when more of it cannot be read", async () => {
    const read = (r: PassageRequest) =>
      r.cursor ? Promise.reject(new Error("offline")) : Promise.resolve(guide);
    render(<PassageAt at={guide.ref} read={read} />);
    fireEvent.click(await screen.findByRole("button", { name: "Show more after" }));
    expect(await screen.findByText("More of the document could not be read")).toBeTruthy();
    expect(place()).toBeTruthy();
  });

  it("says when the text is gone, with the words that were there and the document", async () => {
    const onOpenDocument = vi.fn();
    render(
      <PassageAt
        at={{ doc: "docs/alerts.md", block: "p9", words: "emergency message" }}
        read={() => Promise.reject(refusal({ field: "block" }))}
        onOpenDocument={onOpenDocument}
      />,
    );
    expect(await screen.findByText("alerts.md no longer holds this text.")).toBeTruthy();
    expect(screen.getByText("“emergency message”")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Open the document" }));
    expect(onOpenDocument).toHaveBeenCalledWith({ doc: "docs/alerts.md" });
  });

  it("offers no document to open when the document itself is gone", async () => {
    render(
      <PassageAt
        at={{ doc: "docs/alerts.md", block: "p9" }}
        read={() => Promise.reject(refusal({ field: "doc" }))}
        onOpenDocument={() => {}}
      />,
    );
    expect(await screen.findByText("alerts.md is no longer in the project.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Open the document" })).toBeNull();
  });

  it("tries again after a failure, which is not a place that is gone", async () => {
    const read = vi
      .fn<(r: PassageRequest) => Promise<Passage>>()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue(guide);
    render(<PassageAt at={guide.ref} read={read} />);
    expect(await screen.findByText("The text could not be read")).toBeTruthy();
    expect(document.querySelector("[data-passage-gone]")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(place()).toBeTruthy());
  });
});

describe("PassageView: a place recorded some time ago", () => {
  const rev = guide.units.find((u) => u.ref.block === guide.ref.block)!.source.rev;
  const changed = "This text has changed since";

  it("says when the text has changed since", () => {
    render(<PassageView passage={guide} rev="r:1111111111111111" />);
    expect(place()!.textContent).toContain(changed);
  });

  it("says nothing when it has not, or when nobody recorded the text", () => {
    render(<PassageView passage={guide} rev={rev} />);
    expect(screen.queryByText(changed)).toBeNull();
    cleanup();
    render(<PassageView passage={guide} />);
    expect(screen.queryByText(changed)).toBeNull();
  });

  it("says in words that a translation is a copy of the original", () => {
    const copied = {
      ...guide,
      ref: { ...guide.ref, edition: "nb", words: undefined },
      units: guide.units.map((u) => ({ ...u, edition: { ...u.source, status: "untranslated" } })),
    };
    render(<PassageView passage={copied} />);
    expect(place()!.textContent).toContain("Not translated yet");
  });

  it("says it once when the words themselves are gone", () => {
    render(<PassageView passage={wordsGone} rev="r:1111111111111111" />);
    expect(screen.queryByText(changed)).toBeNull();
    expect(place()!.textContent).toContain("The wording has changed.");
  });
});

describe("PassageView: opening a document that is all here", () => {
  const all = passage({
    container: { kind: "document", title: "Alerts", more_before: false, more_after: false },
    units: [unit("p1", "paragraph", "All of it.")],
    link: "https://content.example.com/alerts",
  });

  it("offers it where the host opens documents, and no link to the same text", () => {
    render(<PassageView passage={all} />);
    expect(screen.queryByRole("link", { name: "Open the document" })).toBeNull();
    cleanup();
    render(<PassageView passage={all} onOpenDocument={() => {}} />);
    expect(screen.getByRole("link", { name: "Open the document" })).toBeTruthy();
  });
});
