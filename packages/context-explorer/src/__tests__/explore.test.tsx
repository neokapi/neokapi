// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ExploreMap } from "../explore/ExploreMap";
import { FocusPage } from "../explore/FocusPage";
import { MapLegend, ProjectMap } from "../explore/ProjectMap";
import { EXPLORE_MAP, makeExploreSource } from "../stories/explore-fixtures";
import { SLICE_AXES, makeSliceSource, sliceFor } from "../stories/slice-fixtures";
import { placeFilters } from "../explore/DockedSlice";
import type { MapSlice } from "../types";
import { linkTo } from "../stories/fixtures";

describe("ProjectMap", () => {
  it("draws a tile per point with blocks, shaded by how it stands", () => {
    render(<ProjectMap summary={EXPLORE_MAP} current="kapimart/web" />);
    const tiles = screen.getAllByTestId("map-tile");
    expect(tiles).toHaveLength(4);
    const tone = (id: string) =>
      tiles.find((t) => t.getAttribute("title")?.startsWith(id))?.getAttribute("data-tone");
    expect(tone("kapimart/legal")).toBe("over_limit");
    expect(tone("kapimart/store")).toBe("stale");
    expect(tone("kapimart/web")).toBe("settled");
    const current = tiles.find((t) => t.getAttribute("aria-current") === "location");
    expect(current?.getAttribute("title")).toMatch(/^kapimart\/web/);
  });

  it("lists a point with no blocks below the tiles", () => {
    render(<ProjectMap summary={EXPLORE_MAP} />);
    expect(screen.getByText(/project default, no blocks/)).toBeInTheDocument();
  });

  it("leaves the lens chips to the map around it", () => {
    // The lens chips belong to ExploreMap, which draws them beside the axis
    // picker on a source that answers lenses (explore-lens.test.tsx).
    render(<ProjectMap summary={EXPLORE_MAP} />);
    expect(screen.queryByRole("group", { name: "Lens" })).toBeNull();
  });
});

describe("MapLegend", () => {
  const stale = "stale and awaiting_review: run `kapi up` first.";
  const overLimit = "over_limit: this project does not record a check per file.";

  it.each([
    [[], "Nothing stale, nothing over a limit", "Stale", "Over a limit in the last check"],
    [[overLimit], "Nothing stale", "Stale", "Over a limit (not measured yet)"],
    [[stale], "Nothing over a limit", "Stale (not measured yet)", "Over a limit in the last check"],
    [
      [stale, overLimit],
      "Not measured yet",
      "Stale (not measured yet)",
      "Over a limit (not measured yet)",
    ],
  ])("names only what was measured: %j", (unavailable, ...rows) => {
    render(<MapLegend unavailable={unavailable} />);
    expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual(rows);
  });
});

describe("ExploreMap with slices", () => {
  const tileOf = (value: string) =>
    screen.getAllByTestId("map-tile").find((t) => t.getAttribute("data-value") === value);

  it("groups by the coarsest axis that splits the project and offers every axis", async () => {
    const source = makeSliceSource();
    render(<ExploreMap source={source} project="KapiMart" onOpen={vi.fn()} />);
    await waitFor(() => expect(tileOf("kapimart")).toBeDefined());
    const picker = screen.getByRole("group", { name: "Group by" });
    const chips = within(picker).getAllByTestId("axis-chip");
    expect(chips.map((c) => c.getAttribute("data-axis"))).toEqual(SLICE_AXES.map((a) => a.name));
    expect(within(picker).getByRole("button", { name: /Brand/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    // A declared label wins over the default name.
    expect(within(picker).getByRole("button", { name: /Reader age/ })).toBeInTheDocument();
    expect(within(picker).getByRole("button", { name: /Collection/ })).toBeInTheDocument();
    expect(within(picker).getByRole("button", { name: /File/ })).toBeInTheDocument();
  });

  it("draws no tiles for the answer it only takes the axes from", async () => {
    const source = makeSliceSource();
    const answers: (() => void)[] = [];
    source.mapSlice = (req) => new Promise((resolve) => answers.push(() => resolve(sliceFor(req))));
    const { container } = render(
      <ExploreMap source={source} project="KapiMart" onOpen={vi.fn()} />,
    );
    const shapes = () => container.querySelectorAll("[data-slot='skeleton']").length;
    const answer = async (i: number) => {
      await waitFor(() => expect(answers).toHaveLength(i + 1));
      answers[i]();
    };
    expect(shapes()).toBeGreaterThan(0);

    await answer(0);
    // The axes are in their row. The map keeps its shape until its own answer is there.
    expect(await screen.findAllByTestId("axis-chip")).toHaveLength(SLICE_AXES.length);
    await waitFor(() => expect(answers).toHaveLength(2));
    expect(screen.queryAllByTestId("map-tile")).toHaveLength(0);
    expect(shapes()).toBeGreaterThan(0);

    await answer(1);
    await waitFor(() => expect(tileOf("kapimart")).toBeDefined());
    expect(shapes()).toBe(0);

    // From here on, the tiles stay until the next ones arrive.
    await userEvent.click(screen.getByRole("button", { name: /Channel/ }));
    await waitFor(() => expect(answers).toHaveLength(3));
    expect(tileOf("kapimart")).toBeDefined();
    expect(shapes()).toBe(0);
  });

  it("turns a tapped tile into a chip, regroups, and removes the chip again", async () => {
    const source = makeSliceSource();
    const onSlice = vi.fn();
    render(<ExploreMap source={source} project="KapiMart" onOpen={vi.fn()} onSlice={onSlice} />);
    await waitFor(() => expect(tileOf("kapimart")).toBeDefined());
    await userEvent.click(tileOf("kapimart")!);
    expect(onSlice).toHaveBeenLastCalledWith({
      groupBy: "channel",
      where: [{ axis: "brand", value: "kapimart" }],
    });
    await waitFor(() => expect(tileOf("store")).toBeDefined());
    const trail = screen.getByRole("navigation", { name: "Trail" });
    expect(within(trail).getByText("KapiMart")).toBeInTheDocument();
    expect(within(trail).getByTestId("slice-chip")).toHaveTextContent("Brand: kapimart");
    expect(source.asked.at(-1)).toEqual({
      groupBy: "channel",
      where: [{ axis: "brand", value: "kapimart" }],
    });

    await userEvent.click(within(trail).getByRole("button", { name: "Remove Brand: kapimart" }));
    expect(onSlice).toHaveBeenLastCalledWith({ groupBy: "channel", where: [] });
    expect(within(trail).queryByTestId("slice-chip")).toBeNull();
  });

  it("warns with a note, and keeps how a number is counted to the legend", async () => {
    const source = makeSliceSource();
    const read = source.mapSlice!;
    source.mapSlice = async (slice) => ({
      ...(await read(slice)),
      measures: ["over_limit counts the blocks over a limit."],
      notes: ["No file matches every filter."],
    });
    render(<ExploreMap source={source} project="KapiMart" onOpen={vi.fn()} />);
    await waitFor(() =>
      expect(screen.getByTestId("context-notes")).toHaveTextContent(
        /^No file matches every filter\.$/,
      ),
    );
    expect(screen.queryByText(/over_limit/)).toBeNull();
  });

  it("filters by Not set: the tile keeps the files on no value of the axis", async () => {
    const source = makeSliceSource();
    const onSlice = vi.fn();
    render(
      <ExploreMap
        source={source}
        project="KapiMart"
        slice={{ groupBy: "channel", where: [] }}
        onOpen={vi.fn()}
        onSlice={onSlice}
      />,
    );
    await waitFor(() => expect(tileOf("")).toBeDefined());
    expect(tileOf("")).toHaveAttribute("title", expect.stringMatching(/^Not set/));
    expect(tileOf("")).toBeEnabled();
    await userEvent.click(tileOf("")!);
    const where = [{ axis: "channel", value: "" }];
    expect(onSlice).toHaveBeenLastCalledWith(expect.objectContaining({ where }));
    await waitFor(() => expect(source.asked.at(-1)).toEqual(expect.objectContaining({ where })));
    const trail = screen.getByRole("navigation", { name: "Trail" });
    expect(within(trail).getByTestId("slice-chip")).toHaveTextContent("Channel: Not set");
  });

  it("names a Not set filter a link carried", async () => {
    render(
      <ExploreMap
        source={makeSliceSource()}
        project="KapiMart"
        slice={{ groupBy: "file", where: [{ axis: "market", value: "" }] }}
        onOpen={vi.fn()}
      />,
    );
    const trail = screen.getByRole("navigation", { name: "Trail" });
    expect(within(trail).getByTestId("slice-chip")).toHaveTextContent("Market: Not set");
  });

  it("opens the page of a file tile", async () => {
    const onOpen = vi.fn();
    const onSlice = vi.fn();
    render(
      <ExploreMap
        source={makeSliceSource()}
        project="KapiMart"
        slice={{ groupBy: "file", where: [{ axis: "brand", value: "bowmart" }] }}
        onOpen={onOpen}
        onSlice={onSlice}
      />,
    );
    const deck = "marketing/en/onboarding-deck.pptx";
    await waitFor(() => expect(tileOf(deck)).toBeDefined());
    await userEvent.click(tileOf(deck)!);
    expect(onOpen).toHaveBeenCalledWith({ kind: "document", id: deck });
    expect(onSlice).not.toHaveBeenCalled();
  });

  it("draws an ordered axis as steps, a range as bands and places on a map with their containment", async () => {
    const { rerender } = render(
      <ExploreMap
        source={makeSliceSource()}
        project="KapiMart"
        slice={{ groupBy: "lifecycle", where: [] }}
        onOpen={vi.fn()}
      />,
    );
    const steps = await screen.findByTestId("slice-sequence");
    expect(
      within(steps)
        .getAllByTestId("map-tile")
        .map((t) => t.getAttribute("data-value")),
    ).toEqual(["preview", "current"]);

    rerender(
      <ExploreMap
        source={makeSliceSource()}
        project="KapiMart"
        slice={{ groupBy: "age", where: [] }}
        onOpen={vi.fn()}
      />,
    );
    const bands = await screen.findByTestId("slice-bands");
    expect(within(bands).getByText("13 to 17 years")).toBeInTheDocument();
    expect(within(bands).getByText("18 years and over")).toBeInTheDocument();

    rerender(
      <ExploreMap
        source={makeSliceSource()}
        project="KapiMart"
        slice={{ groupBy: "market", where: [] }}
        onOpen={vi.fn()}
      />,
    );
    const geo = await screen.findByTestId("slice-geo");
    const places = within(geo).getByRole("list", { name: "Places" });
    expect(
      within(places)
        .getAllByTestId("map-tile")
        .map((t) => t.getAttribute("data-value")),
    ).toEqual(["world", "nordics", "no", "oslo", "grunerlokka", "de"]);
  });

  it("lists the slice's tiles that need a look", async () => {
    render(<ExploreMap source={makeSliceSource()} project="KapiMart" onOpen={vi.fn()} />);
    const look = await screen.findByTestId("needs-a-look");
    expect(
      within(look)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual([
      expect.stringMatching(/^bowmart.*2 over a limit/),
      expect.stringMatching(/^kapimart.*6 stale/),
    ]);
  });
});

describe("ExploreMap", () => {
  it("zooms into a point, then opens a file", async () => {
    const onOpen = vi.fn();
    const onZoom = vi.fn();
    render(
      <ExploreMap
        source={makeExploreSource()}
        project="KapiMart"
        onOpen={onOpen}
        onZoom={onZoom}
      />,
    );
    const web = screen
      .getAllByTestId("map-tile")
      .find((t) => t.getAttribute("title")?.startsWith("kapimart/web"))!;
    await userEvent.click(web);
    expect(onZoom).toHaveBeenCalledWith("kapimart/web");
    const faq = await waitFor(() => {
      const tile = screen
        .getAllByTestId("map-tile")
        .find((t) => t.getAttribute("title")?.startsWith("web/en/faq.md"));
      expect(tile).toBeDefined();
      return tile!;
    });
    await userEvent.click(faq);
    expect(onOpen).toHaveBeenCalledWith({ kind: "document", id: "web/en/faq.md" });
  });
});

describe("FocusPage", () => {
  const scope = { project: "kapimart" };

  it("shows a block's shelves and opens a row's page", async () => {
    const onOpen = vi.fn();
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={{ kind: "block", id: "faq" }}
        project="KapiMart"
        scope={scope}
        onOpen={onOpen}
      />,
    );
    await screen.findByText("Frequently Asked Questions", { selector: "h2" });
    const relations = screen.getAllByTestId("shelf").map((s) => s.getAttribute("data-relation"));
    expect(relations).toEqual(
      expect.arrayContaining(["uses_term", "same_document", "blessed_by", "sits_at"]),
    );
    const terms = screen
      .getAllByTestId("shelf")
      .find((s) => s.getAttribute("data-relation") === "uses_term")!;
    await userEvent.click(within(terms).getByText("cart"));
    expect(onOpen).toHaveBeenCalledWith({ kind: "concept", id: "km-001", label: "cart" });
  });

  it("switches More like this between its modes", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={{ kind: "block", id: "faq" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    await screen.findByText("More like this");
    expect(screen.getByRole("button", { name: "Same place and kind" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await userEvent.click(screen.getByRole("button", { name: "Similar wording" }));
    expect(await screen.findByText("Questions")).toBeInTheDocument();
  });

  it("climbs the trail to the block's point and file", async () => {
    const onOpen = vi.fn();
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={{ kind: "block", id: "faq" }}
        project="KapiMart"
        scope={scope}
        onOpen={onOpen}
      />,
    );
    const trail = await screen.findByRole("navigation", { name: "Trail" });
    await waitFor(() => expect(within(trail).getByText("faq.md")).toBeInTheDocument());
    await userEvent.click(within(trail).getByText("faq.md"));
    expect(onOpen).toHaveBeenCalledWith({ kind: "document", id: "web/en/faq.md" });
    await userEvent.click(within(trail).getByText("KapiMart"));
    expect(onOpen).toHaveBeenLastCalledWith(undefined);
  });

  it("shows where a term is used and the uses that break it", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={{ kind: "concept", id: "km-100" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    expect(await screen.findAllByTestId("usage-bar")).toHaveLength(2);
    expect(await screen.findByText(/Point the client at prod/)).toBeInTheDocument();
    expect(screen.queryByText(/Production keys start/)).not.toBeInTheDocument();
  });

  it("lays out a point's files and kinds", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={{ kind: "point", id: "kapimart/web" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    expect(await screen.findByText("faq.md")).toBeInTheDocument();
    expect(screen.getByText("table-cell")).toBeInTheDocument();
  });

  it("is the project map when no node is chosen", async () => {
    const onOpen = vi.fn();
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        project="KapiMart"
        scope={scope}
        onOpen={onOpen}
      />,
    );
    const tiles = await screen.findAllByTestId("map-tile");
    await userEvent.click(tiles[0]!);
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ kind: "point" }));
  });

  it("docks the slice the Map view stood at and outlines where the node sits", async () => {
    const base = makeSliceSource();
    const asked: MapSlice[] = [];
    const source = {
      ...base,
      // The block's own file sits at kapimart.
      mapSlice: (req: MapSlice) => {
        asked.push(req);
        const all = sliceFor(req);
        return req.where?.some((f) => f.axis === "file")
          ? { ...all, tiles: all.tiles.filter((tile) => tile.value === "kapimart") }
          : all;
      },
    };
    const onSlice = vi.fn();
    render(
      <FocusPage
        link={linkTo}
        source={source}
        node={{ kind: "block", id: "faq" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
        slice={{ groupBy: "brand", where: [{ axis: "market", value: "" }] }}
        onSlice={onSlice}
      />,
    );
    const docked = await screen.findByTestId("docked-slice");
    await waitFor(() =>
      expect(
        within(docked)
          .getAllByTestId("map-tile")
          .find((tile) => tile.getAttribute("aria-current") === "location")
          ?.getAttribute("data-value"),
      ).toBe("kapimart"),
    );
    expect(docked).toHaveTextContent("By Brand · Market: Not set");
    expect(asked).toContainEqual({ groupBy: "brand", where: [{ axis: "market", value: "" }] });
    expect(asked).toContainEqual({
      groupBy: "brand",
      where: [{ axis: "file", value: "web/en/faq.md" }],
    });
    const other = within(docked)
      .getAllByTestId("map-tile")
      .find((tile) => tile.getAttribute("data-value") === "bowmart")!;
    await userEvent.click(other);
    expect(onSlice).toHaveBeenCalledWith({
      groupBy: undefined,
      where: [
        { axis: "market", value: "" },
        { axis: "brand", value: "bowmart" },
      ],
    });
  });

  it("finds a point's place by its product and channel", () => {
    expect(placeFilters({ kind: "point", id: "kapimart/web" }, undefined)).toEqual([
      { axis: "product", value: "kapimart" },
      { axis: "channel", value: "web" },
    ]);
    expect(placeFilters({ kind: "point", id: "" }, undefined)).toEqual([
      { axis: "product", value: "" },
      { axis: "channel", value: "" },
    ]);
    expect(placeFilters({ kind: "concept", id: "km-1" }, undefined)).toBeUndefined();
  });

  it("is the sliced map when no node is chosen on a source that slices", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeSliceSource()}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
        slice={{ groupBy: "brand", where: [] }}
      />,
    );
    expect(await screen.findByRole("group", { name: "Group by" })).toBeInTheDocument();
  });

  it("says when a node does not load", async () => {
    render(
      <FocusPage
        link={linkTo}
        source={makeExploreSource()}
        node={{ kind: "block", id: "missing" }}
        project="KapiMart"
        scope={scope}
        onOpen={() => {}}
      />,
    );
    expect(await screen.findByText(/no such node/)).toBeInTheDocument();
  });
});
