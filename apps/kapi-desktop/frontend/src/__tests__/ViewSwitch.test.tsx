// Which page an address opens, and where each page's ways lead. The pages have
// their own tests; here they stand in, saying what the route handed them.

import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import userEvent from "@testing-library/user-event";
import { render, screen, waitFor, within } from "./testUtils";

vi.mock("../components/ContextExplorerView", () => ({
  ContextExplorerView: ({
    tabID,
    pin,
    onOpenAtlas,
  }: {
    tabID: string;
    pin?: { path?: string };
    onOpenAtlas?: () => void;
  }) => (
    <div>
      explorer for {tabID}
      {pin?.path && <span data-testid="pinned">{pin.path}</span>}
      <button onClick={onOpenAtlas}>open the atlas</button>
    </div>
  ),
}));
vi.mock("../components/ContextAtlasView", () => ({
  ContextAtlasView: ({
    tabID,
    onOpenEvidence,
    onBack,
  }: {
    tabID: string;
    onOpenEvidence?: (p: string) => void;
    onBack?: () => void;
  }) => (
    <div>
      atlas for {tabID}
      {onOpenEvidence && <button onClick={() => onOpenEvidence("docs/a.md")}>evidence</button>}
      {onBack && <button onClick={onBack}>back to Explore</button>}
    </div>
  ),
}));
vi.mock("../components/VoicePage", () => ({ VoicePage: () => <div>voice page</div> }));
vi.mock("../components/TermsPage", () => ({ TermsPage: () => <div>terms page</div> }));
vi.mock("../components/RulesPage", () => ({ RulesPage: () => <div>rules page</div> }));
vi.mock("../components/MemoriesPage", () => ({
  MemoriesPage: ({ onOpenUnit }: { onOpenUnit?: (p: string) => void }) => (
    <div>
      memory page
      {onOpenUnit && <button onClick={() => onOpenUnit("web/en/index.md")}>open unit</button>}
    </div>
  ),
}));
vi.mock("../components/AssistantsPage", () => ({
  AssistantsPage: ({
    onShowReads,
    onOpenSession,
  }: {
    onShowReads: () => void;
    onOpenSession: (id?: string) => void;
  }) => (
    <div>
      assistants page
      <button onClick={onShowReads}>show reads</button>
      <button onClick={() => onOpenSession("session:sess-1")}>open session</button>
      <button onClick={() => onOpenSession()}>all sessions</button>
    </div>
  ),
}));
vi.mock("../components/AssistantPanel", () => ({
  AssistantPanel: ({ onBack }: { onBack?: () => void }) => (
    <div>
      reads page <button onClick={onBack}>back to assistants</button>
    </div>
  ),
}));
vi.mock("../components/SharePanel", () => ({
  SharePanel: ({ projectName, contextOnly }: { projectName?: string; contextOnly?: boolean }) => (
    <div>
      sharing of {projectName}
      {contextOnly ? " without a folder" : ""}
    </div>
  ),
}));
vi.mock("../components/ContextFeedPanel", () => ({
  ContextFeedPanel: ({
    projectKey,
    defaultSelected,
  }: {
    projectKey?: string;
    defaultSelected?: string;
  }) => (
    <div>
      feed of {projectKey ?? "every project"}
      {defaultSelected ? ` on ${defaultSelected}` : ""}
    </div>
  ),
}));
vi.mock("../components/ContextDigestPanel", () => ({
  ContextDigestPanel: () => <div>digest</div>,
}));
vi.mock("../components/ReviewPage", () => ({
  forgetReviewPosition: vi.fn(),
  ReviewPage: ({
    kind,
    row,
    scope,
    languages,
    onOpenDocument,
  }: {
    kind?: string;
    row?: string;
    scope?: { collection?: string; locale?: string };
    languages?: boolean;
    onOpenDocument?: (at: PassageAddress, back: string) => void;
  }) => (
    <div>
      review of {kind ?? "everything"}
      {row ? ` on ${row}` : ""}
      {scope ? ` in ${scope.collection ?? "every collection"} and ${scope.locale}` : ""}
      {languages ? "" : ", untranslated"}
      <button onClick={() => onOpenDocument?.({ doc: "docs/billing.md", block: "b2" }, "review")}>
        open the document
      </button>
    </div>
  ),
}));
vi.mock("../components/LanguagesPage", () => ({
  LanguagesPage: ({
    onOpenReview,
    onBringUpToDate,
  }: {
    onOpenReview: () => void;
    onBringUpToDate: () => void;
  }) => (
    <div>
      <button onClick={onOpenReview}>review the translations</button>
      <button onClick={onBringUpToDate}>translate</button>
    </div>
  ),
}));
vi.mock("../components/RunnerPage", () => ({
  RunnerPage: ({
    onOpenReview,
  }: {
    onOpenReview: (scope: { collection?: string; locale?: string }) => void;
  }) => (
    <button onClick={() => onOpenReview({ collection: "Docs", locale: "de" })}>
      review German in Docs
    </button>
  ),
}));
vi.mock("../components/ChecksPanel", () => ({
  ChecksPanel: ({
    onOpenContext,
    onOpenDocument,
  }: {
    onOpenContext: (pin: { path: string }) => void;
    onOpenDocument: (at: PassageAddress, back: string) => void;
  }) => (
    <div>
      checks page
      <button onClick={() => onOpenContext({ path: "docs/b.md" })}>open the rule</button>
      <button onClick={() => onOpenDocument({ doc: "docs/b.md", block: "b1" }, "content:checks")}>
        open the finding
      </button>
    </div>
  ),
}));
vi.mock("../components/DocumentPage", () => ({
  DocumentPage: ({
    at,
    back,
    onNavigate,
  }: {
    at: PassageAddress;
    back?: string;
    onNavigate: (view: string) => void;
  }) => {
    const [opened] = useState(at.block);
    const loadPicture = use(LoadPictureContext);
    return (
      <div>
        document {at.doc} at {at.block}, opened at {opened}
        <button onClick={() => onNavigate(documentView({ doc: at.doc, block: "b9" }, back))}>
          next text
        </button>
        <button onClick={() => onNavigate(documentView({ doc: "docs/c.md", block: "c1" }, back))}>
          other document
        </button>
        <button onClick={() => onNavigate(back!)}>back</button>
        <button onClick={() => void loadPicture?.(at.doc, "media/a.png")}>picture</button>
      </div>
    );
  },
}));
vi.mock("../components/OverviewPage", () => ({
  OverviewPage: ({
    onOpenReview,
  }: {
    onOpenReview: (to: { kind: string; locale?: string }) => void;
  }) => (
    <div>
      project home
      <button onClick={() => onOpenReview({ kind: "suggestion" })}>suggestions that wait</button>
      <button onClick={() => onOpenReview({ kind: "source" })}>source texts that wait</button>
      <button onClick={() => onOpenReview({ kind: "translation", locale: "de" })}>
        German that waits
      </button>
    </div>
  ),
}));
vi.mock("../components/DocumentsPage", () => ({ DocumentsPage: () => <div>documents page</div> }));
vi.mock("../components/AppHome", () => ({ AppHome: () => <div>workspace home</div> }));
vi.mock("../components/SettingsPage", () => ({
  SettingsPage: ({ section }: { section?: string }) => <div>app settings {section}</div>,
}));
vi.mock("../analytics", async () => ({
  ...(await vi.importActual<typeof import("../analytics")>("../analytics")),
  capturePageview: vi.fn(),
}));

import { use, useState } from "react";
import type { PassageAddress } from "@neokapi/contract-types";
import { LoadPictureContext } from "@neokapi/ui-primitives/passage";
import { documentView } from "../lib/screenTargets";
import { ViewSwitch } from "../components/ViewSwitch";
import { ErrorProvider } from "../components/ErrorBanner";
import { ActiveFilterProvider } from "../context/ActiveFilterContext";
import { JobFeedProvider } from "../context/JobFeedContext";
import { capturePageview } from "../analytics";
import { api } from "../hooks/useApi";
import { CONTEXT_DIGEST } from "../stories/fixtures/contextDigest";
import { MAP_PENDING } from "@neokapi/project-screens/fixtures";
import type { TabState } from "../hooks/useTabManager";
import type { KapiProject, WorkspaceHome } from "../types/api";

const withGerman: KapiProject = {
  version: "v1",
  name: "Fernwell",
  defaults: { source_language: "en", target_languages: ["de"] },
};
const workspace: WorkspaceHome = {
  location: "/fakehome/ws",
  read_only: false,
  projects: [
    {
      key: "prj_fernwell",
      name: "Fernwell",
      last_active: "2026-10-01T10:00:00Z",
      checkouts: [{ path: "/p/fernwell", recipe: "/p/fernwell/kapi.yaml", missing: false }],
    },
  ],
};

interface Setup {
  start: string;
  all?: boolean;
  contextOnly?: boolean;
  onNavigate?: (view: string) => void;
  onOpenProjectOn?: (project: { key: string }, view: string) => void;
}

/** The switch on an address, moving as its pages navigate. */
function App({ start, all = false, contextOnly, onNavigate, onOpenProjectOn }: Setup) {
  const [view, setView] = useState(start);
  const tab: TabState = {
    info: {
      id: "t1",
      name: "Fernwell",
      path: contextOnly ? "" : "/p/fernwell/kapi.yaml",
      context_only: contextOnly,
    },
    project: contextOnly ? { version: "v1", name: "Fernwell" } : withGerman,
    pluginsResolved: true,
    view,
  };
  return (
    <ErrorProvider>
      <JobFeedProvider>
        <ActiveFilterProvider tabID="t1" enabled>
          <ViewSwitch
            effectiveView={view}
            allProjects={all}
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
            navigate={(next) => {
              onNavigate?.(next);
              setView(next);
            }}
            updateTab={vi.fn()}
            workspace={workspace}
            startHereDismissed={false}
            onDismissStartHere={vi.fn()}
            onRestoreStartHere={vi.fn()}
            hasOpenProject
            onOpenProjectOn={onOpenProjectOn ?? vi.fn()}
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
const marked = () => document.querySelector('nav [aria-current="page"]')?.textContent;

beforeEach(() => {
  vi.mocked(capturePageview).mockClear();
  vi.spyOn(api, "projectContextDigest").mockResolvedValue(CONTEXT_DIGEST);
  vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
  vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_PENDING);
});
afterEach(() => vi.restoreAllMocks());

describe("a project's pages", () => {
  it.each([
    ["home", "project home", undefined],
    ["content", "documents page", "Documents"],
    ["content:checks", "checks page", "Checks"],
    // One list, so no row of tabs over it.
    ["review", "review of everything", undefined],
    ["review:suggestions", "review of suggestion", undefined],
    ["review:source", "review of source", undefined],
    ["review:translations", "review of translation", undefined],
    ["context", "explorer for t1", "Explore"],
    ["context:terms", "terms page", "Terms"],
    ["context:rules", "rules page", "Rules"],
    ["context:voice", "voice page", "Voice"],
    ["context:memory", "memory page", "Content memory"],
    ["settings:assistants", "assistants page", "Assistants"],
    ["settings:sharing", "sharing of Fernwell", "Sharing"],
  ])("%s opens the %s", (start, text, tab) => {
    render(<App start={start} />);
    expect(screen.getByText(new RegExp(text))).toBeInTheDocument();
    expect(marked()).toBe(tab);
  });

  it.each([
    ["suggestions that wait", /review of suggestion(?! in)/],
    ["source texts that wait", /review of source/],
    ["German that waits", /review of translation in every collection and de/],
  ])("opens Review on the %s from Home", async (row, page) => {
    render(<App start="home" />);
    await userEvent.click(screen.getByRole("button", { name: row }));
    expect(screen.getByText(page)).toBeInTheDocument();
  });

  it("opens a suggestion by its row", () => {
    render(<App start="review:suggestions:conflict:01J" />);
    expect(screen.getByText(/review of suggestion on conflict:01J/)).toBeInTheDocument();
  });

  it("opens what an assistant reads one step inside Assistants, and comes back", async () => {
    render(<App start="settings:assistants" />);
    await click("show reads");
    expect(screen.getByText(/reads page/)).toBeInTheDocument();
    expect(marked()).toBe("Assistants");
    await click("back to assistants");
    expect(screen.getByText(/assistants page/)).toBeInTheDocument();
  });

  it("opens Activity on the session the assistants name, and moves the marker", async () => {
    render(<App start="settings:assistants" />);
    await click("open session");
    expect(
      await screen.findByText(`feed of ${CONTEXT_DIGEST.project} on session:sess-1`),
    ).toBeInTheDocument();
    expect(marked()).toBeUndefined();
    expect(api.markProjectContextDigestSeen).toHaveBeenCalledWith("t1");
    await click("Home");
    expect(screen.queryByText(/feed of/)).toBeNull();
    expect(screen.getByRole("button", { name: /suggestions that wait/ })).toBeInTheDocument();
  });

  it("says why Activity is empty when the project's records cannot be read", async () => {
    vi.mocked(api.projectContextDigest).mockRejectedValue(new Error("the workspace is locked"));
    render(<App start="home:activity" />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "This project's activity could not be read",
    );
    expect(screen.queryByText(/feed of/)).toBeNull();
    expect(api.markProjectContextDigestSeen).not.toHaveBeenCalled();
  });

  it("says that nothing is recorded in a project the workspace does not hold yet", async () => {
    vi.mocked(api.projectContextDigest).mockResolvedValue({ ...CONTEXT_DIGEST, project: "" });
    render(<App start="home:activity" />);
    expect(await screen.findByText("Nothing is recorded yet.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("opens the atlas inside Explore, and a file's rules from its evidence", async () => {
    render(<App start="context:explore" />);
    await click("open the atlas");
    expect(screen.getByText(/atlas for t1/)).toBeInTheDocument();
    expect(marked()).toBe("Explore");
    await click("evidence");
    expect(screen.getByTestId("pinned")).toHaveTextContent("docs/a.md");
  });

  it("opens Explore at a pair's unit, and forgets it when the person goes elsewhere", async () => {
    render(<App start="context:memory" />);
    await click("open unit");
    expect(screen.getByTestId("pinned")).toHaveTextContent("web/en/index.md");
    await click("Terms");
    await click("Explore");
    expect(screen.getByText(/explorer for t1/)).toBeInTheDocument();
    expect(screen.queryByTestId("pinned")).toBeNull();
  });

  it("returns from a document to where it was opened", async () => {
    const onNavigate = vi.fn();
    render(<App start="content:checks" onNavigate={onNavigate} />);
    await click("open the finding");
    expect(screen.getByText(/document docs\/b\.md at b1/)).toBeInTheDocument();
    await click("back");
    expect(onNavigate).toHaveBeenLastCalledWith("content:checks");
    await click("open the rule");
    expect(screen.getByTestId("pinned")).toHaveTextContent("docs/b.md");
  });

  it("returns from a document to Review, which was at its text", async () => {
    const onNavigate = vi.fn();
    render(<App start="review:suggestions" onNavigate={onNavigate} />);
    await click("open the document");
    await click("back");
    expect(onNavigate).toHaveBeenLastCalledWith("review");
    expect(screen.getByText(/review of everything/)).toBeInTheDocument();
  });

  it("opens Review on the translations a run names", async () => {
    render(<App start="content:languages" />);
    await click("translate");
    await click("review German in Docs");
    expect(screen.getByText(/review of translation in Docs and de/)).toBeInTheDocument();
  });

  it("opens Review on every translation from Languages", async () => {
    render(<App start="content:languages" />);
    await click("review the translations");
    expect(screen.getByText(/review of translation/)).toBeInTheDocument();
    expect(screen.queryByText(/ in Docs/)).toBeNull();
  });

  it("keeps a document's page from text to text, and opens another one anew", async () => {
    render(<App start="content:checks" />);
    await click("open the finding");
    await click("next text");
    expect(screen.getByText(/document docs\/b\.md at b9, opened at b1/)).toBeInTheDocument();
    await click("other document");
    expect(screen.getByText(/document docs\/c\.md at c1, opened at c1/)).toBeInTheDocument();
  });

  it("gives a page the pictures of its project's files", async () => {
    vi.spyOn(api, "documentPicture").mockResolvedValue(JSON.stringify({ url: "data:," }));
    render(<App start={documentView({ doc: "docs/b.docx" })} />);
    await click("picture");
    expect(api.documentPicture).toHaveBeenCalledWith("t1", "docs/b.docx", "media/a.png");
  });

  it("leads from the project's settings to the app's", async () => {
    const onNavigate = vi.fn();
    render(<App start="settings:assistants" onNavigate={onNavigate} />);
    await click("App settings");
    expect(onNavigate).toHaveBeenCalledWith("all:settings");
  });
});

describe("a project with no folder on this machine", () => {
  it("shows the atlas as Explore, with no evidence to open", () => {
    render(<App start="context" contextOnly />);
    expect(screen.getByText(/atlas for t1/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "evidence" })).toBeNull();
    expect(screen.queryByRole("button", { name: "back to Explore" })).toBeNull();
    expect(screen.getByText(/No copy of Fernwell is on this machine/)).toBeInTheDocument();
  });

  it("reads the suggestions as a digest", () => {
    render(<App start="review" contextOnly />);
    expect(screen.getByText("digest")).toBeInTheDocument();
  });

  it("says why Content is empty, and leads to the context", async () => {
    render(<App start="content" contextOnly />);
    expect(screen.getByText("Nothing to show without the project's folder")).toBeInTheDocument();
    await click("Open its context");
    expect(screen.getByText(/atlas for t1/)).toBeInTheDocument();
  });

  it("shows its activity as its Home", async () => {
    render(<App start="home" contextOnly />);
    expect(await screen.findByText(`feed of ${CONTEXT_DIGEST.project}`)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Home" })).toBeNull();
  });

  it("shares by its own name", () => {
    render(<App start="settings:sharing" contextOnly />);
    expect(screen.getByText("sharing of Fernwell without a folder")).toBeInTheDocument();
  });
});

describe("with All projects picked", () => {
  it("holds every project's home and activity, and the app's settings", async () => {
    render(<App start="home:activity" all />);
    expect(screen.getByText("feed of every project")).toBeInTheDocument();
    await click("Home");
    expect(screen.getByText("workspace home")).toBeInTheDocument();
  });

  it("opens the app's settings on the section an address names", () => {
    render(<App start="settings:credentials" all />);
    expect(screen.getByText("app settings credentials")).toBeInTheDocument();
    expect(marked()).toBe("AI Models");
  });

  it("asks which project a page about one is for, and opens it there", async () => {
    const onOpenProjectOn = vi.fn();
    render(<App start="content:checks" all onOpenProjectOn={onOpenProjectOn} />);
    expect(screen.getByText(/Open a project first/)).toBeInTheDocument();
    await userEvent.click(within(screen.getByRole("list")).getByText("Fernwell"));
    expect(onOpenProjectOn).toHaveBeenCalledWith(workspace.projects[0], "content:checks");
  });
});

describe("page views", () => {
  it("count a page once under its name, and never a file's", async () => {
    render(<App start="content:checks" />);
    await click("open the finding");
    await waitFor(() =>
      expect(capturePageview).toHaveBeenLastCalledWith("projects/content-document"),
    );
    expect(vi.mocked(capturePageview).mock.calls.map((c) => c[0])).toEqual([
      "projects/checks",
      "projects/content-document",
    ]);
  });

  it("count Review under one name, whatever its list is narrowed to", () => {
    const { unmount } = render(<App start="review" />);
    unmount();
    render(<App start="review:suggestions" />);
    expect(vi.mocked(capturePageview).mock.calls.map((c) => c[0])).toEqual([
      "projects/review-queue",
      "projects/review-queue",
    ]);
  });
});
