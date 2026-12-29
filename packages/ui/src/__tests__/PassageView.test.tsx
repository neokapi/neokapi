// @vitest-environment jsdom
//
// PassageView as a reader meets it: what the text says with no interaction,
// where a mark is drawn, what opens it, and what the view says when something
// could not be read.
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { addTableHeads, PassageView } from "../components/passage";
import {
  absent,
  codeSample,
  component,
  everyKind,
  guide,
  link,
  mark,
  passage,
  pluralForms,
  longTable,
  numberedSteps,
  rightToLeft,
  tableStart,
  tableWindow,
  text,
  translated,
  unit,
  unread,
  variable,
  wordsAt,
  wordsGone,
} from "../stories/preview/passages";
import { runsText } from "../components/preview/renderDoc";
import type { Run } from "../components/preview/types";

afterEach(cleanup);

const place = () => document.querySelector<HTMLElement>("[data-passage-place]")!;
const side = (el: HTMLElement, which: "source" | "edition") =>
  el.querySelector<HTMLElement>(`[data-passage-side="${which}"]`)!;
const chips = (el: HTMLElement) =>
  [...el.querySelectorAll("[data-inline-code]")].map((c) => c.textContent);
const details = () => document.querySelectorAll("[data-mark-details]");

describe("PassageView: the text", () => {
  it("shows the sentence in its paragraph, its section and its document", () => {
    render(<PassageView passage={guide} />);
    expect(screen.getByText("Alerts")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Send an alert" })).toBeTruthy();
    expect(place().textContent).toContain("An alert reaches one person. Send an alert to ");
    expect(screen.getByText(/The person on duty reads alerts first/)).toBeTruthy();
  });

  it("says how far the text has come, unless the screen asks about something else", () => {
    const { rerender } = render(<PassageView passage={guide} />);
    const said = place().textContent;
    rerender(<PassageView passage={guide} showStatus={false} />);
    expect(said).toBe(`${place().textContent}Approved`);
  });

  it("draws a first paragraph as a paragraph, not as a heading", () => {
    render(
      <PassageView
        passage={passage({ units: [unit("p1", "paragraph", "One person is told.")] })}
      />,
    );
    expect(place().textContent).toContain("One person is told.");
    expect(place().querySelector('[data-block-id="p1"]')!.tagName).toBe("P");
    expect(screen.queryByRole("heading")).toBeNull();
  });

  it("reads out a heading as one, also when nobody recorded its level", () => {
    render(<PassageView passage={passage({ units: [unit("p1", "heading", "Alerts today")] })} />);
    expect(screen.getByRole("heading", { name: "Alerts today" })).toBeTruthy();
  });

  it("draws the numbers of a list as the document has them", () => {
    render(<PassageView passage={numberedSteps} />);
    const shown = (words: string) =>
      screen.getByText(words).closest("li")!.style.listStyleType.replace(/["\s]/g, "");
    expect(shown("Tell the next person:")).toBe("9.");
    expect(shown("The log is kept for a year.")).toBe("10.1.a)");
    expect(shown("What stopped")).toBe("");
  });

  it("keeps a variable, and names it", () => {
    render(<PassageView passage={guide} />);
    expect(chips(place())).toEqual(["name"]);
  });

  it("reads a paired code as its style, and keeps a link's words", () => {
    render(<PassageView passage={guide} />);
    expect(within(place()).getByText("say what to do next").closest("strong, b")).toBeTruthy();
    expect(place().textContent).toContain("when the nightly export stops");
  });

  it("keeps half of a link as a chip, so a broken pair can be seen", () => {
    const runs: Run[] = [{ text: "Say " }, link("1", "x")[0], { text: "what to do" }];
    render(<PassageView passage={passage({ units: [unit("p1", "paragraph", runs)] })} />);
    expect(place().textContent).toContain("what to do");
    expect(chips(place())).toHaveLength(1);
  });

  it("shows every form of a plural, beneath the text it belongs to", () => {
    render(<PassageView passage={pluralForms} />);
    const read = (el: Element | null) => el?.textContent?.replace(/\s+/g, " ");
    const [nb, en] = [...place().querySelectorAll("dl")];
    expect(read(nb)).toBe("oneEtt nytt varselothercount nye varsler");
    expect(read(en)).toBe("oneOne new alertothercount new alerts");
    expect(
      nb.compareDocumentPosition(screen.getByText("English", { selector: "span" })) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("draws a component's strings as what they are", () => {
    render(<PassageView passage={component} />);
    expect(screen.getByText("at once").closest("strong")).toBeTruthy();
    expect(document.body.textContent).not.toContain("strong");
    expect(document.querySelector('[data-passage-rung="laid_out"]')).toBeTruthy();
    expect(place().textContent).toContain("Alert");
    expect(screen.getByText("Who is on duty?")).toBeTruthy();
  });

  it("makes up no headings for part of a table", () => {
    render(<PassageView passage={tableWindow} />);
    expect(document.querySelectorAll("table")).toHaveLength(1);
    expect(document.querySelector("th")).toBeNull();
    expect(document.querySelector("td [data-passage-place]")).toBeTruthy();
  });
});

describe("PassageView: tables", () => {
  const texts = (sel: string) => [...document.querySelectorAll(sel)].map((el) => el.textContent);

  it("keeps the first column of every row in view", () => {
    render(<PassageView passage={tableWindow} />);
    expect(texts("[data-stays]")).toEqual([
      "Refunds 9",
      "Customers 10",
      "Stock 11",
      "Returns 12",
      "Payments 13",
      "Orders 14",
    ]);
  });

  it("draws the whole table when a cell claims to cover a billion rows and columns", () => {
    const units = tableWindow.units.map((u, i) =>
      i === 0 ? { ...u, cell: { ...u.cell!, row_span: 1e9, column_span: 1e9 } } : u,
    );
    render(<PassageView passage={{ ...tableWindow, units }} />);
    expect(document.querySelectorAll("tr")).toHaveLength(6);
    for (const u of tableWindow.units) {
      expect(document.body.textContent).toContain(runsText(u.source.runs as Run[]));
    }
  });

  it("draws the headings it is given, with the button where the rows are missing", () => {
    const onShowMore = vi.fn();
    render(
      <PassageView passage={addTableHeads(tableWindow, tableStart)} onShowMore={onShowMore} />,
    );
    expect(texts('th[scope="col"]')[0]).toBe("Export");
    const rows = document.querySelectorAll("tr");
    const more = screen.getAllByRole("button", { name: "Show more before" });
    expect(more).toHaveLength(1);
    expect(rows[1].contains(more[0])).toBe(true);
    fireEvent.click(more[0]);
    expect(onShowMore).toHaveBeenCalledWith("before", "cursor-before");
  });

  it("offers the rows it left out between the headings and the first row shown", () => {
    render(<PassageView passage={longTable} />);
    const more = screen.getAllByRole("button", { name: /^Show \d+ more$/ });
    expect(more.map((b) => b.textContent)).toEqual(["Show 7 more"]);
    expect(document.querySelectorAll("tr")[1].contains(more[0])).toBe(true);
    fireEvent.click(more[0]);
    expect(texts("tr [data-stays]").slice(0, 3)).toEqual(["Export", "Refunds 2", "Customers 3"]);
    expect(screen.queryByRole("button", { name: /^Show \d+ more$/ })).toBeNull();
  });
});

describe("PassageView: languages", () => {
  it("reads the edition asked for, with its source beneath the place only", () => {
    render(<PassageView passage={translated} />);
    expect(side(place(), "edition").textContent).toContain("Et varsel når én person");
    expect(side(place(), "source").textContent).toContain("An alert reaches one person");
    expect(screen.queryByText(/The person on duty reads alerts first/)).toBeNull();
    // A text nobody has translated is shown in the original, and says so.
    expect(screen.getByText("Name the export that stopped.")).toBeTruthy();
    expect(screen.getByText("Not translated yet")).toBeTruthy();
  });

  it("changes to the source, and to both, and tells the host", () => {
    const onReadingChange = vi.fn();
    render(<PassageView passage={translated} onReadingChange={onReadingChange} />);
    fireEvent.click(screen.getByRole("radio", { name: "Both" }));
    expect(onReadingChange).toHaveBeenLastCalledWith("both");
    expect(screen.getByText(/The person on duty reads alerts first/)).toBeTruthy();
    expect(screen.getByText(/Den som har vakt/)).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: "English" }));
    expect(screen.queryByText(/Den som har vakt/)).toBeNull();
  });

  it("gives each text the direction of its own language", () => {
    render(<PassageView passage={rightToLeft} />);
    expect(side(place(), "edition").getAttribute("dir")).toBe("rtl");
    expect(side(place(), "source").getAttribute("dir")).toBe("ltr");
  });

  it("does not call a code sample untranslated", () => {
    render(<PassageView passage={codeSample} />);
    expect(within(place()).getByText("The same in every language")).toBeTruthy();
    expect(within(place()).queryByText("Not translated yet")).toBeNull();
  });

  it("asks for no translation of an empty original", () => {
    const missing = (source: string | Run[]) => {
      cleanup();
      const units = [
        unit("h1", "heading", "Order", { edition: text("Bestellen") }),
        unit("p1", "paragraph", source, { edition: absent }),
      ];
      render(<PassageView passage={passage({ ref: { ...guide.ref, edition: "de" }, units })} />);
      return screen.queryByText("Not translated yet") !== null;
    };
    expect(missing("Order now")).toBe(true);
    // A variable alone is a text to place in the other language.
    expect(missing([variable("n", "n")])).toBe(true);
    expect(missing("")).toBe(false);
    expect(missing("  ")).toBe(false);
  });
});

describe("PassageView: marks", () => {
  const TWICE = "An alert is short. Send an alert now.";

  it("marks the occurrence the engine named, and leaves the other alone", () => {
    render(
      <PassageView
        passage={passage({
          units: [unit("p1", "paragraph", TWICE)],
          marks: [mark("term", "p1", "alert", { span: wordsAt(TWICE, "alert", 2) })],
          words: { found: true, span: wordsAt(TWICE, "alert", 2), count: 2 },
        })}
      />,
    );
    const before = (el: Element) => {
      const range = document.createRange();
      range.setStart(side(place(), "source"), 0);
      range.setEndBefore(el);
      return range.toString();
    };
    const marks = place().querySelectorAll("[data-passage-mark]");
    expect(marks).toHaveLength(1);
    expect(marks[0].textContent).toBe("alert");
    expect(before(marks[0])).toBe("An alert is short. Send an ");
    expect(before(document.querySelector("[data-passage-words]")!)).toBe(
      "An alert is short. Send an ",
    );
  });

  it("leaves the icon off a term that is used as asked, and still names it", () => {
    render(<PassageView passage={everyKind} />);
    const used = within(place()).getByText("Alerts").closest("[data-passage-mark]")!;
    expect(used.querySelector("svg")).toBeNull();
    expect(used.getAttribute("aria-description")).toBe("Term: alert");
    const avoided = within(place()).getByText("woken up").closest("[data-passage-mark]")!;
    expect(avoided.querySelector("svg")).toBeTruthy();
  });

  it("gives every kind that asks for something an icon and a pattern", () => {
    render(<PassageView passage={everyKind} />);
    const kinds = (sel: string) =>
      new Set(
        [...place().querySelectorAll(sel)].flatMap((el) =>
          el.getAttribute("data-passage-mark")!.split(" "),
        ),
      );
    expect(kinds("[data-passage-mark]:has(svg)")).toEqual(
      new Set(["term", "voice", "finding", "proposal", "decision", "change", "note"]),
    );
    expect(
      new Set(
        [...place().querySelectorAll("[data-kind][data-lane]")].map((e) =>
          e.getAttribute("data-kind"),
        ),
      ),
    ).toEqual(new Set(["term", "voice", "finding", "proposal"]));
  });

  it("opens on a click and closes on Escape", async () => {
    render(<PassageView passage={everyKind} />);
    const finding = place().querySelector<HTMLElement>('[data-passage-mark="finding"]')!;
    fireEvent.pointerDown(finding);
    finding.focus();
    fireEvent.click(finding);
    await waitFor(() => expect(details()).toHaveLength(1));
    expect(details()[0].textContent).toContain("Say alert, not alarm");
    expect(details()[0].textContent).toContain("Fails the check");
    // It is drawn outside the view, and a session recording masks it all the same.
    expect(details()[0].closest("[data-sensitive]")).not.toBeNull();
    // The message says the word to use, so it is not said again.
    expect(details()[0].textContent).not.toContain("Use instead");
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
    await waitFor(() => expect(details()).toHaveLength(0));
  });

  it("opens on the keyboard's focus, and Enter opens the thing itself", async () => {
    const onOpenMark = vi.fn();
    render(<PassageView passage={everyKind} onOpenMark={onOpenMark} />);
    const voice = place().querySelector<HTMLElement>('[data-passage-mark="voice"]')!;
    voice.focus();
    await waitFor(() => expect(details()).toHaveLength(1));
    fireEvent.click(
      within(details()[0] as HTMLElement).getByRole("button", { name: "Open the rule" }),
    );
    expect(onOpenMark).toHaveBeenCalledWith(expect.objectContaining({ kind: "voice" }));
  });

  it("opens everything recorded on the same words together", async () => {
    const runs: Run[] = [{ text: "Alert " }, variable("1", "name")];
    render(
      <PassageView
        passage={passage({
          units: [unit("p1", "paragraph", runs)],
          marks: [
            mark("term", "p1", "alert", { span: wordsAt(runs, "Alert") }),
            mark("finding", "p1", "Start with who", { span: wordsAt(runs, "Alert") }),
          ],
        })}
      />,
    );
    fireEvent.click(place().querySelector('[data-passage-mark="term finding"]')!);
    await waitFor(() => expect(details()).toHaveLength(2));
  });

  it("shows a mark on a code, and one with no words to sit on", () => {
    const runs: Run[] = [{ text: "Alert " }, variable("7", "name")];
    render(
      <PassageView
        passage={passage({
          units: [unit("p1", "paragraph", runs)],
          marks: [
            mark("finding", "p1", "Wrong name", { span: { kind: "run", runId: "7" } }),
            mark("finding", "p1", "Too long"),
          ],
        })}
      />,
    );
    const drawn = [...place().querySelectorAll('[data-passage-mark="finding"]')];
    expect(drawn.map((el) => el.textContent)).toEqual(["name", "Too long"]);
  });
});

describe("PassageView: marks around the place", () => {
  const around = (words: string) => {
    const unit = screen.getByText(words).closest("[data-role]")!;
    return [...unit.querySelectorAll("[data-passage-mark]")].map((m) =>
      m.getAttribute("data-passage-mark"),
    );
  };

  it("leaves out how each text came to be, which nearly every text has", () => {
    render(<PassageView passage={translated} />);
    expect(around("Send et varsel")).toEqual([]);
    expect(around("Hold det under to setninger.")).toEqual([]);
    expect(within(place()).getByText("Rewritten")).toBeTruthy();
  });

  it("shows a note about the original to a reader of the translation", () => {
    render(<PassageView passage={translated} />);
    expect(around("Et varsel som ingen svarer på innen ti minutter, går til hele teamet.")).toEqual(
      ["note"],
    );
  });
});

describe("PassageView: what it cannot show", () => {
  it("says which checks did not run, and what could not be read", () => {
    render(<PassageView passage={unread} />);
    expect(screen.getByText("Not checked here: voice")).toBeTruthy();
    expect(screen.getByText("Could not be read this time: notes")).toBeTruthy();
  });

  it("does not name a kind of record that nobody keeps here", () => {
    render(<PassageView passage={{ ...guide, unread: [{ kind: "change", why: "not_kept" }] }} />);
    expect(document.querySelector("[data-passage-unread]")).toBeNull();
  });

  it("says nothing of the kind when everything was read", () => {
    render(<PassageView passage={everyKind} />);
    expect(document.querySelector("[data-passage-unread]")).toBeNull();
  });

  it("keeps the place when its words are gone, and says so", () => {
    render(<PassageView passage={wordsGone} />);
    expect(place().textContent).toContain(
      "The wording has changed. “emergency message” is no longer in this block.",
    );
    expect(document.querySelector("[data-passage-words]")).toBeNull();
  });

  it("names a better view that is not here, with the reason", async () => {
    render(<PassageView passage={guide} />);
    fireEvent.click(screen.getByRole("button", { name: "Shown as plain layout" }));
    expect(await screen.findByText("As published")).toBeTruthy();
    expect(screen.getByText("There is no copy of the published page here.")).toBeTruthy();
    // A guide has no running component, so nothing says one is missing.
    expect(screen.queryByText("Live in the app")).toBeNull();
  });

  it("says nothing beneath the text when the reader has the best view", () => {
    render(
      <PassageView passage={component} drawers={{ live: () => <div data-testid="live" /> }} />,
    );
    expect(screen.queryByRole("button", { name: /Shown as|Nearby/ })).toBeNull();
  });

  it("shows an approval as one line, with or without who made it", () => {
    render(<PassageView passage={guide} />);
    expect(within(place()).getAllByText("Approved")).toHaveLength(1);
    cleanup();
    render(<PassageView passage={everyKind} />);
    expect(within(place()).getAllByText("Approved")).toHaveLength(1);
    expect(place().textContent).toContain("Approvedada · Dec 20, 2026");
  });

  it("shows a rejection as one line, with or without who made it", () => {
    const rejected = passage({
      ref: { ...guide.ref, block: "p1", edition: "nb" },
      units: [
        unit("p1", "paragraph", "One person is told.", {
          edition: text("Én får beskjed.", { status: "draft", rejected: true }),
        }),
      ],
    });
    const { rerender } = render(<PassageView passage={rejected} />);
    expect(within(place()).getByText("Rejected")).toBeTruthy();
    expect(place().textContent).not.toContain("Draft");
    const marks = [
      mark("decision", "p1", "Rejected: too formal", {
        edition: "nb",
        state: "rejected",
        by: "ada",
        reasons: ["wrong_term", "tone"],
      }),
    ];
    rerender(<PassageView passage={{ ...rejected, marks }} />);
    expect(within(place()).getAllByText(/^Rejected/)).toHaveLength(1);
    expect(place().textContent).toContain("Rejected: too formalWrong term and Toneada");
  });
});

describe("PassageView: the rest of the document", () => {
  it("asks for more with the cursor of that end", () => {
    const onShowMore = vi.fn();
    render(<PassageView passage={guide} onShowMore={onShowMore} />);
    fireEvent.click(screen.getByRole("button", { name: "Show more before" }));
    fireEvent.click(screen.getByRole("button", { name: "Show more after" }));
    expect(onShowMore.mock.calls).toEqual([
      ["before", "cursor-before"],
      ["after", "cursor-after"],
    ]);
  });

  it("offers no button it cannot answer, and still says the document goes on", () => {
    render(<PassageView passage={guide} />);
    expect(screen.queryByRole("button", { name: "Show more after" })).toBeNull();
    expect(screen.getByText("There is more after this")).toBeTruthy();
  });

  it("opens the document at the place", () => {
    const onOpenDocument = vi.fn();
    render(<PassageView passage={guide} onOpenDocument={onOpenDocument} />);
    // The address is a link, so it can be copied and opened in a new tab.
    const open = screen.getByRole("link", { name: "Open the document" });
    expect(open.getAttribute("href")).toBe(guide.link);
    fireEvent.click(open);
    expect(onOpenDocument).toHaveBeenCalledWith(guide.ref);
    fireEvent.click(open, { metaKey: true });
    expect(onOpenDocument).toHaveBeenCalledTimes(1);
  });

  it("opens a long section near its place, and shows the rest on request", () => {
    const units = [
      unit("h", "heading", "Alerts"),
      ...Array.from({ length: 30 }, (_, i) => unit(`l${i}`, "paragraph", `Line ${i}.`)),
    ];
    render(
      <PassageView
        passage={passage({ ref: { doc: "docs/guide/alerts.md", block: "l20" }, units })}
      />,
    );
    expect(screen.queryByText("Line 3.")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Show 17 more" }));
    expect(screen.getByText("Line 3.")).toBeTruthy();
  });

  it("draws the running component when the host can, with the place beneath", () => {
    render(
      <PassageView passage={component} drawers={{ live: () => <div data-testid="live" /> }} />,
    );
    expect(screen.getByTestId("live")).toBeTruthy();
    expect(place().textContent).toContain("Alert");
    expect(screen.queryByText("Who gets it")).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: "Text" }));
    expect(screen.queryByTestId("live")).toBeNull();
    expect(screen.getByText("Who gets it")).toBeTruthy();
  });

  it("shows a text recorded with no status or marks without an empty list", () => {
    render(
      <PassageView
        passage={passage({ units: [unit("p1", "paragraph", "", { source: text("Plain.") })] })}
      />,
    );
    expect(place().textContent).toBe("Plain.");
  });
});

describe("PassageView: what the host draws at the place", () => {
  const copy = "Copy link";

  it("puts the host's acts beside the link, and Enter on the place takes the first", () => {
    const onEnter = vi.fn();
    const renderPlace = vi.fn(() => ({ actions: <button type="button">Edit</button>, onEnter }));
    render(
      <PassageView
        passage={{ ...translated, container: { ...translated.container, kind: "document" } }}
        linkOf={() => "https://content.example.com"}
        onPlace={() => {}}
        renderPlace={renderPlace}
      />,
    );
    expect(renderPlace).toHaveBeenCalledWith(
      expect.objectContaining({
        ref: { doc: "docs/guide/alerts.md", block: "p1", edition: "nb" },
        text: expect.objectContaining({ status: "translated", waiting: true }),
        locale: "nb",
      }),
      expect.any(Function),
    );
    expect([...place().querySelectorAll("button")].map((b) => b.textContent)).toEqual(
      expect.arrayContaining(["Edit", copy]),
    );
    fireEvent.keyDown(place(), { key: "Enter" });
    expect(onEnter).toHaveBeenCalledOnce();
    // The button in it answers Enter itself.
    fireEvent.keyDown(screen.getByRole("button", { name: "Edit" }), { key: "Enter" });
    expect(onEnter).toHaveBeenCalledOnce();
  });

  it("shows the host's editor in place of the text, with the original beneath", () => {
    render(
      <PassageView
        passage={translated}
        linkOf={() => "https://content.example.com"}
        renderPlace={() => ({ editor: <textarea aria-label="Text" /> })}
      />,
    );
    expect(screen.getByRole("textbox", { name: "Text" })).toBeTruthy();
    expect(place().textContent).not.toContain("Et varsel når én person.");
    expect(place().textContent).toContain("An alert reaches one person.");
    expect(screen.queryByRole("button", { name: copy })).toBeNull();
  });

  it("keeps the original in sight while its first translation is written", () => {
    const view = (editor?: React.ReactNode) => (
      <PassageView
        passage={{ ...translated, ref: { ...translated.ref, block: "l2" } }}
        renderPlace={() => ({ editor })}
      />
    );
    const { rerender } = render(view());
    const said = () => place().textContent!.split("Name the export that stopped.").length - 1;
    expect(said()).toBe(1);
    rerender(view(<textarea aria-label="Text" />));
    expect(screen.getByRole("textbox", { name: "Text" })).toBeTruthy();
    expect(said()).toBe(1);
    expect(side(place(), "source").textContent).toBe("Name the export that stopped.");
  });
});
