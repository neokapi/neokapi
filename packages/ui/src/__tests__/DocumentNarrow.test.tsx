// @vitest-environment jsdom
//
// A document narrowed to some of its texts: by the words in them, and by how
// their translations stand.
import type {
  PassageAddress,
  PassageOnly,
  PassageRequest,
  PassageUnit,
} from "@neokapi/contract-types";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { DocumentView, type PassageRead } from "../components/passage";
import { foundRanges } from "../components/passage/found";
import { readerOf } from "../stories/preview/documents";
import { DOC, mark, text, unit } from "../stories/preview/passages";

afterEach(cleanup);

const STANDS = {
  none: undefined,
  waiting: { status: "translated", waiting: true },
  rejected: { status: "translated", rejected: true },
  approved: { status: "established" },
} as const;

/** Twelve texts. Each names the hook, the lid or the lamp, and stands in one way. */
const units: PassageUnit[] = (
  [
    ["a", "Hang the hook", "approved"],
    ["b", "Close the lid", "waiting"],
    ["c", "Light the lamp", "none"],
    ["d", "Oil the hook", "waiting"],
    ["e", "Lift the lid", "approved"],
    ["f", "Clean the lamp", "rejected"],
    ["g", "Paint the hook", "none"],
    ["h", "Lock the lid", "waiting"],
  ] as const
).map(([id, says, stands]) =>
  unit(id, "paragraph", says, {
    edition: STANDS[stands] ? text(`${says} (nb)`, STANDS[stands]) : { rev: "absent", runs: [] },
  }),
);

const NB = { doc: DOC, edition: "nb" };

/** The page as a host has it: it holds the place and the filter together. */
function Page({
  open,
  only,
  read,
}: {
  open: PassageAddress;
  only?: PassageOnly;
  read: PassageRead;
}) {
  const [at, setAt] = React.useState({ at: open, only });
  return (
    <>
      <output>{JSON.stringify(at)}</output>
      <DocumentView
        at={at.at}
        only={at.only}
        read={read}
        onPlace={(to) => setAt({ ...at, at: to })}
        onOnly={(only, to) => setAt({ at: to, only })}
      />
    </>
  );
}

const shown = () =>
  [...document.querySelectorAll<HTMLElement>("[data-passage-unit]")].map(
    (el) => el.dataset.passageUnit,
  );
const place = () =>
  document.querySelector<HTMLElement>("[data-passage-place]")?.dataset.passageUnit;
/** A chip by its label and its number, which stand side by side. */
const named = (name: string) => ({ name: new RegExp(`^${name.replace(/ (\d+)$/, " ?$1")}$`) });
const chip = (name: string) => screen.getByRole("button", named(name));
const field = () =>
  screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in the document" });
const holds = () => JSON.parse(document.querySelector("output")!.textContent) as unknown;
const asks = (asked: PassageRequest[]) => asked.map(({ ref, only }) => [ref.block, only]);

describe("a document narrowed to some of its texts", () => {
  it("shows the texts that stand in one way, with the numbers of each", async () => {
    const { read, asked } = readerOf(units, { marks: [] });
    render(<Page open={{ ...NB, block: "e" }} read={read} />);
    await waitFor(() => expect(chip("All 8")).toBeTruthy());
    expect(chip("Not translated 2")).toBeTruthy();
    expect(chip("Waiting for approval 3")).toBeTruthy();
    expect(chip("Rejected 1")).toBeTruthy();

    fireEvent.click(chip("Waiting for approval 3"));
    await waitFor(() => expect(shown()).toEqual(["b", "d", "h"]));
    await waitFor(() => expect(place()).toBe("b"));
    expect(chip("Waiting for approval 3").getAttribute("aria-pressed")).toBe("true");
    expect(holds()).toEqual({ at: { ...NB, block: "b" }, only: { standing: "waiting" } });
    expect(asks(asked)).toEqual([
      ["e", undefined],
      [undefined, { standing: "waiting" }],
    ]);

    fireEvent.click(chip("All 8"));
    await waitFor(() => expect(shown()).toHaveLength(8));
    expect(place()).toBe("e");
    expect(holds()).toEqual({ at: { ...NB, block: "e" } });
  });

  it("keeps the place that stands so, and the text the reader went on to", async () => {
    const { read } = readerOf(units, { marks: [] });
    render(<Page open={{ ...NB, block: "d" }} read={read} />);
    fireEvent.click(await screen.findByRole("button", named("Waiting for approval 3")));
    await waitFor(() => expect(shown()).toEqual(["b", "d", "h"]));
    expect(place()).toBe("d");
    fireEvent.click(screen.getByText(/Lock the lid/));
    expect(place()).toBe("h");
    fireEvent.click(chip("Waiting for approval 3"));
    await waitFor(() => expect(shown()).toHaveLength(8));
    expect(place()).toBe("h");
  });

  it("shows the translations that fail a check, by what is marked on them", async () => {
    const marks = [
      mark("finding", "b", "Lid is a cover here", { edition: "nb", fails: true }),
      mark("term", "d", "The hook", { edition: "nb" }),
      mark("term", "e", "The lid, in the original", { fails: true }),
      mark("finding", "g", "No full stop", { edition: "nb", fails: true }),
      mark("term", "h", "The lid is kept as it is", { state: "missed", fails: true }),
    ];
    const { read } = readerOf(units, { marks });
    render(<Page open={{ ...NB, block: "g" }} read={read} />);
    fireEvent.click(await screen.findByRole("button", named("Fails a check 3")));
    await waitFor(() => expect(shown()).toEqual(["b", "g", "h"]));
    expect(place()).toBe("g");
  });

  it("finds words in either language, and leads on by the keys", async () => {
    const { read, asked } = readerOf(units, { marks: [] });
    render(<Page open={{ ...NB, block: "e" }} read={read} />);
    await screen.findByRole("button", named("All 8"));
    await userEvent.type(field(), "the HOOK{Enter}");
    await waitFor(() => expect(shown()).toEqual(["a", "d", "g"]));
    expect(asks(asked)).toEqual([
      ["e", undefined],
      [undefined, { text: "the HOOK" }],
    ]);
    expect(document.activeElement).toBe(field());
    expect(chip("All 3")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Rejected/ })).toBeNull();

    // The two filters hold together.
    fireEvent.click(chip("Waiting for approval 1"));
    await waitFor(() => expect(shown()).toEqual(["d"]));
    await waitFor(() => expect(place()).toBe("d"));
    expect(holds()).toEqual({
      at: { ...NB, block: "d" },
      only: { text: "the HOOK", standing: "waiting" },
    });
    fireEvent.click(chip("All 3"));
    await waitFor(() => expect(shown()).toEqual(["a", "d", "g"]));

    await userEvent.type(field(), "{ArrowDown}");
    expect(document.activeElement?.getAttribute("data-passage-unit")).toBe(place());
    await userEvent.type(field(), "{Escape}");
    expect(field().value).toBe("");
    await waitFor(() => expect(shown()).toHaveLength(8));
  });

  it("searches when the reader stops typing, and says when nothing was found", async () => {
    const { read, asked } = readerOf(units, { marks: [] });
    render(<Page open={{ ...NB, block: "e" }} read={read} />);
    await screen.findByRole("button", named("All 8"));
    await userEvent.type(field(), "ladder");
    const nothing = await screen.findByText("Nothing found");
    expect(asked).toHaveLength(2);
    // The sentence stands alone: no frame, no text and no word on how a text is shown.
    expect(nothing.nextElementSibling ?? nothing.previousElementSibling).toBeNull();
    expect(document.querySelector("[data-passage-rung], [data-passage-unit]")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(place()).toBe("e"));
  });

  it("keeps the text on screen until the narrowed one is here", async () => {
    let answer = () => {};
    const { read } = readerOf(units, { marks: [] });
    const slow: PassageRead = async (request) => {
      if (request.only) await new Promise<void>((resolve) => (answer = resolve));
      return read(request);
    };
    render(<Page open={{ ...NB, block: "e" }} read={slow} />);
    fireEvent.click(await screen.findByRole("button", named("Not translated 2")));
    expect(shown()).toHaveLength(8);
    expect(document.querySelector("[aria-busy=true]")).toBeTruthy();
    await waitFor(() => {
      answer();
      expect(shown()).toEqual(["c", "g"]);
    });
    expect(document.querySelector("[aria-busy=true]")).toBeNull();
  });

  it("finds words in the original, which stands in no way", async () => {
    const { read, asked } = readerOf(units, { marks: [] });
    render(<Page open={{ doc: DOC }} only={{ standing: "waiting" }} read={read} />);
    await waitFor(() => expect(shown()).toHaveLength(8));
    expect(asks(asked)).toEqual([[undefined, undefined]]);
    await screen.findByRole("searchbox");
    expect(screen.queryByRole("group", { name: "Show" })).toBeNull();
    await userEvent.type(field(), "lamp{Enter}");
    expect(await screen.findByText("2 blocks")).toBeTruthy();
    expect(shown()).toEqual(["c", "f"]);
  });

  it("offers nothing where the holder of the document counts no texts", async () => {
    const { read } = readerOf(units, { marks: [] });
    const older: PassageRead = async (request) => {
      const { counts: _counts, ...passage } = await read(request);
      return passage;
    };
    render(<Page open={{ ...NB, block: "e" }} read={older} />);
    await waitFor(() => expect(shown()).toHaveLength(8));
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(screen.queryByRole("group", { name: "Show" })).toBeNull();
  });

  it("reads on within what it was narrowed to", async () => {
    const seen = new Set<() => void>();
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        constructor(private readonly see: (e: { isIntersecting: boolean }[]) => void) {}
        observe() {
          seen.add(() => this.see([{ isIntersecting: true }]));
        }
        disconnect() {}
      },
    );
    const { read, asked } = readerOf(units, { marks: [], size: 2 });
    render(<Page open={NB} only={{ standing: "waiting" }} read={read} />);
    await waitFor(() => expect(shown()).toEqual(["b", "d"]));
    for (const see of seen) see();
    await waitFor(() => expect(shown()).toEqual(["b", "d", "h"]));
    expect(asked[asked.length - 1]).toMatchObject({
      cursor: "after:2",
      only: { standing: "waiting" },
    });
    vi.unstubAllGlobals();
  });
});

describe("the words a document was searched for", () => {
  const ranges = (html: string, words: string) => {
    const root = document.createElement("div");
    root.innerHTML = html;
    return foundRanges(root, words).map((r) => r.toString());
  };
  it("are found in each text, across styles and codes and in any case", () => {
    const line = (inside: string) => `<div data-passage-side="edition">${inside}</div>`;
    expect(ranges(line("Hook, hook and unhook"), "HOOK")).toEqual(["Hook", "hook", "hook"]);
    expect(ranges(line("the <strong>web</strong> hook"), "web hook")).toEqual(["web hook"]);
    expect(
      ranges(line('Dear <span data-inline-code="ph">name</span>, hi'), "dear , hi"),
    ).toHaveLength(1);
    expect(ranges(line('<span data-inline-code="ph">name</span>'), "name")).toEqual([]);
    expect(ranges(`<p>hook</p>${line("lid")}`, "hook")).toEqual([]);
    expect(ranges(line("one") + line("two"), "onetwo")).toEqual([]);
    expect(ranges(line("a hook"), "  ")).toEqual([]);
  });
  it("are found as the page shows them, however the file writes them", () => {
    const line = (inside: string) => `<div data-passage-side="edition">${inside}</div>`;
    const ref = (chars: string) =>
      `<span data-inline-code="placeholder" data-characters="true">${chars}</span>`;
    expect(ranges(line(`The caf${ref("\u00e9")} is`), "CAF\u00c9 IS")).toEqual(["caf\u00e9 is"]);
    expect(ranges(line(`from 8${ref("\u00a0")}AM`), "8 am")).toEqual(["8\u00a0AM"]);
    expect(ranges(line("We are open\n  from"), "open  from")).toEqual(["open\n  from"]);
    expect(ranges(line("Donau\u00adwellen"), "donauwellen")).toEqual(["Donau\u00adwellen"]);
    expect(ranges(line("\u0130stanbul, hook"), "hook")).toEqual(["hook"]);
    expect(ranges(line(`caf${ref("\u00e9")}`), "caf ")).toEqual(["caf"]);
  });
});
