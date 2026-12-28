import {
  mapFromServer,
  neighboursFromServer,
  type MapSummary,
  type NeighboursAnswer,
} from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";

import Explore from "../app/(tabs)/(context)/context";
import NodeScreen from "../app/(tabs)/(context)/explore/[ws]/[project]/node";
import { needsALook } from "../lib/explore";
import { withTestProviders } from "./testProviders";

const mockPush = jest.fn();
let mockParams: Record<string, string> = {};
jest.mock("expo-router", () => ({
  router: { push: (...a: unknown[]) => mockPush(...a), dismissTo: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => mockParams,
  useNavigation: () => mockNavigation,
  useRoute: () => ({ key: "the-screen" }),
}));
const mockNavigation = { setParams: jest.fn() };

jest.mock("../lib/recentProject", () => ({
  useRecentProject: () => ({ ws: "ws", project: "p", name: "KapiMart" }),
}));

const mockMap = jest.fn();
const mockNeighbours = jest.fn();
const mockSimilar = jest.fn();
const mockUses = jest.fn();
const mockProjects = jest.fn();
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
      projects: (...a: unknown[]) => mockProjects(...a),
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

/**
 * A tile once the map has settled. The first answer comes back grouped by the
 * probe axis and the map then asks again for the axis it opens on; until that
 * answer lands the tiles take no press, and a press on one does nothing.
 */
async function settledTile(id: string) {
  await waitFor(() => expect(screen.getByTestId("explore-tiles")).not.toBeBusy());
  return screen.getByTestId(id);
}

beforeEach(() => {
  jest.clearAllMocks();
  mockMap.mockResolvedValue(map);
  mockProjects.mockResolvedValue([]);
});

describe("needsALook", () => {
  it("lists the places over a limit first, then the stale ones, and leaves settled ones out", () => {
    expect(needsALook(map).map((t) => t.ref.id)).toEqual(["kapimart/legal", "kapimart/web"]);
    expect(needsALook(undefined)).toEqual([]);
  });
});

describe("the Explore part", () => {
  it("draws the map, the lenses and the places that need a look", async () => {
    await render(withTestProviders(<Explore />));
    await screen.findByTestId("explore-map");
    expect(screen.getByTestId("explore-tile-kapimart/store")).toBeTruthy();
    expect(screen.getByTestId("explore-look-kapimart/legal")).toBeTruthy();
    expect(screen.getByText("2 over a limit")).toBeTruthy();
    expect(screen.getByTestId("explore-lens-terms")).toBeEnabled();
    expect(screen.getByTestId("explore-lens-places")).toBeSelected();

    await fireEvent.press(screen.getByTestId("explore-tile-kapimart/web"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "point:kapimart/web", label: "" },
    });
  });
});

describe("a slice of the map", () => {
  const axes = [
    { name: "brand", kind: "category", values: 2 },
    { name: "product", kind: "category", values: 1 },
    { name: "market", kind: "geo", label: "Market", values: 3 },
    { name: "age", kind: "range", label: "Reader age", unit: "years", values: 2 },
    { name: "lifecycle", kind: "ordered", label: "Lifecycle", values: 2 },
    { name: "collection", kind: "structure", values: 2 },
    { name: "file", kind: "structure", values: 4 },
  ];
  const health = { stale: 0, awaiting_review: 0, over_limit: 0, settled: 10 };
  const coord = (value: string, blocks: number, extra: object = {}) => ({
    ref: { kind: "coordinate", id: value },
    value,
    blocks,
    translatable: blocks,
    files: 1,
    health,
    ...extra,
  });
  const tilesBy: Record<string, object[]> = {
    collection: [
      { ...coord("Store", 30), ref: { kind: "collection", id: "Store" } },
      { ...coord("Web", 20), ref: { kind: "collection", id: "Web" } },
    ],
    brand: [
      coord("kapimart", 40, { health: { ...health, stale: 3 } }),
      coord("bowmart", 10),
      coord("", 5),
    ],
    market: [
      coord("world", 20, { place: { name: "World", path: ["world"] } }),
      coord("no", 15, {
        ref: { kind: "coordinate", id: "no", label: "Norway" },
        place: { name: "Norway", path: ["world", "europe", "northern-europe", "no"] },
      }),
    ],
    age: [coord("13-17", 5), coord("18-", 45)],
    lifecycle: [coord("preview", 5), coord("current", 45)],
    file: [
      {
        ...coord("web/en/a.md", 9),
        ref: { kind: "document", id: "web/en/a.md" },
      },
    ],
  };
  const answer = (groupBy: string, where: { axis: string; value: string }[] = []) =>
    mapFromServer({
      by: "axis",
      blocks: 50,
      unavailable: [],
      notes: [],
      group_by: groupBy,
      axis: axes.find((a) => a.name === groupBy) as MapSummary["axis"],
      where,
      axes: axes as MapSummary["axes"],
      tiles: (tilesBy[groupBy] ?? []) as MapSummary["tiles"],
    });

  beforeEach(() => {
    mockMap.mockImplementation(
      async (_s: unknown, q: { groupBy: string; where: { axis: string; value: string }[] }) =>
        answer(q.groupBy, q.where),
    );
  });

  it("opens on the coarsest axis that splits the project and offers every axis", async () => {
    await render(withTestProviders(<Explore />));
    await screen.findByTestId("explore-tile-kapimart");
    expect(mockMap).toHaveBeenCalledWith(expect.anything(), { groupBy: "collection", where: [] });
    expect(mockMap).toHaveBeenLastCalledWith(expect.anything(), { groupBy: "brand", where: [] });
    expect(screen.getByTestId("explore-axis-brand")).toBeSelected();
    expect(screen.getByText("Reader age")).toBeTruthy();
    expect(screen.getByText("Collection")).toBeTruthy();
    // Not set is a tile like any other.
    expect(screen.getByTestId("explore-tile-default")).toBeEnabled();
    // The shelf lists what needs a look in this slice.
    expect(screen.getByTestId("explore-look-kapimart")).toBeTruthy();
  });

  it("filters to a tapped value, groups by the next axis, and removes the filter again", async () => {
    await render(withTestProviders(<Explore />));
    await fireEvent.press(await settledTile("explore-tile-kapimart"));
    await screen.findByTestId("explore-places");
    expect(mockMap).toHaveBeenLastCalledWith(expect.anything(), {
      groupBy: "market",
      where: [{ axis: "brand", value: "kapimart" }],
    });
    expect(screen.getByText("Brand: kapimart")).toBeTruthy();
    // A geo axis draws its places grouped under the places that hold them.
    expect(screen.getByText("World › Europe › Northern europe")).toBeTruthy();
    expect(screen.getByTestId("explore-tile-no")).toBeTruthy();

    await fireEvent.press(screen.getByTestId("explore-filter-brand"));
    await waitFor(() =>
      expect(mockMap).toHaveBeenLastCalledWith(expect.anything(), { groupBy: "market", where: [] }),
    );
    expect(screen.queryByTestId("explore-filters")).toBeNull();
  });

  it("filters Not set to the files on no value of the axis", async () => {
    await render(withTestProviders(<Explore />));
    await fireEvent.press(await settledTile("explore-tile-default"));
    await waitFor(() =>
      expect(mockMap).toHaveBeenLastCalledWith(expect.anything(), {
        groupBy: expect.any(String),
        where: [{ axis: "brand", value: "" }],
      }),
    );
    expect(screen.getByText("Brand: Not set")).toBeTruthy();
  });

  it("draws an ordered axis as a sequence and a range as bands", async () => {
    await render(withTestProviders(<Explore />));
    await fireEvent.press(await screen.findByTestId("explore-axis-lifecycle"));
    await screen.findByTestId("explore-sequence");
    expect(screen.getByText("preview")).toBeTruthy();

    await fireEvent.press(screen.getByTestId("explore-axis-age"));
    await screen.findByTestId("explore-bands");
    expect(screen.getByText("13–17")).toBeTruthy();
    expect(screen.getByText("18 and over")).toBeTruthy();
    expect(screen.getByText("In years")).toBeTruthy();
  });

  it("opens a file's page from a file tile", async () => {
    await render(withTestProviders(<Explore />));
    await fireEvent.press(await screen.findByTestId("explore-axis-file"));
    await fireEvent.press(await screen.findByTestId("explore-tile-web/en/a.md"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "document:web/en/a.md", label: "" },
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

  it("says the workspace holds no terms, rather than that the block uses none", async () => {
    const termless = (empty?: string) =>
      neighboursFromServer({
        ...block,
        shelves: [{ relation: "uses_term", kind: "concept", total: 0, items: [], empty }],
      });
    const similar = {
      subject: block.subject,
      mode: "point",
      shelf: { relation: "same_point_kind", kind: "block", total: 0, items: [] },
      notes: [],
    };
    mockParams = { ws: "ws", project: "p", ref: "block:k1" };
    mockSimilar.mockResolvedValue(similar);

    mockNeighbours.mockResolvedValue(termless("no_terms"));
    const first = await render(withTestProviders(<NodeScreen />));
    expect(await screen.findByText("No terms in this workspace yet")).toBeTruthy();
    expect(screen.queryByText("No terms in this block")).toBeNull();
    await first.unmount();

    mockNeighbours.mockResolvedValue(termless());
    await render(withTestProviders(<NodeScreen />));
    expect(await screen.findByText("No terms in this block")).toBeTruthy();
  });
});

describe("a block's formatted text", () => {
  it("reads a YAML value's Markdown as the document reads and keeps its placeholder", async () => {
    const answer = neighboursFromServer({
      subject: { ref: { kind: "block", id: "k2" }, document: "checks/comment-style.yaml" },
      content: {
        source: {
          locale: "en",
          text: "Hold to `style.comments` for {count} files.",
          runs: [
            { text: "Hold to `style.comments`\nin the **profile**, for " },
            { ph: { id: "1", type: "var", data: "{count}", equiv: "{count}" } },
            { text: " files." },
          ],
        },
        targets: [],
        cap: 2000,
        markup: "markdown",
      },
      shelves: [],
      notes: [],
    } as unknown as NeighboursAnswer);
    mockParams = { ws: "ws", project: "p", ref: "block:k2" };
    mockNeighbours.mockResolvedValue(answer);
    mockSimilar.mockResolvedValue({
      subject: answer.subject,
      mode: "point",
      shelf: { relation: "same_point_kind", kind: "block", total: 0, items: [] },
      notes: [],
    });
    await render(withTestProviders(<NodeScreen />));
    await screen.findByTestId("explore-block-card");
    // The code span and the strong words are their own spans; the wrapped
    // line is joined into one paragraph.
    expect(await screen.findByText("style.comments")).toBeTruthy();
    expect(screen.getByText("profile")).toBeTruthy();
    expect(screen.getByText(" in the ")).toBeTruthy();
    expect(screen.getByTestId("run-chip")).toBeTruthy();
  });
});

describe("a page opened by a link", () => {
  const term = neighboursFromServer({
    subject: { ref: { kind: "concept", id: "km-001", label: "cart" }, weight: 1 },
    shelves: [
      { relation: "used_in", kind: "block", total: 1, items: [] },
      {
        relation: "sits_at",
        kind: "point",
        total: 1,
        items: [{ ref: { kind: "point", id: "kapimart/store" }, weight: 1 }],
      },
    ],
    notes: [],
  });

  it("shows the name of a project that was not open before, and never its id", async () => {
    let listed = (_: { id: string; name: string }[]) => {};
    mockProjects.mockReturnValue(new Promise((done) => (listed = done)));
    mockParams = { ws: "other", project: "zB62gkeM", ref: "concept:km-001", label: "cart" };
    mockNeighbours.mockResolvedValue(term);
    mockUses.mockResolvedValue({ uses: [], usesTotal: 0, partial: false });
    await render(withTestProviders(<NodeScreen />));
    await screen.findByTestId("explore-term-card");
    expect(screen.getByText("Project")).toBeTruthy();
    expect(screen.queryByText("zB62gkeM")).toBeNull();
    await act(async () => listed([{ id: "zB62gkeM", name: "Harbour" }]));
    expect(await screen.findByText("Harbour")).toBeTruthy();
  });

  it("counts one block and one place in the singular", async () => {
    mockParams = { ws: "ws", project: "p", ref: "concept:km-001", label: "cart" };
    mockNeighbours.mockResolvedValue(term);
    mockUses.mockResolvedValue({ uses: [], usesTotal: 0, partial: false });
    await render(withTestProviders(<NodeScreen />));
    const card = await screen.findByTestId("explore-term-card");
    expect(within(card).getByText("block")).toBeTruthy();
    expect(within(card).getByText("place")).toBeTruthy();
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
