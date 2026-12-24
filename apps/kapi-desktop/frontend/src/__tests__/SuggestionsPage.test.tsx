import { render, screen } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, it, expect, vi } from "vite-plus/test";
import { SuggestionsPage } from "../components/SuggestionsPage";
import { decideRowKey } from "@neokapi/project-screens";
import { api } from "../hooks/useApi";
import { CONTEXT_DIGEST, EMPTY_DIGEST } from "../stories/fixtures/contextDigest";
import { DECIDE_IDS, DECIDE_VIEW, DISAGREEMENT } from "@neokapi/project-screens/fixtures";
import type { MapSuggestionRow } from "../types/api";

const QUICKCAST = DECIDE_IDS.quickcast;

/** The question the page has selected, by its suggestion's id. */
async function selectedId(): Promise<string | null | undefined> {
  const list = await screen.findByRole("listbox", { name: "Suggestions to decide" });
  return list.querySelector('[role="option"][aria-selected="true"]')?.getAttribute("data-id");
}

/** A row of the Overview for one suggestion, as OverviewSummary sends it. */
function mapRow(group: MapSuggestionRow["group"], id: string): MapSuggestionRow {
  const item = { ...CONTEXT_DIGEST.suggested[0].groups[0].items[0], id };
  return { group, item, blocks: 1, files: 1 };
}

describe("Review → Suggestions", () => {
  beforeEach(() => {
    vi.spyOn(api, "rulesDecideView").mockResolvedValue(DECIDE_VIEW);
    vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
  });
  afterEach(() => vi.restoreAllMocks());

  it("opens on the suggestion a row of the Overview names", async () => {
    render(
      <SuggestionsPage
        tabID="t1"
        row={decideRowKey(mapRow("suggested", QUICKCAST))}
        onNavigate={vi.fn()}
      />,
    );
    expect(await selectedId()).toBe(QUICKCAST);
  });

  it("opens a disagreement the Overview lists by its first side on its question", async () => {
    const side = DISAGREEMENT.options[1].id!;
    render(
      <SuggestionsPage
        tabID="t1"
        row={decideRowKey(mapRow("conflict", side))}
        onNavigate={vi.fn()}
      />,
    );
    expect(await selectedId()).toBe(DISAGREEMENT.options[0].id);
  });

  it("opens on the first question when no row is named", async () => {
    render(<SuggestionsPage tabID="t1" onNavigate={vi.fn()} />);
    expect(await selectedId()).toBe(DECIDE_VIEW.decisions[0].options[0].id);
  });

  it("reads the digest where no folder is here, which has no files to count uses in", async () => {
    vi.spyOn(api, "projectContextDigest").mockResolvedValue(CONTEXT_DIGEST);
    render(<SuggestionsPage tabID="t1" contextOnly onNavigate={vi.fn()} />);
    expect(screen.getByRole("heading", { name: "Suggestions" })).toBeInTheDocument();
    expect(await screen.findByRole("listbox", { name: "Suggestions" })).toBeInTheDocument();
    expect(api.rulesDecideView).not.toHaveBeenCalled();
  });

  it("leads to the assistants from an empty digest", async () => {
    vi.spyOn(api, "projectContextDigest").mockResolvedValue(EMPTY_DIGEST);
    const onNavigate = vi.fn();
    render(<SuggestionsPage tabID="t1" contextOnly onNavigate={onNavigate} />);
    await userEvent.click(await screen.findByRole("button", { name: "Connect an assistant" }));
    expect(onNavigate).toHaveBeenCalledWith("settings:assistants");
  });
});
