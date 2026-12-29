// The language a file opens in from Documents: the original, the language of the
// last run when it translated into one only, or the one the person chose last.

import { useState } from "react";
import userEvent from "@testing-library/user-event";
import { Events } from "@wailsio/runtime";
import { beforeEach, expect, it, vi } from "vite-plus/test";
import { act, render, screen } from "./testUtils";

vi.mock("../components/DocumentPage", () => ({
  DocumentPage: ({ at, back, onNavigate, onLanguage }: DocumentPageProps) => (
    <div>
      <p>
        {at.doc} in {at.edition ?? "the original"}
      </p>
      <button onClick={() => onLanguage?.(undefined)}>read the original</button>
      <button onClick={() => onNavigate(back!)}>back</button>
    </div>
  ),
}));

import { MAP_PENDING } from "@neokapi/project-screens/fixtures";
import type { DocumentPageProps } from "../components/DocumentPage";
import { ViewSwitch } from "../components/ViewSwitch";
import { ErrorProvider } from "../components/ErrorBanner";
import { ActiveFilterProvider } from "../context/ActiveFilterContext";
import { JobFeedProvider } from "../context/JobFeedContext";
import { api } from "../hooks/useApi";
import type { ConvergeEvent, KapiProject } from "../types/api";

const project: KapiProject = {
  version: "v1",
  name: "Handbook",
  defaults: { source_language: "en", target_languages: ["fr", "de"] },
  collections: [
    { name: "docs", content: [{ path: "docs/*.md", target: "{lang}/*.md" }] },
    { name: "notes", content: [{ path: "notes/*.md" }] },
  ],
};
const rows = [
  { path: "/p/docs/tides.md", relative: "docs/tides.md", collection: "docs", blocks: 3 },
  { path: "/p/notes/log.md", relative: "notes/log.md", collection: "notes", blocks: 2 },
].map((row) => ({ ...row, format: "markdown", findings: 0 }));

function App() {
  const [view, setView] = useState("content:documents");
  return (
    <ErrorProvider>
      <JobFeedProvider>
        <ActiveFilterProvider tabID="t1" enabled>
          <ViewSwitch
            effectiveView={view}
            allProjects={false}
            activeTab={{
              info: { id: "t1", name: "Handbook", path: "/p/kapi.yaml" },
              project,
              pluginsResolved: true,
              view,
            }}
            history={{
              project,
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
            navigate={setView}
            updateTab={vi.fn()}
            workspace={null}
            startHereDismissed={false}
            onDismissStartHere={vi.fn()}
            onRestoreStartHere={vi.fn()}
            hasOpenProject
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

/** A run of the project that translated one text into each of the languages. */
function translate(...languages: string[]) {
  const listener = vi.mocked(Events.On).mock.calls.find(([name]) => name === "flow:event")![1];
  const send = (data: object) =>
    (listener as unknown as (event: { data: unknown }) => void)({
      data: { tab_id: "t1", flow_id: "up", ...data },
    });
  const step = (converge_event: ConvergeEvent) => send({ type: "converge_event", converge_event });
  act(() => {
    send({ type: "state", message: "running" });
    step({ type: "pass_start", pass: 1, max_passes: 6, pending: ["fr", "de"] });
    for (const locale of languages)
      step({ type: "locale_done", pass: 1, locale, units: 1, done: 1, via_ai: 1 });
    send({ type: "complete", message: "done" });
  });
}

const click = async (name: string | RegExp) =>
  userEvent.click(await screen.findByRole("button", { name }));

beforeEach(() => {
  vi.mocked(Events.On).mockClear();
  vi.spyOn(api, "getRunState").mockResolvedValue("idle");
  vi.spyOn(api, "overviewSummary").mockResolvedValue({ ...MAP_PENDING, file_rows: rows });
});

it("opens the original while nothing was translated", async () => {
  render(<App />);
  await click(/tides\.md/);
  expect(screen.getByText("docs/tides.md in the original")).toBeInTheDocument();
});

it("opens the language of the last run, and then the one the person chose", async () => {
  render(<App />);
  await screen.findByRole("button", { name: /tides\.md/ });
  translate("fr");
  await click(/tides\.md/);
  expect(screen.getByText("docs/tides.md in fr")).toBeInTheDocument();

  await click("read the original");
  await click("back");
  await click(/tides\.md/);
  expect(screen.getByText("docs/tides.md in the original")).toBeInTheDocument();

  await click("back");
  translate("de");
  await click(/tides\.md/);
  expect(screen.getByText("docs/tides.md in de")).toBeInTheDocument();
});

it("opens the original after a run into several languages", async () => {
  render(<App />);
  await screen.findByRole("button", { name: /tides\.md/ });
  translate("fr", "de");
  await click(/tides\.md/);
  expect(screen.getByText("docs/tides.md in the original")).toBeInTheDocument();
});

it("opens a file that has no translations in its original", async () => {
  render(<App />);
  await screen.findByRole("button", { name: /log\.md/ });
  translate("fr");
  await click(/log\.md/);
  expect(screen.getByText("notes/log.md in the original")).toBeInTheDocument();
});
