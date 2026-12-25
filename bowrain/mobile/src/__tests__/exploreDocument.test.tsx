import {
  neighboursFromServer,
  type DocumentPage,
  type NeighboursAnswer,
} from "@neokapi/bowrain-client";
import { fireEvent, render, screen } from "@testing-library/react-native";
import type { ReactNode } from "react";
import { Linking, StyleSheet, type TextStyle } from "react-native";

import { DocumentScreen } from "../components/explore/DocumentScreen";
import NodeScreen from "../app/(tabs)/(context)/explore/[ws]/[project]/node";
import { DocumentView } from "../components/explore/DocumentView";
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

const mockDocument = jest.fn();
const mockNeighbours = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      documentBlocks: (...a: unknown[]) => mockDocument(...a),
      contextNeighbours: (...a: unknown[]) => mockNeighbours(...a),
      contextSimilar: () =>
        Promise.resolve({ shelf: { relation: "similar", kind: "block", total: 0, items: [] } }),
      with: () => client,
    };
    return { client, session: { serverUrl: "https://h" } };
  },
}));

const scope = { workspace: "ws", project: "p" };

beforeEach(() => jest.clearAllMocks());

describe("a block's document", () => {
  it("reads on until it holds the block, marks it, and shows a data file's keys", async () => {
    const first: DocumentPage = {
      blocks: [
        {
          id: "r1",
          unit: "title",
          role: "heading",
          level: 1,
          source: [{ text: "Checkout" }],
          translatable: true,
        },
        {
          id: "r2",
          unit: "intro",
          role: "paragraph",
          source: [{ text: "Pay for your order." }],
          translatable: true,
        },
      ],
      nextOffset: 2,
    };
    const second: DocumentPage = {
      blocks: [
        {
          id: "r3",
          unit: "cart.empty",
          key: "cart.empty",
          role: "paragraph",
          source: [{ text: "Your cart is empty" }],
          translatable: true,
        },
      ],
    };
    mockDocument.mockResolvedValueOnce(first).mockResolvedValueOnce(second);
    await render(
      withTestProviders(
        <DocumentView scope={scope} item="ui/en.json" unit="cart.empty" locales={["nb"]} />,
      ),
    );
    expect(await screen.findByTestId("explore-document-focus")).toHaveTextContent(
      "cart.emptyYour cart is empty",
    );
    expect(mockDocument.mock.calls.map((c) => c[2])).toEqual([
      { locale: undefined, offset: 0 },
      { locale: undefined, offset: 2 },
    ]);
    expect(screen.getByText("Checkout")).toBeTruthy();
    expect(screen.queryByTestId("explore-document-missing")).toBeNull();
  });

  it("reads in a translation, and a block with none reads as its source", async () => {
    const page = (locale?: string): DocumentPage => ({
      blocks: [
        {
          id: "r1",
          unit: "a",
          role: "paragraph",
          source: [{ text: "Save" }],
          target: locale ? [{ text: "Lagre" }] : undefined,
          translatable: true,
        },
        {
          id: "r2",
          unit: "b",
          role: "paragraph",
          source: [{ text: "Cancel" }],
          translatable: true,
        },
      ],
    });
    mockDocument.mockImplementation((_s, _i, o: { locale?: string }) =>
      Promise.resolve(page(o.locale)),
    );
    await render(
      withTestProviders(<DocumentView scope={scope} item="ui/en.json" unit="a" locales={["nb"]} />),
    );
    expect(await screen.findByText("Save")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("explore-document-locale-nb"));
    expect(await screen.findByText("Lagre")).toBeTruthy();
    expect(screen.getByText("Cancel")).toBeTruthy();
    expect(mockDocument).toHaveBeenLastCalledWith(scope, "ui/en.json", { locale: "nb", offset: 0 });
  });

  it("shows a text the way its document does, where that can be read", async () => {
    const at = (start: number, end: number) => ({
      kind: "range" as const,
      start: { run: 0, offset: start },
      end: { run: 0, offset: end },
    });
    const crafted = { value: "red;background:url(https://example.com/x)" };
    mockDocument.mockResolvedValue({
      blocks: [
        {
          id: "r1",
          unit: "a",
          role: "heading",
          level: 1,
          source: [{ text: "Visit report" }],
          appearance: { align: "center", color: { value: "#1f3864" }, size: "xx-large" },
          translatable: true,
        },
        {
          id: "r2",
          unit: "b",
          role: "paragraph",
          source: [{ text: "Send an alert, then an alert again" }],
          looks: [
            { span: at(23, 28), background: { value: "#ffff00" }, size: "large" },
            { span: at(0, 4), color: crafted, background: crafted },
          ],
          translatable: true,
        },
        {
          id: "r3",
          unit: "c",
          role: "cell",
          source: [{ text: "What we saw" }],
          target: [{ text: "Det vi så" }],
          cellBackground: { value: "#1f3864" },
          looks: [{ span: at(0, 4), color: { value: "#1f3864" } }],
          translatable: true,
        },
      ],
    } satisfies DocumentPage);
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
    expect(styleOf(screen.getByTestId("explore-document-ground")).backgroundColor).toBe("#1f3864");
    expect(looks[1]).toHaveTextContent("What");
    expect(styleOf(looks[1]).color).not.toBe("#1f3864");

    await fireEvent.press(screen.getByTestId("explore-document-locale-nb"));
    const translated = await screen.findByText("Det vi så");
    expect(styleOf(translated).color).toBe("#f1f3f5");
  });

  it("shows a workbook's texts in their cells, and what no sheet shows at the end", async () => {
    const at = (
      id: string,
      source: string,
      over: Partial<DocumentPage["blocks"][number]> = {},
    ) => ({
      id,
      unit: id,
      role: "cell",
      source: [{ text: source }],
      translatable: true,
      ...over,
    });
    const nb = (text: string) => ({ target: [{ text }] });
    mockDocument.mockResolvedValue({
      blocks: [
        at("s1", "Rota", { role: "heading", level: 2, translatable: false }),
        at("a1", "On call", { others: 2, ...nb("På vakt") }),
        at("a2", "On call", {
          translatable: false,
          repeats: "si0",
          hidden: true,
          ...nb("På vakt"),
        }),
        at("b2", "Olaf", { hidden: true, ...nb("Olav") }),
        at("s2", "Last year", { role: "heading", level: 2, translatable: false, hidden: true }),
        at("c1", "Lost text", { translatable: false, repeats: "si9", hidden: true }),
        at("x1", "Sweep the slipway", { outside: true, ...nb("Fei slippen") }),
        at("x2", "Harbour office", { outside: true }),
      ],
    } satisfies DocumentPage);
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
    // A name that leads to no text leaves the cell its own words.
    expect(screen.getByText("Lost text")).toBeTruthy();
    expect(screen.getByTestId("explore-document-focus")).toHaveTextContent(
      "På vaktAlso in 2 other cells",
    );
    // Once for the hidden row, and once for the hidden sheet.
    expect(screen.getAllByText("Hidden in the document")).toHaveLength(2);
    expect(screen.getAllByText("Other texts in this file")).toHaveLength(1);
  });

  it("says so when the block is not in the file", async () => {
    mockDocument.mockResolvedValue({
      blocks: [
        { id: "r1", unit: "a", role: "paragraph", source: [{ text: "Save" }], translatable: true },
      ],
    } satisfies DocumentPage);
    await render(
      withTestProviders(<DocumentView scope={scope} item="ui/en.json" unit="gone" locales={[]} />),
    );
    expect(await screen.findByTestId("explore-document-missing")).toBeTruthy();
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
    mockDocument.mockResolvedValue({
      blocks: [
        {
          id: "r1",
          unit: "actions.save",
          role: "paragraph",
          source: [{ text: "Save" }],
          target: [{ text: "Lagre" }],
          translatable: true,
        },
      ],
    } satisfies DocumentPage);
    const open = jest.spyOn(Linking, "openURL").mockResolvedValue(undefined);
    await render(withTestProviders(<DocumentScreen />));

    expect(await screen.findByText("Lagre")).toBeTruthy();
    expect(screen.getByTestId("explore-document-focus")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("explore-document-web"));
    expect(open).toHaveBeenCalledWith(
      "https://h/ws/p/p/s/main/at/ui/en.json?block=actions.save&edition=nb&web=1",
    );
  });
});
