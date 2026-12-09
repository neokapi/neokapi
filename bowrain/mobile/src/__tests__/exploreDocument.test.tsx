import {
  neighboursFromServer,
  type DocumentPage,
  type NeighboursAnswer,
} from "@neokapi/bowrain-client";
import { fireEvent, render, screen } from "@testing-library/react-native";

import NodeScreen from "../app/(tabs)/explore/[ws]/[project]/node";
import { DocumentView } from "../components/explore/DocumentView";
import { withTestProviders } from "./testProviders";

const mockPush = jest.fn();
let mockParams: Record<string, string> = {};
jest.mock("expo-router", () => ({
  router: { push: (...a: unknown[]) => mockPush(...a), dismissTo: jest.fn() },
  Stack: { Screen: () => null },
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
        block: "k1",
        unit: "actions.save",
        locales: "nb,de",
      },
    });
  });
});
