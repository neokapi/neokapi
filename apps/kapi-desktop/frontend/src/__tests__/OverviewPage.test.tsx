import { act, fireEvent, render, screen, within, waitFor } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, it, expect, vi } from "vite-plus/test";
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
  type GivenOverview,
  type OverviewPageProps,
} from "../components/OverviewPage";
import { api } from "../hooks/useApi";
import { DesktopGuide } from "../guide/DesktopGuide";
import { HOME_FEED, NOTHING_WAITING, WAITING, convergenceRead } from "../stories/fixtures/home";
import type { DeeperLookResult } from "../types/api";

const { heard } = vi.hoisted(() => ({ heard: new Map<string, Set<() => void>>() }));
vi.mock("../hooks/useWailsEvent", async () => {
  const { useEffect } = await import("react");
  const useWailsEvents = (names: readonly string[], callback: () => void) =>
    useEffect(() => {
      for (const n of names) heard.set(n, (heard.get(n) ?? new Set()).add(callback));
      return () => names.forEach((n) => heard.get(n)?.delete(callback));
    }, [names, callback]);
  return { useWailsEvents, useWailsEvent: () => {} };
});
const emit = (name: string) => act(async () => heard.get(name)?.forEach((f) => f()));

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

const slot = (name: string) => document.querySelector<HTMLElement>(`[data-slot="${name}"]`);
const slots = (name: string) =>
  Array.from(document.querySelectorAll<HTMLElement>(`[data-slot="${name}"]`));

/** A project's Home over answers already read. */
function renderHome(given: Partial<GivenOverview> = {}, over: Partial<OverviewPageProps> = {}) {
  const onNavigate = vi.fn();
  const onOpenReview = vi.fn();
  render(
    <OverviewPage
      tabID="t-home"
      projectName="Fernwell"
      languages
      given={{
        summary: MAP_PENDING,
        waiting: WAITING,
        feed: HOME_FEED,
        convergence: convergenceRead(),
        ...given,
      }}
      deeperLookModel={{ connected: true, provider: "demo", model: "demo-stub" }}
      onNavigate={onNavigate}
      onOpenReview={onOpenReview}
      {...over}
    />,
  );
  return { onNavigate, onOpenReview };
}

describe("a project's Home", () => {
  it("shows one hint while a connected assistant has files to update", async () => {
    const { onNavigate } = renderHome({ summary: { ...MAP_PENDING, assistant: "outdated" } });
    const hint = slot("assistant-files")!;
    expect(hint).toHaveTextContent("Update the assistant's files with kapi connect");
    await userEvent.click(within(hint).getByRole("button", { name: "Open Assistants" }));
    expect(onNavigate).toHaveBeenCalledWith("settings:assistants");
  });

  it.each(["connected", "not_connected", undefined] as const)(
    "shows no hint for an assistant that is %s",
    (assistant) => {
      renderHome({ summary: { ...MAP_PENDING, assistant } });
      expect(slot("assistant-files")).toBeNull();
    },
  );

  it("shows what needs the person, then what changed, with the numbers at the side", () => {
    renderHome({ summary: { ...MAP_PENDING, steps: [{ id: "decide", done: false, count: 5 }] } });
    const order = [
      "overview-steps",
      "needs-you",
      "what-changed",
      "home-languages",
      "overview-counts",
    ].map(slot);
    expect(order.map(Boolean)).toEqual([true, true, true, true, true]);
    for (let i = 1; i < order.length; i++) {
      expect(
        order[i - 1]!.compareDocumentPosition(order[i]!) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
  });

  it("opens Review on the row and on the language a person clicks", async () => {
    const { onOpenReview } = renderHome();
    const rows = slots("needs-you-row");
    expect(rows).toHaveLength(2);
    await userEvent.click(
      within(rows[0]).getByRole("button", { name: "Suggested rules and terms" }),
    );
    expect(onOpenReview).toHaveBeenLastCalledWith({ kind: "suggestion" });
    await userEvent.click(within(rows[1]).getByRole("button", { name: /de\s*1,040/ }));
    expect(onOpenReview).toHaveBeenLastCalledWith({ kind: "translation", locale: "de" });
  });

  it("names the work that stands still until a person acts", async () => {
    const { onNavigate } = renderHome({
      waiting: NOTHING_WAITING,
      convergence: convergenceRead({
        lastRunError: { kind: "failed", message: "the provider refused" } as never,
        plan: { plan: { no_targets: true } } as never,
      }),
    });
    expect(
      slots("needs-you-paused").map((row) => row.firstChild?.nextSibling?.textContent),
    ).toEqual(["The last run failed", "No target folder set"]);
    await userEvent.click(screen.getByRole("button", { name: "Set target folder" }));
    expect(onNavigate).toHaveBeenLastCalledWith("settings:files");
  });

  it("says nothing of a run a person stopped", () => {
    renderHome({
      convergence: convergenceRead({ lastRunError: { kind: "canceled" } as never }),
    });
    expect(slots("needs-you-paused")).toHaveLength(0);
  });

  it("leads to the pages of the other places", async () => {
    const { onNavigate } = renderHome();
    for (const [name, view] of [
      ["4 findings", "content:checks"],
      [`${MAP_PENDING.files} files`, "content:documents"],
      ["German", "content:languages"],
      ["All activity", "home:activity"],
      [/Ada/, "home:activity:day"],
    ] as const) {
      await userEvent.click(screen.getByRole("button", { name }));
      expect(onNavigate, String(name)).toHaveBeenLastCalledWith(view);
    }
  });

  it("counts no rules: the number stands on the page that lists them", () => {
    renderHome();
    expect(slot("overview")).not.toHaveTextContent(/\d+\s*rules/);
    expect(slot("overview")).not.toHaveTextContent(/\d+\s*blocks/);
  });

  it("has no languages in a project without any", () => {
    renderHome({}, { languages: false });
    expect(slot("home-languages")).toBeNull();
  });

  it("shows the project's name while it reads", () => {
    vi.spyOn(api, "overviewSummary").mockReturnValue(new Promise(() => {}));
    render(
      <OverviewPage
        tabID="t-reading"
        projectName="Fernwell"
        languages
        onNavigate={vi.fn()}
        onOpenReview={vi.fn()}
      />,
    );
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Fernwell");
  });

  it("counts what waits from the same reads as Review, without the texts' findings", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_PENDING);
    vi.spyOn(api, "runFirstChecks").mockResolvedValue(null);
    vi.spyOn(api, "rulesDecideView").mockResolvedValue({ decisions: [{}, {}] } as never);
    const counts = vi.spyOn(api, "reviewCounts").mockResolvedValue([
      { language: "en", pending: 3, source: true },
      { language: "de", pending: 1040 },
      { language: "nb", pending: 200 },
    ]);
    const queue = vi.spyOn(api, "reviewQueue");
    render(
      <OverviewPage
        tabID="t-counts"
        projectName="Fernwell"
        languages
        onNavigate={vi.fn()}
        onOpenReview={vi.fn()}
      />,
    );
    await waitFor(() => expect(slots("needs-you-row")).toHaveLength(3));
    expect(
      slots("needs-you-row").map((row) => [row.dataset.kind, row.firstChild?.textContent]),
    ).toEqual([
      ["suggestion", "2"],
      ["source", "3"],
      ["translation", "1,240"],
    ]);
    expect(counts).toHaveBeenCalledWith("t-counts", { id: "", name: "" });
    expect(queue).not.toHaveBeenCalled();
  });

  it("adds files through the backend from the empty files list", async () => {
    const add = vi.spyOn(api, "addFilesDialog").mockResolvedValue([]);
    renderHome({ summary: MAP_EMPTY }, { tabID: "t-empty", languages: false });
    const empty = slot("overview-files-empty")!;
    await userEvent.click(within(empty).getByRole("button", { name: "Add files" }));
    expect(add).toHaveBeenCalledWith("t-empty", "");
  });

  it("leaves the files to Content, which their count opens", () => {
    renderHome();
    expect(slot("overview-files")).toBeNull();
  });

  it("checks every file once for a tab with no findings yet, in the project's languages", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_SOURCE_ONLY_UNCHECKED);
    const run = vi.spyOn(api, "runFirstChecks").mockResolvedValue(null);
    const asked = vi.spyOn(api, "runChecks").mockResolvedValue(null);
    renderHome({}, { tabID: "t-auto", languages: false, given: undefined });
    await waitFor(() => expect(run).toHaveBeenCalledTimes(1));
    expect(run).toHaveBeenCalledWith("t-auto", { id: "", name: "", languages: [] });
    expect(asked, "the app's own run is not the person's").not.toHaveBeenCalled();
  });

  it("takes the check step with a run the person asks for", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue({
      ...MAP_PENDING,
      steps: [{ id: "check", done: false }],
    });
    const run = vi.spyOn(api, "runChecks").mockResolvedValue(null);
    renderHome({}, { tabID: "t-step", given: undefined });
    await userEvent.click(await screen.findByRole("button", { name: "Check the files" }));
    expect(run).toHaveBeenCalledTimes(1);
  });

  it("does not say that nothing waits while kapi looks through the files", async () => {
    const summary = vi
      .spyOn(api, "overviewSummary")
      .mockResolvedValue({ ...MAP_SOURCE_ONLY_UNCHECKED, looking: true });
    const questions = vi
      .spyOn(api, "rulesDecideView")
      .mockResolvedValue({ decisions: [], looking: true } as never);
    vi.spyOn(api, "runFirstChecks").mockResolvedValue(null);
    renderHome({}, { tabID: "t-looking", languages: false, given: undefined });
    await waitFor(() => expect(slot("looking")).toHaveTextContent("Looking through your files"));
    expect(slot("overview-counts"), "the files show at once").toHaveTextContent("files");
    expect(screen.queryByText("Nothing waits for you")).toBeNull();

    summary.mockResolvedValue(MAP_SOURCE_ONLY_UNCHECKED);
    questions.mockResolvedValue({ decisions: [{}, {}] } as never);
    await emit("workspace:changed");
    await waitFor(() => expect(slots("needs-you-row")).toHaveLength(1));
    expect(slot("looking")).toBeNull();
  });

  it("still knows of a running check, and of a failed one, when the person comes back", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_SOURCE_ONLY_UNCHECKED);
    let fail!: (why: Error) => void;
    const run = vi.spyOn(api, "runFirstChecks").mockReturnValue(
      new Promise((_, reject) => {
        fail = reject;
      }),
    );
    const home = (
      <OverviewPage
        tabID="t-back"
        projectName="Fernwell"
        languages={false}
        onNavigate={vi.fn()}
        onOpenReview={vi.fn()}
      />
    );
    const { rerender } = render(home);
    await waitFor(() => expect(slot("overview-unchecked")).toHaveTextContent("Checking"));

    rerender(<p>Content</p>);
    rerender(home);
    expect(await screen.findByRole("button", { name: "Checking" })).toBeDisabled();

    rerender(<p>Content</p>);
    await act(async () => fail(new Error("the voice profile is not on this machine")));
    rerender(home);
    expect(await screen.findByText("The checks did not run")).toBeInTheDocument();
    expect(slot("overview-unchecked")).toHaveTextContent("Not checked yet");
    expect(screen.queryByRole("button", { name: /findings/ })).toBeNull();
    expect(run).toHaveBeenCalledTimes(1);
  });

  it("runs the checks in the project's target languages", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_PENDING);
    const run = vi.spyOn(api, "runChecks").mockResolvedValue(null);
    renderHome({}, { tabID: "t-run", given: undefined });
    await userEvent.click(await screen.findByRole("button", { name: "Run on everything" }));
    expect(run).toHaveBeenCalledWith("t-run", { id: "", name: "", languages: ["de", "nb"] });
  });
});

describe("the deeper look on the Overview", () => {
  const row = (state: DeeperLookState) =>
    render(<DeeperLookRow state={state} onRun={vi.fn()} />).container;

  it("offers one button with one line under what needs the person", () => {
    renderHome();
    const look = slot("overview-deeper-look")!;
    expect(
      slot("needs-you")!.compareDocumentPosition(look) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(within(look).getByRole("button", { name: "Deeper look with AI" })).toBeEnabled();
    expect(look).toHaveTextContent("Reads your files with the connected model and suggests rules.");
  });

  it("has nothing to read in a project with no files", () => {
    renderHome({ summary: MAP_EMPTY });
    expect(screen.getByRole("button", { name: "Deeper look with AI" })).toBeDisabled();
  });

  it("shows the quiet progress state with the model's name while it runs", () => {
    row({ model: "demo-stub", running: true });
    expect(screen.getByRole("button", { name: "Reading with demo-stub" })).toBeDisabled();
    expect(slot("overview-deeper-look-line")).toBeNull();
  });

  it("says what the run filed, and that there was nothing more", () => {
    expect(row({ model: "demo-stub", result: LOOKED })).toHaveTextContent(
      "3 new suggestions from demo-stub",
    );
    expect(row({ model: "demo-stub", result: { ...LOOKED, filed: 0 } })).toHaveTextContent(
      "Nothing more to suggest",
    );
  });

  it("opens the Connect your AI card when no model is connected, and runs nothing", async () => {
    vi.spyOn(api, "detectAIProviders").mockResolvedValue({ detected: [], configured: false });
    const look = vi.spyOn(api, "deeperLook").mockResolvedValue(LOOKED);
    renderHome({}, { tabID: "t-nomodel", deeperLookModel: { connected: false } });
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
    vi.spyOn(api, "runFirstChecks").mockResolvedValue(null);
    const look = vi.spyOn(api, "deeperLook").mockResolvedValue(LOOKED);
    render(
      <OverviewPage
        tabID="t-look"
        projectName="Fernwell"
        languages={false}
        deeperLookModel={{ connected: true, provider: "demo", model: "demo-stub" }}
        onNavigate={vi.fn()}
        onOpenReview={vi.fn()}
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
    renderHome({}, { tabID: "t-pending", deeperLookModel: undefined });
    const button = screen.getByRole("button", { name: "Deeper look with AI" });
    expect(button).toBeDisabled();
    fireEvent.click(button);
    expect(look).not.toHaveBeenCalled();
    expect(screen.queryByText("Connect your AI")).not.toBeInTheDocument();
  });

  it("shows why the run failed", async () => {
    vi.spyOn(api, "deeperLook").mockRejectedValue(new Error("anthropic: API error 401"));
    renderHome(
      {},
      {
        tabID: "t-fail",
        deeperLookModel: { connected: true, provider: "anthropic", model: "claude-sonnet-4-5" },
      },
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
          languages={false}
          given={{
            summary: { ...MAP_PENDING, steps: [{ id: "decide", done: false, count: 1 }] },
            waiting: WAITING,
            feed: HOME_FEED,
          }}
          deeperLookModel={{ connected: false }}
          onNavigate={vi.fn()}
          onOpenReview={vi.fn()}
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
