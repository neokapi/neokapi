import { act, fireEvent, render, screen, within, waitFor } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { OverviewView } from "@neokapi/project-screens";
import {
  MAP_EMPTY,
  MAP_PENDING,
  MAP_SOURCE_ONLY_UNCHECKED,
} from "@neokapi/project-screens/fixtures";
import {
  DEEPER_LOOK_RESULT_MS,
  DeeperLookRow,
  OverviewPage,
  type DeeperLookState,
} from "../components/OverviewPage";
import { api } from "../hooks/useApi";
import { DesktopGuide } from "../guide/DesktopGuide";
import type { DeeperLookResult, OverviewSummary } from "../types/api";

// The preview inspects the file through the backend, which no test runtime
// provides; the Overview's job is to open it on the right file.
vi.mock("../components/FilePreview", () => ({
  FilePreview: ({ filePath, filename }: { filePath: string | null; filename: string }) =>
    filePath ? <div data-testid="file-preview">{filename}</div> : null,
}));

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const LOOKED: DeeperLookResult = {
  provider: "demo",
  model: "demo-stub",
  filed: 3,
  asked: 251,
  blocks: 251,
  tokens: 1200,
};

/** The Overview as drawn, with the deeper look's row in a given state. */
function renderView(summary: OverviewSummary, over: { deeperLook: DeeperLookState }) {
  render(
    <OverviewView
      projectName="Fernwell"
      summary={summary}
      navigate={vi.fn()}
      deeperLook={
        <DeeperLookRow state={over.deeperLook} disabled={summary.files === 0} onRun={vi.fn()} />
      }
    />,
  );
}

describe("OverviewPage", () => {
  it("adds files through the backend from the empty files list", async () => {
    const add = vi.spyOn(api, "addFilesDialog").mockResolvedValue([]);
    render(
      <OverviewPage
        tabID="t-empty"
        projectName="Untitled"
        summary={MAP_EMPTY}
        onNavigate={vi.fn()}
      />,
    );
    const empty = document.querySelector('[data-slot="overview-files-empty"]') as HTMLElement;
    await userEvent.click(within(empty).getByRole("button", { name: "Add files" }));
    expect(add).toHaveBeenCalledWith("t-empty", "");
  });

  it("leads to the pages of the other places", async () => {
    const onNavigate = vi.fn();
    render(
      <OverviewPage
        tabID="t-nav"
        projectName="Fernwell"
        summary={MAP_PENDING}
        onNavigate={onNavigate}
      />,
    );
    for (const [name, view] of [
      ["4 findings", "content:checks"],
      ["23 rules", "context:rules"],
      ["251 blocks", "context:explore"],
      ["Decide 5", "review:suggestions"],
    ]) {
      await userEvent.click(screen.getByRole("button", { name }));
      expect(onNavigate, name).toHaveBeenLastCalledWith(view);
    }
  });

  it("leaves the files to Content, which their count opens", async () => {
    const onNavigate = vi.fn();
    render(
      <OverviewPage
        tabID="t-files"
        projectName="Fernwell"
        summary={MAP_PENDING}
        onNavigate={onNavigate}
      />,
    );
    expect(document.querySelector('[data-slot="overview-files"]')).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: `${MAP_PENDING.files} files` }));
    expect(onNavigate).toHaveBeenCalledWith("content:documents");
  });

  it("checks every file once for a tab with no findings yet, in the recipe's languages", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_SOURCE_ONLY_UNCHECKED);
    const run = vi.spyOn(api, "runChecks").mockResolvedValue(null);
    render(<OverviewPage tabID="t-auto" projectName="Fernwell" onNavigate={vi.fn()} />);
    await waitFor(() => expect(run).toHaveBeenCalledTimes(1));
    expect(run).toHaveBeenCalledWith("t-auto", { id: "", name: "", languages: [] });
  });

  it("runs the checks in the recipe's target languages", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_PENDING);
    const run = vi.spyOn(api, "runChecks").mockResolvedValue(null);
    render(<OverviewPage tabID="t-run" projectName="Fernwell" onNavigate={vi.fn()} />);
    await userEvent.click(await screen.findByRole("button", { name: "Run on everything" }));
    expect(run).toHaveBeenCalledWith("t-run", { id: "", name: "", languages: ["de", "nb"] });
  });
});

describe("the deeper look on the Overview", () => {
  it("offers one button with one line under Suggestions", () => {
    renderView(MAP_PENDING, { deeperLook: { model: "demo-stub" } });
    const row = document.querySelector('[data-slot="overview-deeper-look"]') as HTMLElement;
    expect(row.closest('[data-slot="overview-suggestions"]')).not.toBeNull();
    expect(within(row).getByRole("button", { name: "Deeper look with AI" })).toBeEnabled();
    expect(row).toHaveTextContent("Reads your files with the connected model and suggests rules.");
  });

  it("has nothing to read in a project with no files", () => {
    renderView(MAP_EMPTY, { deeperLook: { model: "demo-stub" } });
    expect(screen.getByRole("button", { name: "Deeper look with AI" })).toBeDisabled();
  });

  it("shows the quiet progress state with the model's name while it runs", () => {
    renderView(MAP_PENDING, { deeperLook: { model: "demo-stub", running: true } });
    expect(screen.getByRole("button", { name: "Reading with demo-stub" })).toBeDisabled();
    expect(document.querySelector('[data-slot="overview-deeper-look-line"]')).toBeNull();
  });

  it("says what the run filed, and that there was nothing more", () => {
    renderView(MAP_PENDING, { deeperLook: { model: "demo-stub", result: LOOKED } });
    expect(document.querySelector('[data-slot="overview-deeper-look-line"]')).toHaveTextContent(
      "3 new suggestions from demo-stub",
    );
    renderView(MAP_PENDING, {
      deeperLook: { model: "demo-stub", result: { ...LOOKED, filed: 0 } },
    });
    const lines = document.querySelectorAll('[data-slot="overview-deeper-look-line"]');
    expect(lines[1]).toHaveTextContent("Nothing more to suggest");
  });

  it("opens the Connect your AI card when no model is connected, and runs nothing", async () => {
    vi.spyOn(api, "detectAIProviders").mockResolvedValue({ detected: [], configured: false });
    const look = vi.spyOn(api, "deeperLook").mockResolvedValue(LOOKED);
    render(
      <OverviewPage
        tabID="t-nomodel"
        projectName="Fernwell"
        summary={MAP_PENDING}
        deeperLookModel={{ connected: false }}
        onNavigate={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Deeper look with AI" }));
    expect(await screen.findByText("Connect your AI")).toBeInTheDocument();
    expect(screen.getByTestId("connect-ai-card")).toHaveTextContent(
      "Pick the model kapi reads your files with.",
    );
    expect(look).not.toHaveBeenCalled();
  });

  it("runs with the connected model, reads the Overview again, and lets the result line go", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const summary = vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_PENDING);
    vi.spyOn(api, "runChecks").mockResolvedValue(null);
    const look = vi.spyOn(api, "deeperLook").mockResolvedValue(LOOKED);
    render(
      <OverviewPage
        tabID="t-look"
        projectName="Fernwell"
        deeperLookModel={{ connected: true, provider: "demo", model: "demo-stub" }}
        onNavigate={vi.fn()}
      />,
    );
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.click(await screen.findByRole("button", { name: "Deeper look with AI" }));
    expect(look).toHaveBeenCalledWith("t-look");
    expect(await screen.findByText("3 new suggestions from demo-stub")).toBeInTheDocument();
    const reads = summary.mock.calls.length;
    expect(reads).toBeGreaterThan(1);

    act(() => {
      vi.advanceTimersByTime(DEEPER_LOOK_RESULT_MS);
    });
    await waitFor(() =>
      expect(screen.queryByText("3 new suggestions from demo-stub")).not.toBeInTheDocument(),
    );
    expect(
      screen.getByText("Reads your files with the connected model and suggests rules."),
    ).toBeInTheDocument();
  });

  it("waits, and runs nothing, until it knows whether a model is connected", async () => {
    vi.spyOn(api, "deeperLookModel").mockReturnValue(new Promise(() => {}));
    const look = vi.spyOn(api, "deeperLook").mockResolvedValue(LOOKED);
    render(
      <OverviewPage
        tabID="t-pending"
        projectName="Fernwell"
        summary={MAP_PENDING}
        onNavigate={vi.fn()}
      />,
    );
    const button = screen.getByRole("button", { name: "Deeper look with AI" });
    expect(button).toBeDisabled();
    fireEvent.click(button);
    expect(look).not.toHaveBeenCalled();
    expect(screen.queryByText("Connect your AI")).not.toBeInTheDocument();
  });

  it("shows why the run failed", async () => {
    vi.spyOn(api, "deeperLook").mockRejectedValue(new Error("anthropic: API error 401"));
    render(
      <OverviewPage
        tabID="t-fail"
        projectName="Fernwell"
        summary={MAP_PENDING}
        deeperLookModel={{ connected: true, provider: "anthropic", model: "claude-sonnet-4-5" }}
        onNavigate={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Deeper look with AI" }));
    expect(await screen.findByText("The deeper look did not run")).toBeInTheDocument();
  });

  it("starts the project tour from the first steps' Guide, opening no website", async () => {
    const navigate = vi.fn();
    const onOpenUrl = vi.fn();
    render(
      <DesktopGuide navigate={navigate} hasProject onOpenUrl={onOpenUrl}>
        <OverviewPage
          tabID="t-guide"
          projectName="Fernwell"
          summary={{ ...MAP_PENDING, steps: [{ id: "decide", done: false, count: 1 }] }}
          deeperLookModel={{ connected: false }}
          onNavigate={vi.fn()}
        />
      </DesktopGuide>,
    );
    expect(screen.queryByRole("link", { name: "Guide" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Guide" }));
    await waitFor(() =>
      expect(document.querySelector('[data-slot="guide-bubble"]')).not.toBeNull(),
    );
    expect(navigate).toHaveBeenCalledWith("home:overview");
    expect(onOpenUrl).not.toHaveBeenCalled();
  });
});
