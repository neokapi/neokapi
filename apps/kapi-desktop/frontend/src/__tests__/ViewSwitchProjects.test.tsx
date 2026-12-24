// Two open projects and the tabs that bring one of them to the front. What a
// page holds belongs to its project, so it is never drawn for the other one.

import { useState } from "react";
import userEvent from "@testing-library/user-event";
import { Events } from "@wailsio/runtime";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { act, deferred, render, screen, waitFor } from "./testUtils";

vi.mock("../components/SuggestionsPage", () => ({
  SuggestionsPage: ({ tabID }: { tabID: string }) => <div>suggestions of {tabID}</div>,
}));
vi.mock("../components/ReviewPage", () => ({
  ReviewPage: ({ tabID }: { tabID: string }) => <div>translations of {tabID}</div>,
}));
vi.mock("../components/OverviewPage", () => ({
  OverviewPage: ({ tabID }: { tabID: string }) => <div>home of {tabID}</div>,
}));
vi.mock("../components/FlowsPage", () => ({
  FlowsPage: ({
    projectFlows,
    onRunFlow,
  }: {
    projectFlows: Record<string, FlowSpec>;
    onRunFlow: (name: string, spec: FlowSpec) => void;
  }) => (
    <>
      {Object.entries(projectFlows).map(([name, spec]) => (
        <button key={name} onClick={() => onRunFlow(name, spec)}>
          run {name}
        </button>
      ))}
    </>
  ),
}));
vi.mock("../analytics", async () => ({
  ...(await vi.importActual<typeof import("../analytics")>("../analytics")),
  capturePageview: vi.fn(),
}));

import { ViewSwitch } from "../components/ViewSwitch";
import { ErrorProvider } from "../components/ErrorBanner";
import { ActiveFilterProvider } from "../context/ActiveFilterContext";
import { JobFeedProvider } from "../context/JobFeedContext";
import { capturePageview } from "../analytics";
import { api } from "../hooks/useApi";
import { MAP_ALL_KEPT, MAP_PENDING } from "@neokapi/project-screens/fixtures";
import type { TabState } from "../hooks/useTabManager";
import type { FlowSpec, KapiProject, OverviewSummary } from "../types/api";

const project = (name: string, flows: KapiProject["flows"]): KapiProject => ({
  version: "v1",
  name,
  defaults: { source_language: "en", target_languages: ["de"] },
  flows,
});
const projects: Record<string, KapiProject> = {
  compass: project("compass", {
    draft: { steps: [{ tool: "translate" }] },
    tidy: { steps: [{ tool: "cleanup" }] },
  }),
  northsea: project("northsea", { polish: { steps: [{ tool: "voice-check" }] } }),
};

/** Both projects, compass in front, each on the address it was left on. */
function App({ start }: { start: string }) {
  const [front, setFront] = useState("compass");
  const [views, setViews] = useState<Record<string, string>>({ compass: start, northsea: start });
  const tab: TabState = {
    info: { id: front, name: front, path: `/p/${front}/kapi.yaml` },
    project: projects[front],
    pluginsResolved: true,
    view: views[front],
  };
  const navigate = (view: string) => setViews((held) => ({ ...held, [front]: view }));
  return (
    <ErrorProvider>
      <JobFeedProvider>
        {Object.keys(projects).map((id) => (
          <button key={id} onClick={() => setFront(id)}>
            pick {id}
          </button>
        ))}
        <ActiveFilterProvider tabID={front} enabled>
          <ViewSwitch
            effectiveView={views[front]}
            allProjects={false}
            activeTab={tab}
            history={{
              project: tab.project,
              set: vi.fn(),
              replace: vi.fn(),
              undo: vi.fn(),
              redo: vi.fn(),
              markSaved: vi.fn(),
              isDirty: false,
              canUndo: false,
              canRedo: false,
            }}
            updateProject={vi.fn()}
            navigate={navigate}
            updateTab={vi.fn()}
            workspace={null}
            startHereDismissed={false}
            onDismissStartHere={vi.fn()}
            onRestoreStartHere={vi.fn()}
            hasOpenProject
            onOpenWhatsNew={vi.fn()}
            onOpenProjectOn={vi.fn()}
            onOpenCheckout={vi.fn()}
            onOpenContext={vi.fn()}
            onForgetProject={vi.fn()}
            onNewProject={vi.fn()}
            onOpenProject={vi.fn()}
            onCreateSampleProject={vi.fn()}
            onResetSample={vi.fn()}
            onOpenPath={vi.fn()}
            openScreen={false}
          />
        </ActiveFilterProvider>
      </JobFeedProvider>
    </ErrorProvider>
  );
}

const click = (name: string) => userEvent.click(screen.getByRole("button", { name }));

/** The backend says the flow it runs has finished. */
function finishRun(tabID: string, flow: string) {
  const listener = vi.mocked(Events.On).mock.calls.find(([name]) => name === "flow:event")![1];
  const send = listener as unknown as (event: { data: unknown }) => void;
  act(() => send({ data: { type: "complete", tab_id: tabID, flow_id: flow, message: "done" } }));
}

beforeEach(() => {
  vi.mocked(capturePageview).mockClear();
  vi.mocked(Events.On).mockClear();
  vi.spyOn(api, "getRunState").mockResolvedValue("idle");
  vi.spyOn(api, "listProjectTools").mockResolvedValue([]);
  vi.spyOn(api, "pendingExecTrust").mockResolvedValue(null);
  vi.spyOn(api, "checkAISetup").mockResolvedValue(null);
  vi.spyOn(api, "matchContent").mockResolvedValue([
    { path: "docs/billing.md", format: "markdown", size: 1, source_language: "en" },
  ] as never);
  vi.spyOn(api, "runFlow").mockResolvedValue(undefined as never);
});
afterEach(() => vi.restoreAllMocks());

describe("Review of one project, then of another", () => {
  it("opens each on what waits in it", async () => {
    vi.spyOn(api, "overviewSummary").mockImplementation(async (tabID: string) =>
      tabID === "compass" ? MAP_PENDING : MAP_ALL_KEPT,
    );
    render(<App start="review" />);
    expect(await screen.findByText("suggestions of compass")).toBeInTheDocument();
    await click("pick northsea");
    expect(await screen.findByText("translations of northsea")).toBeInTheDocument();
    await click("pick compass");
    expect(await screen.findByText("suggestions of compass")).toBeInTheDocument();
  });

  it("waits for the other project's own count", async () => {
    const other = deferred<OverviewSummary>();
    vi.spyOn(api, "overviewSummary").mockImplementation((tabID: string) =>
      tabID === "compass" ? Promise.resolve(MAP_PENDING) : other.promise,
    );
    render(<App start="review" />);
    await screen.findByText("suggestions of compass");
    await click("pick northsea");
    expect(screen.queryByText(/ of northsea/)).toBeNull();
    other.resolve(MAP_ALL_KEPT);
    expect(await screen.findByText("translations of northsea")).toBeInTheDocument();
  });

  it("counts the page once for the two projects", async () => {
    vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_PENDING);
    render(<App start="review" />);
    await screen.findByText("suggestions of compass");
    await click("pick northsea");
    await screen.findByText("suggestions of northsea");
    expect(capturePageview).toHaveBeenCalledTimes(1);
  });
});

describe("a run in one project, then in another", () => {
  it("shows each project its own newest run, with its steps", async () => {
    render(<App start="settings:flows" />);
    const run = async (tabID: string, flow: string) => {
      await click(`run ${flow}`);
      await waitFor(() =>
        expect(api.runFlow).toHaveBeenLastCalledWith(tabID, flow, ["docs/billing.md"], ["de"]),
      );
      finishRun(tabID, flow);
      expect(await screen.findByText(`Run: ${flow}`)).toBeInTheDocument();
    };
    await run("compass", "draft");
    await click("Back");
    await run("compass", "tidy");
    await click("pick northsea");
    await run("northsea", "polish");

    await click("pick compass");
    expect(await screen.findByText("Run: tidy")).toBeInTheDocument();
    expect(screen.getByText("cleanup")).toBeInTheDocument();
    expect(screen.queryByText("voice-check")).toBeNull();
    await click("pick northsea");
    expect(await screen.findByText("Run: polish")).toBeInTheDocument();
    expect(screen.getByText("voice-check")).toBeInTheDocument();
    // Coming back shows a run and starts none.
    expect(api.runFlow).toHaveBeenCalledTimes(3);
  });
});
