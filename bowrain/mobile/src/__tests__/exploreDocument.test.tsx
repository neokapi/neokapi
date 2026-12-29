import { ApiError, neighboursFromServer, type NeighboursAnswer } from "@neokapi/bowrain-client";
import type { Passage, PassageMark, PassageRequest, PassageText } from "@neokapi/contract-types";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";
import type { ReactNode } from "react";
import { Linking, StyleSheet, type TextStyle } from "react-native";

import { DocumentScreen } from "../components/explore/DocumentScreen";
import NodeScreen from "../app/(tabs)/(context)/explore/[ws]/[project]/node";
import { DocumentView } from "../components/explore/DocumentView";
import { cellOf, passageOf, say, unitOf } from "./passages";
import { withTestProviders } from "./testProviders";

const mockPush = jest.fn();
let mockParams: Record<string, string> = {};
jest.mock("expo-router", () => ({
  router: { push: (...a: unknown[]) => mockPush(...a), dismissTo: jest.fn() },
  Stack: {
    Screen: ({ options }: { options?: { headerRight?: () => ReactNode } }) =>
      options?.headerRight?.() ?? null,
  },
  useLocalSearchParams: () => mockParams,
}));

jest.mock("../lib/recentProject", () => ({
  useRecentProject: () => ({ ws: "ws", project: "p", name: "KapiMart" }),
}));

const mockPassage = jest.fn();
const mockNeighbours = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      readPassage: (...a: unknown[]) => mockPassage(...a),
      contextNeighbours: (...a: unknown[]) => mockNeighbours(...a),
      contextSimilar: () =>
        Promise.resolve({ shelf: { relation: "similar", kind: "block", total: 0, items: [] } }),
      with: () => client,
    };
    return { client, session: { serverUrl: "https://h" } };
  },
}));

const scope = { workspace: "ws", project: "p" };

/** Answers as the server does: a request that wants no marks gets none. */
const answers = (passage: Passage) => (_scope: unknown, request: PassageRequest) =>
  Promise.resolve(request.marks ? { ...passage, marks: [], unread: undefined } : passage);

const refused = (code: string, field?: string) =>
  new ApiError(code === "stale" ? 409 : 404, code, { refusal: { code, field, message: code } });

const range = (start: number, end: number) => ({
  kind: "range" as const,
  start: { run: 0, offset: start },
  end: { run: 0, offset: end },
});

beforeEach(() => jest.clearAllMocks());

describe("a document", () => {
  it("opens at a place, marks it, and shows a data file's keys", async () => {
    mockPassage.mockImplementation(
      answers(
        passageOf(
          [
            unitOf("title", "Checkout", { role: "text", name: "title" }),
            unitOf("intro", "Pay for your order.", { role: "text", name: "intro" }),
            unitOf("cart.empty", "Your cart is empty", { role: "text", name: "cart.empty" }),
          ],
          { ref: { doc: "ui/en.json", block: "cart.empty" } },
        ),
      ),
    );
    await render(
      withTestProviders(
        <DocumentView scope={scope} item="ui/en.json" unit="cart.empty" locales={["nb"]} />,
      ),
    );
    expect(await screen.findByTestId("explore-document-focus")).toHaveTextContent(
      "cart.emptyYour cart is empty",
    );
    expect(mockPassage.mock.calls[0]).toEqual([
      scope,
      { ref: { doc: "ui/en.json", block: "cart.empty" }, extent: "document", marks: [] },
    ]);
    expect(screen.queryByRole("header")).toBeNull();
    expect(screen.queryByTestId("explore-document-missing")).toBeNull();
  });

  it("reads in a translation, and a text with none reads as its source", async () => {
    mockPassage.mockImplementation((_scope: unknown, { ref }: PassageRequest) =>
      Promise.resolve(
        passageOf(
          [
            unitOf("a", "Save", ref.edition ? { edition: say("Lagre") } : {}),
            unitOf("b", "Cancel"),
          ],
          { ref },
        ),
      ),
    );
    await render(
      withTestProviders(<DocumentView scope={scope} item="ui/en.json" unit="a" locales={["nb"]} />),
    );
    expect(await screen.findByText("Save")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("explore-document-locale-nb"));
    expect(await screen.findByText("Lagre")).toBeTruthy();
    // The original stands beside the translation at the place alone.
    expect(screen.getByTestId("passage-original")).toHaveTextContent("Save");
    expect(screen.getByText("Cancel")).toBeTruthy();
    expect(mockPassage).toHaveBeenLastCalledWith(scope, {
      ref: { doc: "ui/en.json", block: "a", edition: "nb" },
      extent: "document",
    });
  });

  it("draws every run: a placeholder, a pair and a plural", async () => {
    const runs = [
      { text: "Hello " },
      { ph: { id: "1", type: "code:variable", data: "{name}", equiv: "{name}" } },
      { text: ", you have " },
      { pcOpen: { id: "2", type: "fmt:bold", data: "<b>" } },
      { text: "new" },
      { pcClose: { id: "2", type: "fmt:bold", data: "</b>" } },
      { text: " mail: " },
      {
        plural: {
          pivot: "n",
          forms: { one: [{ text: "one letter" }], other: [{ text: "many letters" }] },
        },
      },
    ] as PassageText["runs"];
    mockPassage.mockImplementation(answers(passageOf([unitOf("a", { runs, rev: "r:1" })])));
    await render(withTestProviders(<DocumentView scope={scope} item="ui/en.json" locales={[]} />));
    await screen.findByText(/Hello/);
    const said = screen.getByTestId("explore-document");
    for (const part of ["name", "new", "one letter", "many letters"]) {
      expect(said).toHaveTextContent(new RegExp(part));
    }
  });

  it("lets a text flow as in a page, and keeps the line breaks of a string", async () => {
    mockPassage.mockImplementation(
      answers(
        passageOf([
          unitOf("a", "Moor at the quay\n  before noon", { markup: "markdown" }),
          unitOf("b", "Open\nClosed", { role: "text" }),
          unitOf("c", "Pay first", { role: "list_item", markup: "markdown" }),
          unitOf("d", "Then sign", { role: "list_item", markup: "markdown", marker: "2." }),
        ]),
      ),
    );
    await render(withTestProviders(<DocumentView scope={scope} item="a.md" locales={[]} />));
    expect(await screen.findByText("Moor at the quay before noon")).toBeTruthy();
    expect(screen.getByText("Open\nClosed", { normalizer: (s) => s })).toBeTruthy();
    expect(screen.getByText("•")).toBeTruthy();
    expect(screen.getByText("2.")).toBeTruthy();
  });

  it("marks the words the engine names, and opens what is recorded about them", async () => {
    const mark = (start: number, end: number, over: Partial<PassageMark>): PassageMark => ({
      kind: "finding",
      id: "r1",
      ref: { doc: "doc", block: "a" },
      span: range(start, end),
      title: "Use one word for it",
      ...over,
    });
    mockPassage.mockImplementation(
      answers(
        passageOf([unitOf("a", "The berth by the berth")], {
          marks: [
            mark(17, 22, { fails: true, suggestion: "quay" }),
            mark(13, 22, { kind: "voice", id: "r2", title: "Say less" }),
          ],
          unread: [{ kind: "term", why: "not_kept" }],
        }),
      ),
    );
    await render(withTestProviders(<DocumentView scope={scope} item="a.md" locales={[]} />));
    // The later "berth" is marked, and the words before both marks are as they were.
    expect(await screen.findByText("Not checked here: terms")).toBeTruthy();
    const marked = screen.getAllByTestId("run-mark");
    expect(marked.map((m) => m.props.children as string)).toEqual(["the ", "berth"]);
    // A finding that fails shows its sign, and so does the other.
    expect(screen.getAllByTestId("passage-mark-sign")).toHaveLength(2);
    await fireEvent.press(marked[1]);
    const said = screen.getAllByTestId("passage-mark-details");
    expect(said).toHaveLength(2);
    expect(said.find((d) => within(d).queryByText("Use one word for it"))).toHaveTextContent(
      /Fails the check.*Use instead.*quay/,
    );
  });

  it("lists a mark that has no words to sit on, and a change at the place alone", async () => {
    const about = (block: string, over: Partial<PassageMark>): PassageMark => ({
      kind: "finding",
      id: `${block}-${over.title}`,
      ref: { doc: "doc", block },
      title: "",
      ...over,
    });
    // A mark on a code: the variable of the first text.
    const code = { kind: "run", runId: "1" } as const;
    const runs = [
      { text: "Hello " },
      { ph: { id: "1", type: "code:variable", data: "{name}", equiv: "{name}" } },
    ] as PassageText["runs"];
    mockPassage.mockImplementation(
      answers(
        passageOf(
          [
            unitOf("a", { runs, rev: "r:1" }),
            unitOf("b", "**Save** the draft", { role: "text", markup: "markdown" }),
            cellOf("c", "Fram", { row: 1, column: 1 }),
          ],
          {
            ref: { doc: "doc", block: "a" },
            marks: [
              about("a", { title: "Keep the name", span: code }),
              about("a", { title: "Written here", kind: "change" }),
              about("b", { title: "Say keep", span: range(9, 12) }),
              about("b", { title: "Written there", kind: "change" }),
              about("c", { title: "Too long" }),
            ],
          },
        ),
      ),
    );
    await render(
      withTestProviders(<DocumentView scope={scope} item="doc" unit="a" locales={[]} />),
    );
    await screen.findByText("Keep the name");
    expect(
      screen
        .getAllByTestId("passage-recorded")
        .map((r) => within(r).getByText(/\w/).props.children),
    ).toEqual(["Written here", "Keep the name", "Say keep"]);
    // A cell has room for the sign, which says the words aloud and opens them.
    await fireEvent.press(screen.getByLabelText("Too long"));
    expect(screen.getByTestId("passage-mark-details")).toHaveTextContent(/Too long/);
  });

  it("marks a term the translation misses, on the original beside it", async () => {
    mockPassage.mockImplementation(
      answers(
        passageOf([unitOf("a", "Moor at the quay", { edition: say("Fortøy her") })], {
          ref: { doc: "doc", block: "a", edition: "nb" },
          marks: [
            {
              kind: "term",
              id: "c1",
              ref: { doc: "doc", block: "a" },
              span: range(12, 16),
              state: "missed",
              fails: true,
              title: "quay: kai",
            },
          ],
        }),
      ),
    );
    await render(
      withTestProviders(
        <DocumentView scope={scope} item="doc" unit="a" locales={["nb"]} initialLocale="nb" />,
      ),
    );
    const original = await screen.findByTestId("passage-original");
    await waitFor(() => expect(within(original).getByTestId("run-mark")).toHaveTextContent("quay"));
    await fireEvent.press(within(original).getByTestId("run-mark"));
    expect(screen.getByTestId("passage-mark-details")).toHaveTextContent(/Fails the check/);
  });

  it("shows a text the way its document does, where that can be read", async () => {
    const crafted = { value: "red;background:url(https://example.com/x)" };
    const ground = { value: "#1f3864" };
    mockPassage.mockImplementation((_scope: unknown, { ref }: PassageRequest) =>
      Promise.resolve(
        passageOf(
          [
            unitOf("a", "Visit report", {
              role: "heading",
              level: 1,
              appearance: { align: "center", color: ground, size: "xx-large" },
            }),
            unitOf("b", "Send an alert, then an alert again", {
              looks: [
                { span: range(23, 28), background: { value: "#ffff00" }, size: "large" },
                { span: range(0, 4), color: crafted, background: crafted },
              ],
            }),
            cellOf(
              "c",
              "What we saw",
              { row: 1, column: 1, background: ground },
              {
                looks: [{ span: range(0, 4), color: ground }],
                ...(ref.edition ? { edition: say("Det vi så") } : {}),
              },
            ),
          ],
          { ref },
        ),
      ),
    );
    await render(
      withTestProviders(<DocumentView scope={scope} item="visit.docx" locales={["nb"]} />),
    );
    // The style of the words, or the nearest one around them.
    const styleOf = (words: ReturnType<typeof screen.getByText>): TextStyle => {
      for (let el: typeof words | null = words; el; el = el.parent) {
        const style = StyleSheet.flatten(el.props.style as TextStyle | undefined);
        if (style && Object.keys(style).length > 0) return style;
      }
      return {};
    };
    const heading = await screen.findByText("Visit report");
    expect(styleOf(heading)).toMatchObject({ textAlign: "center", color: "#1f3864" });
    expect(styleOf(heading).fontSize).toBeUndefined();

    // What is no colour draws nothing: the first look has no element.
    const looks = screen.getAllByTestId("run-look");
    expect(looks.map((l) => styleOf(l).backgroundColor)).toEqual(["#ffff00", undefined]);
    expect(looks[0]).toHaveTextContent("alert");
    expect(screen.getByText("Send an alert, then an alert again")).toBeTruthy();

    // Dark blue on dark blue cannot be read, so the ink is another.
    expect(looks[1]).toHaveTextContent("What");
    expect(styleOf(looks[1]).color).not.toBe("#1f3864");
    expect(StyleSheet.flatten(screen.getByTestId("explore-document-cell").props.style)).toEqual(
      expect.objectContaining({ backgroundColor: "#1f3864" }),
    );

    await fireEvent.press(screen.getByTestId("explore-document-locale-nb"));
    const translated = await screen.findByText("Det vi så");
    expect(styleOf(translated).color).toBe("#f1f3f5");
  });

  it("shows a workbook as its sheets, and what no sheet shows at the end", async () => {
    const nb = (text: string) => ({ edition: say(text) });
    const at = (table: string, row: number, column: number) => ({ table, row, column });
    const sheet = { role: "heading", level: 2, fixed: true } as const;
    mockPassage.mockImplementation(
      answers(
        passageOf(
          [
            unitOf("s1", "Rota", sheet),
            cellOf("a1", "On call", { ...at("s1", 1, 1), name: "A1", others: 2 }, nb("På vakt")),
            cellOf("a2", "On call", at("s1", 2, 1), {
              repeats: { doc: "doc", block: "si0" },
              hidden: true,
              ...nb("På vakt"),
            }),
            cellOf("b2", "Olaf", at("s1", 2, 2), { hidden: true, ...nb("Olav") }),
            unitOf("s2", "Last year", { ...sheet, hidden: true }),
            unitOf("x1", "Sweep the slipway", { outside: true, ...nb("Fei slippen") }),
            unitOf("x2", "Harbour office", { outside: true }),
          ],
          { ref: { doc: "rota.xlsx", block: "a1", edition: "nb" } },
        ),
      ),
    );
    await render(
      withTestProviders(
        <DocumentView
          scope={scope}
          item="rota.xlsx"
          unit="a1"
          locales={["nb"]}
          initialLocale="nb"
        />,
      ),
    );
    expect(await screen.findAllByText("På vakt")).toHaveLength(2);
    expect(screen.getByTestId("explore-document-focus")).toHaveTextContent(
      "På vaktOn callAlso in 2 other cells",
    );
    // Once for the hidden row, and once for the hidden sheet.
    expect(screen.getAllByText("Hidden in the document")).toHaveLength(1);
    expect(screen.getAllByLabelText("Hidden in the document")).toHaveLength(1);
    expect(screen.getAllByText("Other blocks in this file")).toHaveLength(1);
  });

  it("reads on in both directions, from where each page ends", async () => {
    const page = (name: string, over: Partial<Passage>) =>
      passageOf([unitOf(name, name)], { ref: { doc: "a.md" }, ...over });
    mockPassage.mockImplementation((_scope: unknown, { cursor }: PassageRequest) =>
      Promise.resolve(
        cursor === "up"
          ? page("above", {})
          : page("here", { ref: { doc: "a.md", block: "here" }, before: "up" }),
      ),
    );
    await render(
      withTestProviders(<DocumentView scope={scope} item="a.md" unit="here" locales={[]} />),
    );
    await fireEvent.press(await screen.findByText("Show more before"));
    expect(await screen.findByText("above")).toBeTruthy();
    expect(mockPassage).toHaveBeenCalledWith(scope, { ref: { doc: "a.md" }, cursor: "up" });
    expect(screen.queryByText("Show more before")).toBeNull();
    expect(screen.getByTestId("explore-document-focus")).toHaveTextContent("here");
  });

  it("shows the document and says so when the text is gone", async () => {
    mockPassage.mockImplementation((_scope: unknown, { ref }: PassageRequest) =>
      ref.block
        ? Promise.reject(refused("not_found", "block"))
        : Promise.resolve(passageOf([unitOf("a", "Save")])),
    );
    await render(
      withTestProviders(<DocumentView scope={scope} item="ui/en.json" unit="gone" locales={[]} />),
    );
    expect(await screen.findByTestId("explore-document-missing")).toBeTruthy();
    expect(screen.getByText("Save")).toBeTruthy();
  });

  it("says when the project has no such document", async () => {
    mockPassage.mockRejectedValue(refused("not_found", "doc"));
    await render(withTestProviders(<DocumentView scope={scope} item="gone.md" locales={[]} />));
    expect(await screen.findByTestId("explore-document-absent")).toBeTruthy();
    expect(screen.queryByText("Try again")).toBeNull();
  });

  it("offers to try again when the document could not be read", async () => {
    mockPassage.mockRejectedValue(new ApiError(503, "busy", {}));
    await render(withTestProviders(<DocumentView scope={scope} item="a.md" locales={[]} />));
    const again = await screen.findByText("Try again");
    mockPassage.mockImplementation(answers(passageOf([unitOf("a", "Save")])));
    await fireEvent.press(again);
    expect(await screen.findByText("Save")).toBeTruthy();
  });

  it("reads on at the end, and says when the rest could not be read", async () => {
    let busy = true;
    mockPassage.mockImplementation((_scope: unknown, { cursor }: PassageRequest) => {
      if (!cursor) return Promise.resolve(passageOf([unitOf("a", "First")], { after: "down" }));
      if (busy) return Promise.reject(new ApiError(503, "busy", {}));
      return Promise.resolve(passageOf([unitOf("b", "Last")]));
    });
    await render(withTestProviders(<DocumentView scope={scope} item="a.md" locales={[]} />));
    await screen.findByText("First");
    await fireEvent(screen.getByTestId("explore-document"), "endReached");
    await screen.findByTestId("explore-document-failed");
    busy = false;
    await fireEvent.press(screen.getByText("Try again"));
    expect(await screen.findByText("Last")).toBeTruthy();
    expect(screen.getByText("First")).toBeTruthy();
    expect(screen.queryByTestId("explore-document-failed")).toBeNull();
  });

  it("reads the document again when a page no longer fits it", async () => {
    let changed = false;
    mockPassage.mockImplementation((_scope: unknown, { cursor }: PassageRequest) => {
      if (cursor) {
        changed = true;
        return Promise.reject(refused("stale", "cursor"));
      }
      return Promise.resolve(
        changed
          ? passageOf([unitOf("a", "First, rewritten")])
          : passageOf([unitOf("a", "First")], { after: "down" }),
      );
    });
    await render(withTestProviders(<DocumentView scope={scope} item="a.md" locales={[]} />));
    await screen.findByText("First");
    await fireEvent(screen.getByTestId("explore-document"), "endReached");
    expect(await screen.findByText("First, rewritten")).toBeTruthy();
  });

  it("names the columns of a table that is opened further down", async () => {
    const at = (row: number, column: number) => ({ table: "h1", row, column, columns: 2 });
    const heads = [
      cellOf("h1", "Berth", { ...at(1, 1), header: true, first: true }),
      cellOf("h2", "Boat", { ...at(1, 2), header: true }),
    ];
    const cells = [cellOf("c1", "Berth 70", at(70, 1)), cellOf("c2", "Fram", at(70, 2))];
    mockPassage.mockImplementation((_scope: unknown, { ref }: PassageRequest) =>
      Promise.resolve(
        ref.block === "h1"
          ? passageOf(heads, { ref })
          : passageOf(cells, { ref: { doc: "doc", block: "c1" }, before: "up" }),
      ),
    );
    await render(
      withTestProviders(<DocumentView scope={scope} item="doc" unit="c1" locales={[]} />),
    );
    expect(await screen.findByText("Boat")).toBeTruthy();
    expect(screen.getByText("Fram")).toBeTruthy();
    expect(screen.getByText("Show more before")).toBeTruthy();
  });

  it("says that nothing was checked when what is recorded could not be read", async () => {
    mockPassage.mockImplementation((_scope: unknown, { marks }: PassageRequest) =>
      marks
        ? Promise.resolve(passageOf([unitOf("a", "Save")]))
        : Promise.reject(new ApiError(503, "busy", {})),
    );
    await render(withTestProviders(<DocumentView scope={scope} item="a.md" locales={[]} />));
    expect(await screen.findByText(/^Could not be read this time: .*terms/)).toBeTruthy();
    expect(screen.getByText("Save")).toBeTruthy();
  });
});

describe("View in document", () => {
  it("opens the block's document in the app, at the block, with its languages", async () => {
    mockParams = { ws: "ws", project: "p", ref: "block:k1" };
    const answer: NeighboursAnswer = neighboursFromServer({
      subject: { ref: { kind: "block", id: "k1" }, text: "Save", document: "ui/en.json" },
      content: {
        source: { text: "Save", locale: "en" },
        targets: [
          { text: "Lagre", locale: "nb" },
          { text: "Sichern", locale: "de" },
        ],
        cap: 2000,
        unit: "actions.save",
      },
      shelves: [],
      notes: [],
    });
    mockNeighbours.mockResolvedValue(answer);
    await render(withTestProviders(<NodeScreen />));
    await fireEvent.press(await screen.findByTestId("explore-view-document"));
    expect(mockPush).toHaveBeenLastCalledWith({
      pathname: "/explore/[ws]/[project]/document",
      params: {
        ws: "ws",
        project: "p",
        item: "ui/en.json",
        unit: "actions.save",
        locales: "nb,de",
      },
    });
  });
});

describe("the document's screen", () => {
  it("opens at the place a link names, and opens the same place on the web", async () => {
    // The app path of a link to a place (appPathForLink), as the router reads it.
    mockParams = {
      ws: "ws",
      project: "p",
      item: "ui/en.json",
      unit: "actions.save",
      locale: "nb",
      locales: "nb",
    };
    mockPassage.mockImplementation(
      answers(
        passageOf([unitOf("actions.save", "Save", { edition: say("Lagre") })], {
          ref: { doc: "ui/en.json", block: "actions.save", edition: "nb" },
        }),
      ),
    );
    const open = jest.spyOn(Linking, "openURL").mockResolvedValue(undefined);
    const { rerender } = await render(withTestProviders(<DocumentScreen />));

    expect(await screen.findByText("Lagre")).toBeTruthy();
    expect(screen.getByTestId("explore-document-focus")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("explore-document-web"));
    expect(open).toHaveBeenCalledWith(
      "https://h/ws/p/p/s/main/at/ui/en.json?block=actions.save&edition=nb&web=1",
    );

    // Another link opens in the same screen, in the language it names.
    mockParams = { ws: "ws", project: "p", item: "ui/de.json", unit: "a", locales: "nb" };
    await rerender(withTestProviders(<DocumentScreen />));
    expect(mockPassage).toHaveBeenLastCalledWith(
      scope,
      expect.objectContaining({ ref: { doc: "ui/de.json", block: "a" } }),
    );
  });
});
