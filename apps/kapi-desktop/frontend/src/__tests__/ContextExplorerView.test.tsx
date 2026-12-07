// @vitest-environment jsdom
import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { render, screen, waitFor, within } from "./testUtils";
import { cleanup } from "@testing-library/react";
import { ContextExplorerView } from "../components/ContextExplorerView";
import {
  createLocalContextSource,
  type ContextBackend,
  type MapRequest,
} from "../lib/localContextSource";
import userEvent from "@testing-library/user-event";
import type { MapAxis, MapSummary, MapTile } from "@neokapi/context-explorer";

const tile = (
  value: string,
  blocks: number,
  kind: "coordinate" | "document" = "coordinate",
): MapTile => ({
  ref: { kind, id: value },
  // The server leaves the empty value of the Not set tile out of the JSON.
  ...(value ? { value } : {}),
  blocks,
  translatable: blocks,
  files: 1,
  health: {},
});

const axes: MapAxis[] = [
  { name: "brand", kind: "category", values: 1 },
  { name: "channel", kind: "category", values: 2 },
  { name: "collection", kind: "structure", values: 2 },
  { name: "file", kind: "structure", values: 2 },
];

/** The host's map summary for the project: by channel, by file, or within a filter. */
function mapAnswer(req: MapRequest): MapSummary {
  const group = req.group_by ?? "collection";
  const tiles =
    group === "file"
      ? [tile("docs/help/billing.json", 2, "document"), tile("app/en.json", 1, "document")]
      : [tile("docs", 2), tile("", 1)];
  return {
    by: "axis",
    group_by: group,
    axis: axes.find((a) => a.name === group),
    axes,
    where: req.where?.map((w) => ({ axis: w.split("=")[0], value: w.split("=")[1] })),
    tiles,
    blocks: 3,
    files: 2,
    unavailable: [],
    notes: [],
  };
}

afterEach(cleanup);

function backend(): ContextBackend {
  return {
    at: vi.fn().mockResolvedValue({
      point: { profile: "support", channel: "docs", default: false },
      scope: "project",
      voice: { name: "Support" },
      terms: [],
      profiles: [],
      notes: [],
    }),
    governs: vi.fn().mockResolvedValue({
      point: { profile: "support", channel: "docs", collection: "Docs", default: false },
      voice: { name: "Support", field: "profiles.support.voice" },
      concepts: [
        {
          id: "c-signin",
          terms: [{ text: "sign in", locale: "en-US", status: "preferred" }],
        },
      ],
      concepts_total: 1,
      profiles: [],
      notes: [],
    }),
    lives: vi.fn().mockResolvedValue({
      point: { collection: "Docs", default: false },
      collections: [],
      coverage: [{ locale: "nb-NO", units: 2, covered: 1 }],
      items: [],
      items_total: 0,
      notes: [],
    }),
    relates: vi.fn().mockResolvedValue({
      subject: "sign in",
      reach: "project",
      occurrences: [],
      occurrences_total: 0,
      blessings: [],
      notes: [],
    }),
    search: vi
      .fn()
      .mockResolvedValue({ answer: { query: "", scope: "project", notes: [] }, content: [] }),
    options: vi.fn().mockResolvedValue([{ value: "Docs" }]),
    map: vi.fn(async (_tab: string, req: MapRequest) => mapAnswer(req)),
  };
}

describe("ContextExplorerView", () => {
  it("pins the project and stream to the open tab", async () => {
    render(
      <ContextExplorerView
        tabID="tab-1"
        projectName="Northsea"
        source={createLocalContextSource("tab-1", backend())}
      />,
    );

    const ladder = screen.getByTestId("context-ladder");
    expect(within(ladder).getByText("Northsea")).toBeInTheDocument();
    // A pinned rung reads but does not move. (The map's trail names the
    // project too, as the button that clears the slice.)
    expect(within(ladder).queryByRole("button", { name: "Northsea" })).not.toBeInTheDocument();

    const bar = screen.getByTestId("scope-filter-bar");
    expect(within(bar).queryByLabelText("Project")).not.toBeInTheDocument();
    await waitFor(() => expect(within(bar).getByLabelText("Collection")).toBeInTheDocument());
  });

  it("draws the project map through the host and filters by a tapped Not set tile", async () => {
    const be = backend();
    render(
      <ContextExplorerView
        tabID="tab-1"
        projectName="Northsea"
        source={createLocalContextSource("tab-1", be)}
      />,
    );
    const map = await screen.findByTestId("explore-map");
    await waitFor(() =>
      expect(be.map).toHaveBeenLastCalledWith("tab-1", { group_by: "channel", where: [] }),
    );
    const notSet = await waitFor(() => {
      const found = within(map)
        .getAllByTestId("map-tile")
        .find((t) => t.getAttribute("data-value") === "");
      expect(found).toBeDefined();
      return found!;
    });
    await userEvent.click(notSet);
    await waitFor(() =>
      expect(be.map).toHaveBeenCalledWith(
        "tab-1",
        expect.objectContaining({ where: ["channel="] }),
      ),
    );
    expect(within(map).getByTestId("slice-chip")).toHaveTextContent("Channel: Not set");
  });

  it("moves the panes to a file opened from the map", async () => {
    const be = backend();
    render(
      <ContextExplorerView
        tabID="tab-1"
        projectName="Northsea"
        source={createLocalContextSource("tab-1", be)}
      />,
    );
    const map = await screen.findByTestId("explore-map");
    await userEvent.click(within(map).getByRole("button", { name: /^File/ }));
    const file = await waitFor(() => {
      const found = within(map)
        .getAllByTestId("map-tile")
        .find((t) => t.getAttribute("data-value") === "app/en.json");
      expect(found).toBeDefined();
      return found!;
    });
    await userEvent.click(file);
    await waitFor(() => expect(be.at).toHaveBeenCalledWith("tab-1", "app/en.json", "", 25));
  });

  it("renders the three panes over the project's own answer", async () => {
    render(
      <ContextExplorerView
        tabID="tab-1"
        projectName="Northsea"
        source={createLocalContextSource("tab-1", backend())}
      />,
    );

    await waitFor(() => expect(screen.getByTestId("governs-voice")).toHaveTextContent("Support"));
    expect(screen.getByTestId("governs-profile")).toHaveTextContent("support");
    await waitFor(() => expect(screen.getByTestId("lives-coverage")).toHaveTextContent("50%"));
    expect(screen.getByTestId("relates-pane")).toHaveAttribute("data-reach", "project");
  });

  it("stands on the stream the project names, not a literal", () => {
    render(
      <ContextExplorerView
        tabID="tab-1"
        projectName="Northsea"
        stream="release-2"
        source={createLocalContextSource("tab-1", backend())}
      />,
    );
    const bar = screen.getByTestId("scope-filter-bar");
    expect(within(bar).getByText("release-2")).toBeInTheDocument();
    expect(within(bar).queryByText("main")).not.toBeInTheDocument();
  });

  it("says which finding pinned it, and stands at that point", () => {
    render(
      <ContextExplorerView
        tabID="tab-1"
        projectName="Northsea"
        stream="main"
        pin={{ coordinate: "support/docs", collection: "Docs", rule: "log in" }}
        source={createLocalContextSource("tab-1", backend())}
      />,
    );
    const strip = screen.getByTestId("explorer-pin");
    expect(strip).toHaveTextContent("log in");
    expect(strip).toHaveTextContent("support/docs");
  });

  it("shows no pin strip when the reader arrived on their own", () => {
    render(
      <ContextExplorerView
        tabID="tab-1"
        projectName="Northsea"
        stream="main"
        source={createLocalContextSource("tab-1", backend())}
      />,
    );
    expect(screen.queryByTestId("explorer-pin")).not.toBeInTheDocument();
  });
});
