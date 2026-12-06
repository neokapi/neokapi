import {
  mapFromServer,
  neighboursFromServer,
  type MapSummary,
  type NeighboursAnswer,
} from "@neokapi/bowrain-client";
import { fireEvent, render, screen, waitFor } from "@testing-library/react-native";

import "../lib/i18n";
import Explore from "../app/(tabs)/explore/index";
import NodeScreen from "../app/(tabs)/explore/[ws]/[project]/node";
import { needsALook } from "../lib/explore";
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

const mockMap = jest.fn();
const mockNeighbours = jest.fn();
const mockSimilar = jest.fn();
const mockUses = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      contextMap: (...a: unknown[]) => mockMap(...a),
      contextNeighbours: (...a: unknown[]) => mockNeighbours(...a),
      contextSimilar: (...a: unknown[]) => mockSimilar(...a),
      contextExplain: async () => ({ aspects: [] }),
      pinnedCollections: async () => [],
      conceptUses: (...a: unknown[]) => mockUses(...a),
      searchConcepts: async () => [],
      with: () => client,
    };
    return { client };
  },
}));

const map: MapSummary = mapFromServer({
  by: "point",
  blocks: 600,
  unavailable: [],
  notes: [],
  tiles: [
    { ref: { kind: "point", id: "kapimart/store" }, blocks: 340, translatable: 340, health: {} },
    {
      ref: { kind: "point", id: "kapimart/web" },
      blocks: 200,
      translatable: 200,
      health: { stale: 4 },
    },
    {
      ref: { kind: "point", id: "kapimart/legal" },
      blocks: 60,
      translatable: 60,
      health: { stale: 1, over_limit: 2 },
    },
  ],
});

beforeEach(() => {
  jest.clearAllMocks();
  mockMap.mockResolvedValue(map);
});

describe("needsALook", () => {
  it("lists the places over a limit first, then the stale ones, and leaves settled ones out", () => {
    expect(needsALook(map).map((t) => t.ref.id)).toEqual(["kapimart/legal", "kapimart/web"]);
    expect(needsALook(undefined)).toEqual([]);
  });
});

describe("the Explore tab", () => {
  it("draws the map, the lenses and the places that need a look", async () => {
    await render(withTestProviders(<Explore />));
    await screen.findByTestId("explore-map");
    expect(screen.getByTestId("explore-tile-kapimart/store")).toBeTruthy();
    expect(screen.getByTestId("explore-look-kapimart/legal")).toBeTruthy();
    expect(screen.getByText("2 over a limit")).toBeTruthy();
    expect(screen.getByTestId("explore-lens-terms")).toBeDisabled();

    await fireEvent.press(screen.getByTestId("explore-tile-kapimart/web"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "point:kapimart/web", label: "" },
    });
  });
});

describe("a block's page", () => {
  const block: NeighboursAnswer = neighboursFromServer({
    subject: {
      ref: { kind: "block", id: "k1", label: "u-1" },
      text: "Add to cart",
      document: "store/en/cart.json",
      point: "kapimart/store",
      kind: "string",
    },
    content: {
      source: { locale: "en", text: "Add to cart" },
      targets: [
        {
          locale: "de",
          text: "In den Warenkorb legen und sofort zur Kasse gehen",
          status: "translated",
        },
        { locale: "nb", text: "Legg i handlekurven", status: "translated", truncated: true },
      ],
      cap: 2000,
    },
    limits: [
      { locale: "de", limit: { max_chars: 30 }, chars: 50, lines: 1, words: 9, over: true },
      { locale: "nb", limit: { max_chars: 30 }, chars: 19, lines: 1, words: 3 },
    ],
    shelves: [
      {
        relation: "uses_term",
        kind: "concept",
        total: 1,
        items: [{ ref: { kind: "concept", id: "km-001", label: "cart" }, weight: 1 }],
      },
      { relation: "blessed_by", kind: "decision", total: 0, items: [] },
      { relation: "same_document", kind: "block", total: 0, items: [] },
    ],
    notes: [],
  });

  it("shows the trail, the card and the shelves, and asks again for each way of being alike", async () => {
    mockParams = { ws: "ws", project: "p", ref: "block:k1" };
    mockNeighbours.mockResolvedValue(block);
    mockSimilar.mockResolvedValue({
      subject: block.subject,
      mode: "point",
      shelf: { relation: "same_point_kind", kind: "block", total: 0, items: [] },
      notes: [],
    });
    await render(withTestProviders(<NodeScreen />));
    await screen.findByTestId("explore-block-card");
    // The first translation shows, with the server's verdict on its length.
    expect(
      await screen.findByText("In den Warenkorb legen und sofort zur Kasse gehen"),
    ).toBeTruthy();
    expect(screen.getByText("50 of 30 characters")).toBeTruthy();
    expect(screen.getByText("20 over")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("explore-locale-nb"));
    expect(screen.getByText("Legg i handlekurven")).toBeTruthy();
    expect(screen.getByTestId("explore-block-target-cut")).toBeTruthy();
    expect(screen.queryByText("20 over")).toBeNull();
    expect(screen.getByTestId("pin-button")).toBeTruthy();
    expect(screen.getByText("kapimart / store")).toBeTruthy();
    expect(screen.getByText("cart.json")).toBeTruthy();
    expect(screen.getByText("Terms in it")).toBeTruthy();
    expect(screen.getByText("Nothing decided on this block yet")).toBeTruthy();

    await fireEvent.press(screen.getByTestId("explore-mode-wording"));
    await waitFor(() =>
      expect(mockSimilar).toHaveBeenLastCalledWith(
        { workspace: "ws", project: "p" },
        "k1",
        "wording",
      ),
    );

    await fireEvent.press(screen.getByTestId("explore-item-concept"));
    expect(mockPush).toHaveBeenLastCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "concept:km-001", label: "cart" },
    });
  });
});

describe("a term's page", () => {
  it("draws a bar per place and the uses that break the term", async () => {
    mockParams = { ws: "ws", project: "p", ref: "concept:km-001", label: "cart" };
    mockNeighbours.mockResolvedValue(
      neighboursFromServer({
        subject: { ref: { kind: "concept", id: "km-001" }, weight: 14 },
        shelves: [
          { relation: "used_in", kind: "block", total: 14, items: [] },
          {
            relation: "sits_at",
            kind: "point",
            total: 2,
            items: [
              { ref: { kind: "point", id: "kapimart/store" }, weight: 13 },
              { ref: { kind: "point", id: "kapimart/web" }, weight: 1 },
            ],
          },
          { relation: "used_with", kind: "concept", total: 0, items: [] },
        ],
        notes: [],
      }),
    );
    mockUses.mockResolvedValue({
      uses: [
        {
          projectId: "p",
          term: "basket",
          discouraged: true,
          occurrences: 1,
          text: "Your basket is empty",
          document: "web/en/faq.md",
        },
      ],
      usesTotal: 1,
      partial: false,
    });
    await render(withTestProviders(<NodeScreen />));
    await screen.findByTestId("explore-term-card");
    expect(screen.getAllByTestId("explore-usage-bar")).toHaveLength(2);
    expect(screen.getByText("13 blocks")).toBeTruthy();
    expect(await screen.findByText("Your basket is empty")).toBeTruthy();
  });
});
