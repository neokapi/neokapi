// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ExploreMap } from "../explore/ExploreMap";
import { FocusPage } from "../explore/FocusPage";
import { LensLegend, LensMap, TimeStrip } from "../explore/LensViews";
import {
  lensGroups,
  lensTone,
  measureOf,
  parseLens,
  periodLink,
  unavailableReason,
} from "../explore/lens";
import {
  PEOPLE_LENS,
  TERMS_LENS,
  VOICES_LENS,
  VOICES_LENS_UNANSWERED,
  makeLensSource,
  timeLens,
} from "../stories/lens-fixtures";
import { SLICE_AXES } from "../stories/slice-fixtures";
import { linkTo } from "../stories/fixtures";

describe("lens model", () => {
  it("reads which measures a venue could not answer", () => {
    const u = [
      "findings and failing_tone: no check per file.",
      "rule, suggestion and check: no log.",
    ];
    expect(unavailableReason(u, "findings")).toBe("no check per file.");
    expect(unavailableReason(u, "failing_tone")).toBe("no check per file.");
    expect(unavailableReason(u, "suggestion")).toBe("no log.");
    expect(unavailableReason(u, "check")).toBe("no log.");
    expect(unavailableReason(u, "suggestions")).toBeUndefined();
    expect(unavailableReason(u, "decision")).toBeUndefined();
  });

  it("keeps an unanswered measure apart from zero", () => {
    expect(measureOf({ shade: { breaks: 0 } }, "breaks")).toBe(0);
    expect(measureOf({ shade: {} }, "breaks")).toBeUndefined();
  });

  it("shades breaks and failing tone as alerts, the rest as attention", () => {
    expect(lensTone("terms", TERMS_LENS.tiles[0]!)).toBe("alert");
    expect(lensTone("terms", TERMS_LENS.tiles[1]!)).toBe("attention");
    expect(lensTone("terms", TERMS_LENS.tiles[2]!)).toBe("settled");
    expect(lensTone("voices", VOICES_LENS.tiles[0]!)).toBe("alert");
    expect(lensTone("voices", VOICES_LENS.tiles[1]!)).toBe("attention");
    expect(lensTone("voices", VOICES_LENS.tiles[2]!)).toBe("empty");
    expect(lensTone("people", PEOPLE_LENS.tiles[0]!)).toBe("attention");
    expect(lensTone("people", { size: 3, shade: {} })).toBe("settled");
  });

  it("orders the groups as the lens lists them", () => {
    expect(lensGroups(TERMS_LENS).map((g) => g.value)).toEqual([
      "approved",
      "forbidden",
      "never_translate",
    ]);
    expect(lensGroups(PEOPLE_LENS).map((g) => g.value)).toEqual(["person", "agent", "tool"]);
    expect(lensGroups(VOICES_LENS)).toHaveLength(1);
  });

  it("links a period to the feed with the slice's category filters only", () => {
    const tile = timeLens().tiles[0]!;
    const link = periodLink(
      tile,
      [
        { axis: "brand", value: "kapimart" },
        { axis: "channel", value: "" },
        { axis: "collection", value: "web" },
        { axis: "age", value: "13-17" },
      ],
      SLICE_AXES,
    );
    expect(link).toEqual({
      since: tile.from,
      until: tile.until,
      coordinates: { brand: "kapimart" },
    });
  });

  it("reads a lens from a link, places for anything else", () => {
    expect(parseLens("terms")).toBe("terms");
    expect(parseLens("bogus")).toBe("places");
    expect(parseLens(undefined)).toBe("places");
  });
});

describe("LensMap", () => {
  it("draws a group per term status, each tile shaded by breaks and suggestions", () => {
    render(<LensMap summary={TERMS_LENS} onOpen={vi.fn()} />);
    const groups = screen.getAllByTestId("lens-group");
    expect(groups.map((g) => g.getAttribute("data-group"))).toEqual([
      "approved",
      "forbidden",
      "never_translate",
    ]);
    const checkout = screen
      .getAllByTestId("lens-tile")
      .find((t) => t.getAttribute("data-id") === "c-checkout")!;
    expect(checkout).toHaveAttribute("data-tone", "alert");
    expect(checkout).toHaveTextContent("1,200 blocks");
    expect(checkout).toHaveTextContent("18 breaks");
  });

  it("draws agents and tools with a tool marker, and names a person the workspace does not list", () => {
    render(<LensMap summary={PEOPLE_LENS} onOpen={vi.fn()} />);
    const agents = within(screen.getByRole("region", { name: "Agents" }));
    expect(agents.getByTestId("tool-marker")).toBeInTheDocument();
    const people = within(screen.getByRole("region", { name: "People" }));
    expect(people.queryByTestId("tool-marker")).toBeNull();
    expect(screen.getByText(/Unknown person/)).toBeInTheDocument();
  });

  it("says a measure is not answered, never zero", () => {
    render(
      <>
        <LensMap summary={VOICES_LENS_UNANSWERED} />
        <LensLegend summary={VOICES_LENS_UNANSWERED} />
      </>,
    );
    const tile = screen
      .getAllByTestId("lens-tile")
      .find((t) => t.getAttribute("data-id") === "kapimart")!;
    expect(tile.getAttribute("title")).toContain("Findings (not available)");
    expect(tile.getAttribute("title")).not.toContain("0 findings");
    expect(tile).not.toHaveTextContent(/finding/);
    const legend = screen
      .getAllByTestId("lens-legend-item")
      .find((l) => l.getAttribute("data-measure") === "findings")!;
    expect(legend).toHaveAttribute("data-answered", "false");
    expect(legend).toHaveTextContent("Findings (not available)");
  });
});

describe("TimeStrip", () => {
  it("draws a column per period, stacked by kind, and opens one", async () => {
    const onOpen = vi.fn();
    const summary = timeLens();
    render(<TimeStrip summary={summary} onOpen={onOpen} />);
    const cols = screen.getAllByTestId("period-tile");
    expect(cols).toHaveLength(14);
    const busiest = summary.tiles.reduce((a, b) => (b.size > a.size ? b : a));
    const col = cols.find((c) => c.getAttribute("data-id") === busiest.ref.id)!;
    expect(col.querySelectorAll("[data-kind]").length).toBeGreaterThan(1);
    await userEvent.click(col);
    expect(onOpen).toHaveBeenCalledWith(busiest);
  });
});

describe("ExploreMap lenses", () => {
  const tileOf = (value: string) =>
    screen.getAllByTestId("map-tile").find((t) => t.getAttribute("data-value") === value);

  it("draws no lens chips on a source that answers no lenses", async () => {
    const source = makeLensSource();
    delete (source as { lens?: unknown }).lens;
    render(<ExploreMap source={source} project="KapiMart" onOpen={vi.fn()} />);
    await waitFor(() => expect(tileOf("kapimart")).toBeDefined());
    expect(screen.queryByRole("group", { name: "Lens" })).toBeNull();
  });

  it("offers the lenses beside the axis picker and keeps the filters across them", async () => {
    const source = makeLensSource();
    const onSlice = vi.fn();
    const onOpen = vi.fn();
    render(<ExploreMap source={source} project="KapiMart" onOpen={onOpen} onSlice={onSlice} />);
    await waitFor(() => expect(tileOf("kapimart")).toBeDefined());
    const lenses = screen.getByRole("group", { name: "Lens" });
    expect(
      within(lenses)
        .getAllByTestId("lens-chip")
        .map((c) => c.textContent),
    ).toEqual(["Places", "Terms", "Voices", "People", "Time"]);
    expect(within(lenses).getByRole("button", { name: "Places" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );

    await userEvent.click(tileOf("kapimart")!);
    await userEvent.click(within(lenses).getByRole("button", { name: "Terms" }));
    expect(onSlice).toHaveBeenLastCalledWith(
      expect.objectContaining({ lens: "terms", where: [{ axis: "brand", value: "kapimart" }] }),
    );
    await waitFor(() => expect(screen.getByTestId("lens-body")).toBeInTheDocument());
    expect(source.lensAsked.at(-1)).toEqual({
      lens: "terms",
      groupBy: "status",
      where: [{ axis: "brand", value: "kapimart" }],
      period: undefined,
    });
    // The filter trail stays; the axis picker is the places lens's own.
    expect(screen.getByTestId("slice-chip")).toHaveTextContent("Brand: kapimart");
    expect(screen.queryByRole("group", { name: "Group by" })).toBeNull();

    const tile = screen
      .getAllByTestId("lens-tile")
      .find((t) => t.getAttribute("data-id") === "c-basket")!;
    await userEvent.click(tile);
    expect(onOpen).toHaveBeenCalledWith({ kind: "concept", id: "c-basket", label: "basket" });
  });

  it("opens at the lens a link carried and asks people by kind", async () => {
    const source = makeLensSource();
    render(
      <ExploreMap
        source={source}
        project="KapiMart"
        slice={{ where: [], lens: "people" }}
        onOpen={vi.fn()}
      />,
    );
    await waitFor(() =>
      expect(screen.getByTestId("lens-body")).toHaveAttribute("data-lens", "people"),
    );
    expect(source.lensAsked.at(-1)?.groupBy).toBe("kind");
  });

  it("opens the feed for a period, narrowed by the filters", async () => {
    const source = makeLensSource();
    const onOpenPeriod = vi.fn();
    render(
      <ExploreMap
        source={source}
        project="KapiMart"
        slice={{ where: [{ axis: "brand", value: "kapimart" }], lens: "time", period: "week" }}
        onOpen={vi.fn()}
        onOpenPeriod={onOpenPeriod}
      />,
    );
    await waitFor(() => expect(screen.getAllByTestId("period-tile")).toHaveLength(12));
    expect(source.lensAsked.at(-1)?.period).toBe("week");
    await userEvent.click(screen.getAllByTestId("period-tile")[0]!);
    expect(onOpenPeriod).toHaveBeenCalledWith(
      expect.objectContaining({ coordinates: { brand: "kapimart" } }),
    );
  });
});

describe("VoiceFocus", () => {
  it("opens a voice's page with its places, rules by whether they fail, findings and operations", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeLensSource()}
        node={{ kind: "voice", id: "kapimart" }}
        project="KapiMart"
        scope={{}}
        onOpen={vi.fn()}
      />,
    );
    await waitFor(() => expect(screen.getByTestId("voice-focus")).toBeInTheDocument());
    const groups = screen.getAllByTestId("rule-group");
    expect(groups.map((g) => g.getAttribute("data-fails"))).toEqual(["true", "false"]);
    expect(within(groups[0]!).getAllByTestId("voice-rule")).toHaveLength(2);
    expect(screen.getAllByTestId("voice-finding")).toHaveLength(2);
    expect(within(screen.getByTestId("voice-suggestions")).getByText("Claude")).toBeInTheDocument();
    expect(within(screen.getByTestId("voice-revisions")).getByText("Ana Lima")).toBeInTheDocument();
    expect(
      screen.getAllByTestId("shelf").find((s) => s.getAttribute("data-relation") === "governs"),
    ).toBeDefined();
  });
});
