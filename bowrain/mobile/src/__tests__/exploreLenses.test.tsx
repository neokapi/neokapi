import {
  mapFromServer,
  neighboursFromServer,
  type MapSummary,
  type NeighboursAnswer,
} from "@neokapi/bowrain-client";
import { fireEvent, render, screen, waitFor } from "@testing-library/react-native";

import Explore from "../app/(tabs)/(context)/context";
import NodeScreen from "../app/(tabs)/(context)/explore/[ws]/[project]/node";
import PeriodScreen from "../app/(tabs)/(context)/explore/[ws]/[project]/period";
import { lensGroups, lensTone, readCoordinates, readLens, unanswered } from "../lib/lens";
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
  useRecentProject: () => ({ ws: "ws", project: "p", name: "Lens lab" }),
}));

const mockMap = jest.fn();
const mockLens = jest.fn();
const mockNeighbours = jest.fn();
const mockFeed = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      contextMap: (...a: unknown[]) => mockMap(...a),
      contextLens: (...a: unknown[]) => mockLens(...a),
      contextNeighbours: (...a: unknown[]) => mockNeighbours(...a),
      contextShelf: async () => ({ relation: "", kind: "block", total: 0, items: [] }),
      pinnedCollections: async () => [],
      searchConcepts: async () => [],
      feed: (...a: unknown[]) => mockFeed(...a),
      with: () => client,
    };
    return { client };
  },
}));

const axes = [
  { name: "product", kind: "category", values: 2 },
  { name: "collection", kind: "structure", values: 3 },
  { name: "file", kind: "structure", values: 600 },
];
const health = { stale: 0, awaiting_review: 0, over_limit: 0, settled: 10 };
const slice = (groupBy: string, where: { axis: string; value: string }[] = []): MapSummary =>
  mapFromServer({
    by: "axis",
    blocks: 50,
    unavailable: [],
    notes: [],
    group_by: groupBy,
    axis: axes.find((a) => a.name === groupBy) as MapSummary["axis"],
    where,
    axes: axes as MapSummary["axes"],
    tiles: [
      {
        ref: { kind: "coordinate", id: "northsea" },
        value: "northsea",
        blocks: 40,
        translatable: 40,
        health,
      },
      {
        ref: { kind: "coordinate", id: "support" },
        value: "support",
        blocks: 10,
        translatable: 10,
        health,
      },
    ] as MapSummary["tiles"],
  });

const lenses: Record<string, object> = {
  terms: {
    lens: "terms",
    size: "blocks",
    group_by: "status",
    groups: [
      { value: "approved", tiles: 2, size: 30 },
      { value: "forbidden", tiles: 0, size: 0 },
    ],
    where: [],
    total: 2,
    files: 600,
    unavailable: ["suggestions: the venue keeps no context operations."],
    notes: [],
    tiles: [
      {
        ref: { kind: "concept", id: "term:vessel", label: "ship" },
        group: "approved",
        size: 20,
        shade: { breaks: 3 },
      },
      {
        ref: { kind: "concept", id: "term:berth", label: "berth" },
        group: "approved",
        size: 10,
        shade: { breaks: 0 },
      },
    ],
  },
  voices: {
    lens: "voices",
    size: "blocks",
    where: [],
    total: 1,
    files: 600,
    unavailable: [],
    notes: [],
    tiles: [
      {
        ref: { kind: "voice", id: "northsea" },
        size: 50,
        points: 3,
        shade: { findings: 0, failing_tone: 0, suggestions: 2 },
      },
    ],
  },
  people: {
    lens: "people",
    size: "decisions",
    group_by: "kind",
    groups: [
      { value: "person", tiles: 1, size: 54 },
      { value: "agent", tiles: 1, size: 4 },
    ],
    where: [],
    total: 2,
    files: 600,
    unavailable: [],
    notes: [],
    tiles: [
      {
        ref: { kind: "person", id: "u1", label: "Lena Lens" },
        group: "person",
        size: 54,
        shade: { waiting: 0, suggestions: 0 },
      },
      {
        ref: { kind: "person", id: "agent:drafter", label: "drafter" },
        group: "agent",
        size: 4,
        shade: { waiting: 0, suggestions: 1 },
      },
    ],
  },
  time: {
    lens: "time",
    size: "operations",
    period: "day",
    where: [],
    total: 2,
    files: 600,
    unavailable: ["push: a push is not placed on an axis; clear the filters to count pushes."],
    notes: [],
    tiles: [
      {
        ref: { kind: "period", id: "2026-12-06", label: "2026-12-06" },
        size: 0,
        shade: {},
        from: "2026-12-06T00:00:00Z",
        until: "2026-12-07T00:00:00Z",
      },
      {
        ref: { kind: "period", id: "2026-12-07", label: "2026-12-07" },
        size: 7,
        shade: {},
        kinds: { decision: 1, rule: 6 },
        from: "2026-12-07T00:00:00Z",
        until: "2026-12-08T00:00:00Z",
      },
    ],
  },
};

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
  mockParams = {};
  mockMap.mockImplementation(async (_s: unknown, q: { groupBy: string; where: [] }) =>
    slice(q.groupBy, q.where),
  );
  mockLens.mockImplementation(async (_s: unknown, q: { lens: string }) => lenses[q.lens]);
});

describe("reading a lens", () => {
  it("reads any earlier cached shape without throwing and keeps absent measures absent", () => {
    expect(readLens("old", "terms")).toBeUndefined();
    expect(readLens(null, "terms")).toBeUndefined();
    const read = readLens({ tiles: [{ ref: { kind: "concept", id: "c" } }, { nope: 1 }] }, "terms");
    expect(read?.tiles).toHaveLength(1);
    expect(read?.tiles[0].size).toBe(0);
    expect(read?.tiles[0].shade).toEqual({});
    expect(read?.size).toBe("blocks");
    expect(read?.unavailable).toEqual([]);
  });

  it("names a measure the server could not answer, and never reads it as zero", () => {
    const answer = { unavailable: ["rule, suggestion and check: no log", "push: none"] };
    for (const k of ["rule", "suggestion", "check", "push"])
      expect(unanswered(answer, k)).toBe(true);
    expect(unanswered(answer, "decision")).toBe(false);
    const tile = readLens(lenses.terms, "terms")!.tiles[1];
    expect(lensTone(tile, "terms")).toBe("settled");
    expect(lensTone({ ...tile, shade: {} }, "terms")).toBe("unanswered");
    expect(lensTone({ ...tile, shade: { breaks: 1 } }, "terms")).toBe("alert");
    expect(lensTone({ ...tile, shade: { suggestions: 1 } }, "voices")).toBe("attention");
  });

  it("groups tiles in the server's order and leaves empty groups out", () => {
    const groups = lensGroups(readLens(lenses.people, "people")!);
    expect(groups.map((g) => g.value)).toEqual(["person", "agent"]);
    expect(lensGroups(readLens(lenses.terms, "terms")!).map((g) => g.value)).toEqual(["approved"]);
  });

  it("reads a period's coordinates back from its route", () => {
    const coords = { product: "northsea", channel: "" };
    expect(readCoordinates(new URLSearchParams(coords).toString())).toEqual(coords);
    expect(readCoordinates(undefined)).toEqual({});
  });
});

describe("the lens chips", () => {
  it("draws the terms lens with its status groups and opens a term's page", async () => {
    await render(withTestProviders(<Explore />));
    await screen.findByTestId("explore-tile-northsea");
    await fireEvent.press(screen.getByTestId("explore-lens-terms"));
    await screen.findByTestId("explore-lens-terms-view");
    expect(mockLens).toHaveBeenLastCalledWith(expect.anything(), {
      lens: "terms",
      groupBy: "status",
      where: [],
    });
    expect(screen.getByTestId("explore-lens-terms")).toBeSelected();
    // The axis picker belongs to Places.
    expect(screen.queryByTestId("explore-axis-product")).toBeNull();
    expect(screen.getByText("Approved")).toBeTruthy();
    expect(screen.queryByText("Forbidden")).toBeNull();
    expect(screen.getByText("3 breaks · Suggestions: not available")).toBeTruthy();

    await fireEvent.press(screen.getByTestId("explore-lens-row-term:vessel"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "concept:term:vessel", label: "ship" },
    });
  });

  it("keeps the filters chosen on Places for every lens", async () => {
    await render(withTestProviders(<Explore />));
    await fireEvent.press(await settledTile("explore-tile-northsea"));
    await screen.findByText("Product: northsea");
    await fireEvent.press(screen.getByTestId("explore-lens-voices"));
    await screen.findByTestId("explore-lens-voices-view");
    expect(mockLens).toHaveBeenLastCalledWith(expect.anything(), {
      lens: "voices",
      groupBy: undefined,
      where: [{ axis: "product", value: "northsea" }],
    });
    expect(screen.getByText("Product: northsea")).toBeTruthy();
    expect(screen.getByText(/Governs 3 places/)).toBeTruthy();

    await fireEvent.press(screen.getByTestId("explore-lens-row-northsea"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "voice:northsea", label: "" },
    });
  });

  it("marks agents and tools in the people lens", async () => {
    await render(withTestProviders(<Explore />));
    await screen.findByTestId("explore-tile-northsea");
    await fireEvent.press(screen.getByTestId("explore-lens-people"));
    await screen.findByTestId("explore-lens-people-view");
    expect(mockLens).toHaveBeenLastCalledWith(expect.anything(), {
      lens: "people",
      groupBy: "kind",
      where: [],
    });
    expect(screen.getByText("Agent · 0 waiting · 1 suggestion")).toBeTruthy();
    expect(screen.getByText("54 decisions")).toBeTruthy();
  });

  it("draws the time strip and opens a period's feed narrowed by the filters", async () => {
    await render(withTestProviders(<Explore />));
    await fireEvent.press(await settledTile("explore-tile-northsea"));
    await fireEvent.press(screen.getByTestId("explore-lens-time"));
    await screen.findByTestId("explore-time-strip");
    expect(mockLens).toHaveBeenLastCalledWith(expect.anything(), {
      lens: "time",
      groupBy: undefined,
      where: [{ axis: "product", value: "northsea" }],
      period: "day",
      periods: 14,
    });
    // Pushes were not counted under a filter: the key says so rather than showing none.
    expect(screen.getByText("Pushes: not available")).toBeTruthy();

    await fireEvent.press(screen.getByTestId("explore-period-tile-2026-12-07"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/explore/[ws]/[project]/period",
      params: {
        ws: "ws",
        project: "p",
        since: "2026-12-07T00:00:00Z",
        until: "2026-12-08T00:00:00Z",
        label: "2026-12-07",
        coordinates: "product=northsea",
        wider: "",
      },
    });

    await fireEvent.press(screen.getByTestId("explore-period-week"));
    await waitFor(() =>
      expect(mockLens).toHaveBeenLastCalledWith(
        expect.anything(),
        expect.objectContaining({ period: "week", periods: 12 }),
      ),
    );
  });
});

describe("a period's feed", () => {
  it("asks the feed for the period at the filters' values", async () => {
    mockParams = {
      ws: "ws",
      project: "p",
      since: "2026-12-07T00:00:00Z",
      until: "2026-12-08T00:00:00Z",
      label: "2026-12-07",
      coordinates: "product=northsea",
      wider: "collection=app",
    };
    mockFeed.mockResolvedValue({ entries: [] });
    await render(withTestProviders(<PeriodScreen />));
    await screen.findByText("Nothing happened in this period");
    expect(mockFeed).toHaveBeenCalledWith("ws", "p", {
      since: "2026-12-07T00:00:00Z",
      until: "2026-12-08T00:00:00Z",
      coordinates: { product: "northsea" },
      limit: 50,
      cursor: undefined,
    });
    expect(screen.getByText("At product: northsea")).toBeTruthy();
    expect(screen.getByText("Not narrowed by collection: app")).toBeTruthy();
  });
});

describe("a voice profile's page", () => {
  it("lists the places it governs, its rules, findings, revisions and suggestions", async () => {
    mockParams = { ws: "ws", project: "p", ref: "voice:northsea" };
    mockNeighbours.mockResolvedValue(
      neighboursFromServer({
        subject: { ref: { kind: "voice", id: "northsea", label: "Northsea" }, weight: 28800 },
        shelves: [
          {
            relation: "governs",
            kind: "point",
            total: 1,
            items: [{ ref: { kind: "point", id: "northsea/app" }, weight: 1 }],
          },
          {
            relation: "rules",
            kind: "rule",
            total: 2,
            items: [
              {
                ref: { kind: "rule", id: "style.avoid[0]", label: "No exclamation marks" },
                text: "!",
                kind: "avoid",
                status: "fails",
              },
              {
                ref: { kind: "rule", id: "tone.formality", label: "Formality" },
                text: "formal",
                kind: "measure",
                status: "reports",
              },
            ],
          },
          {
            relation: "findings",
            kind: "document",
            total: 1,
            items: [
              { ref: { kind: "document", id: "app/en/home.json" }, weight: 4, status: "fails" },
            ],
          },
          { relation: "revisions", kind: "operation", total: 0, items: [] },
          {
            relation: "suggestions",
            kind: "operation",
            total: 1,
            items: [
              {
                ref: { kind: "operation", id: "op1", label: "Prefer berth" },
                text: "berth over dock",
                status: "suggested",
                actor: "drafter",
                at: "2026-12-07T10:00:00Z",
              },
            ],
          },
        ],
        notes: [],
        // A rule or an operation item is typed as a node reference, though it names neither.
      } as unknown as NeighboursAnswer),
    );
    await render(withTestProviders(<NodeScreen />));
    await screen.findByTestId("explore-voice-card");
    expect(screen.getAllByText("Northsea").length).toBeGreaterThan(0);
    expect(screen.getByText("28800")).toBeTruthy();
    expect(screen.getByText("No exclamation marks")).toBeTruthy();
    expect(screen.getByText("Fails")).toBeTruthy();
    expect(screen.getByText("Reports")).toBeTruthy();
    expect(screen.getByText("4 findings")).toBeTruthy();
    expect(screen.getByText("Not revised yet")).toBeTruthy();
    expect(screen.getByText("Prefer berth")).toBeTruthy();
    expect(screen.getByText(/drafter/)).toBeTruthy();

    await fireEvent.press(screen.getByTestId("explore-voice-finding"));
    expect(mockPush).toHaveBeenLastCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "document:app/en/home.json", label: "" },
    });
  });
});
