// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ExploreMap } from "../explore/ExploreMap";
import { FocusPage } from "../explore/FocusPage";
import { ProjectMap } from "../explore/ProjectMap";
import { EXPLORE_MAP, makeExploreSource } from "../stories/explore-fixtures";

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

  it("offers Places and draws the lenses not built yet disabled", () => {
    render(<ProjectMap summary={EXPLORE_MAP} />);
    expect(screen.getByRole("button", { name: "Places" })).toBeEnabled();
    for (const lens of ["Terms", "Voices", "People", "Time"]) {
      expect(screen.getByRole("button", { name: lens })).toBeDisabled();
    }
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
      <FocusPage source={makeExploreSource()} project="KapiMart" scope={scope} onOpen={onOpen} />,
    );
    const tiles = await screen.findAllByTestId("map-tile");
    await userEvent.click(tiles[0]!);
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ kind: "point" }));
  });

  it("says when a node does not load", async () => {
    render(
      <FocusPage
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
