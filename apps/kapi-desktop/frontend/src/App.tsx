import { useCallback, useEffect, useState } from "react";
import { useNeokapi } from "@neokapi/i18n-react/runtime";
import type { KapiProject, WorkspaceProject } from "./types/api";
import { addressOf, needsProject, type Place } from "./lib/places";
import { api } from "./hooks/useApi";
import { useSaveProjectTab } from "./hooks/useSaveProjectTab";
import { useProjectHistory } from "./hooks/useProjectHistory";
import { useTabManager } from "./hooks/useTabManager";
import { useAppInit } from "./hooks/useAppInit";
import { useMenuEvents } from "./hooks/useMenuEvents";
import { useProjectStoreSync } from "./hooks/useProjectStoreSync";
import { ErrorProvider, useError } from "./components/ErrorBanner";
import { JobFeedProvider, useJobFeed } from "./context/JobFeedContext";
import { ActiveFilterProvider } from "./context/ActiveFilterContext";
import { TypedTextProvider, useTypedText } from "./context/TypedTextContext";
import { IconSidebar } from "./components/IconSidebar";
import { JobFeedButton } from "./components/JobFeedButton";
import { AIActivityButton } from "./components/AIActivityButton";
import { FilterMenu } from "./components/FilterMenu";
import { TabBar } from "./components/TabBar";
import { SaveBar } from "./components/SaveBar";
import { UnsavedDialog } from "./components/UnsavedDialog";
import { WindowCloseDialog } from "./components/WindowCloseDialog";
import { useWindowCloseGuard } from "./hooks/useWindowCloseGuard";
import { RunningFlowDialog } from "./components/RunningFlowDialog";
import { TelemetryNoticeDialog } from "./components/TelemetryNoticeDialog";
import { initAnalytics, capturePageview } from "./analytics";
import { ViewSwitch } from "./components/ViewSwitch";
import { NewProjectDialog } from "./components/NewProjectDialog";
import { OpenScreen, firstScreen } from "./components/OpenScreen";
import { useShortenHome } from "./hooks/useShortenHome";
import { isMacDesktop } from "./lib/platform";
import { whatsNewView } from "./components/WhatsNew";
import { Undo2, Redo2 } from "lucide-react";
import { Button, SimpleTooltip, Toaster, TooltipProvider } from "@neokapi/ui-primitives";
import { QueryClientProvider } from "@tanstack/react-query";
import { queryClient } from "./lib/queryClient";
import { DesktopGuide } from "./guide/DesktopGuide";
import { useCheckoutStateNotices } from "./components/CheckoutStateDialog";

export default function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <ErrorProvider>
          <JobFeedProvider>
            <TypedTextProvider>
              <AppInner />
            </TypedTextProvider>
            <Toaster position="bottom-right" />
          </JobFeedProvider>
        </ErrorProvider>
      </TooltipProvider>
    </QueryClientProvider>
  );
}

function AppInner() {
  // Refresh the tree when the translation dictionary changes.
  useNeokapi();

  const { showError } = useError();
  const shortenHome = useShortenHome();
  const {
    workspace,
    workspaceError,
    standings,
    startHereDismissed,
    refreshWorkspace,
    forgetProject,
    dismissStartHere,
    restoreStartHere,
  } = useAppInit();
  const tm = useTabManager();
  const { heldBy: typedID, leave } = useTypedText();

  // A project opens on a page from its tab when it has one, from a checkout on
  // this machine when there is one, and on its context alone when not.
  const openProjectOn = useCallback(
    (project: WorkspaceProject, view: string) => {
      const open = tm.tabs.find((tab) =>
        project.checkouts.some((c) => !c.missing && c.recipe === tab.info.path),
      );
      const live = project.checkouts.find((c) => !c.missing);
      if (open) tm.openTabOn(open.info.id, view);
      else if (live) void tm.openRecent(live.recipe, view);
      else void tm.openWorkspaceContext(project.key, view);
    },
    [tm],
  );
  // What's new opens a project on its suggestions while one waits, and on its
  // activity otherwise (whatsNewView).
  const openWhatsNew = useCallback(
    (key: string) => {
      const project = workspace?.projects.find((p) => p.key === key);
      if (!project) return;
      openProjectOn(project, whatsNewView(standings?.find((s) => s.project === key)));
    },
    [workspace, standings, openProjectOn],
  );
  // The project the pages are about, or null with "All projects" picked.
  const picked = tm.allProjects ? null : tm.activeTab;
  // The rail opens a place for what is picked. A place that is about one
  // project opens on the only one there is, and asks which when there are more.
  const openPlace = useCallback(
    (place: Place) => {
      if (tm.allProjects && needsProject(place) && tm.tabs.length === 1) {
        tm.openTabOn(tm.tabs[0].info.id, place);
      } else tm.navigate(place);
    },
    [tm],
  );
  const { jobs, activeJob, hasActive: hasRunningFlow } = useJobFeed();

  const emptyProject: KapiProject = { version: "v1", name: "" };
  const history = useProjectHistory(tm.activeTab?.project ?? emptyProject, tm.activeTabID);

  // Opening or closing a tab moves the workspace's last-active times.
  useEffect(() => {
    refreshWorkspace();
  }, [refreshWorkspace, tm.tabs.length]);

  // Opt-out desktop analytics (D1): keyless builds and DNT stay silent; the
  // persisted app setting gates capture. The one-time first-run notice shows
  // only in keyed builds.
  const [showTelemetryNotice, setShowTelemetryNotice] = useState(false);
  useEffect(() => {
    void initAnalytics().then(({ showNotice }) => setShowTelemetryNotice(showNotice));
  }, []);

  // In a browser, warn before a reload or a closed tab drops unsaved changes,
  // typed words or a running flow. The native window does not fire
  // beforeunload; its close and quit go through useWindowCloseGuard below.
  useEffect(() => {
    const handler = (e: BeforeUnloadEvent) => {
      if (history.hasChanges() || hasRunningFlow || typedID) e.preventDefault();
    };
    window.addEventListener("beforeunload", handler);
    return () => window.removeEventListener("beforeunload", handler);
  }, [history.hasChanges, hasRunningFlow, typedID]);

  // --- Project save ---
  const saveTab = useSaveProjectTab(history, tm, showError);

  const handleSaveProject = useCallback(async () => {
    if (tm.activeTabID) await saveTab(tm.activeTabID);
  }, [tm.activeTabID, saveTab]);

  // --- Keyboard shortcuts ---
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (!picked) return;
      const meta = e.metaKey || e.ctrlKey;
      if (meta && e.key === "z" && !e.shiftKey) {
        e.preventDefault();
        history.undo();
      } else if (meta && e.key === "z" && e.shiftKey) {
        e.preventDefault();
        history.redo();
      } else if (meta && e.key === "s") {
        e.preventDefault();
        void handleSaveProject();
      }
    };
    document.addEventListener("keydown", handler);
    return () => document.removeEventListener("keydown", handler);
  }, [picked, history, handleSaveProject]);

  // --- Unsaved-changes guard for tab close ---
  const [pendingCloseTabID, setPendingCloseTabID] = useState<string | null>(null);
  const [pendingFlowCloseTabID, setPendingFlowCloseTabID] = useState<string | null>(null);

  const confirmClose = useCallback(
    (tabID: string) => {
      if (history.hasChanges(tabID)) {
        tm.selectTab(tabID);
        setPendingCloseTabID(tabID);
      } else {
        history.cleanup(tabID);
        tm.closeTab(tabID);
      }
    },
    [history, tm],
  );

  const handleCloseTab = useCallback(
    (tabID: string) =>
      leave(
        () => {
          if (activeJob?.tabID === tabID) setPendingFlowCloseTabID(tabID);
          else confirmClose(tabID);
        },
        (held) => held === tabID,
      ),
    [confirmClose, activeJob, leave],
  );

  const handleFlowCancelAndClose = useCallback(async () => {
    if (!pendingFlowCloseTabID) return;
    await api.cancelProjectRun(pendingFlowCloseTabID);
    setPendingFlowCloseTabID(null);
    confirmClose(pendingFlowCloseTabID);
  }, [pendingFlowCloseTabID, confirmClose]);

  const [savingBeforeClose, setSavingBeforeClose] = useState(false);
  const handleUnsavedSave = useCallback(async () => {
    if (!pendingCloseTabID || savingBeforeClose) return;
    setSavingBeforeClose(true);
    try {
      if (await saveTab(pendingCloseTabID)) {
        setPendingCloseTabID(null);
        confirmClose(pendingCloseTabID);
      }
    } finally {
      setSavingBeforeClose(false);
    }
  }, [pendingCloseTabID, savingBeforeClose, saveTab, confirmClose]);

  const handleUnsavedDiscard = useCallback(() => {
    if (!pendingCloseTabID) return;
    setPendingCloseTabID(null);
    history.cleanup(pendingCloseTabID);
    tm.closeTab(pendingCloseTabID);
  }, [pendingCloseTabID, history, tm]);

  // --- Guard for window close and quit: unsaved changes and running flows ---
  const closeGuard = useWindowCloseGuard({
    tabs: tm.tabs.map(({ info }) => ({
      id: info.id,
      name: history.snapshot(info.id)?.name || info.name,
    })),
    hasChanges: history.hasChanges,
    typedID,
    saveTab,
    finishedTabIDs: finishedTabs(jobs),
    cancelRun: api.cancelProjectRun,
  });

  // --- Update project via history ---
  const updateProject = useCallback((project: KapiProject) => history.set(project), [history]);

  // --- Menu events ---
  useMenuEvents({
    activeTabID: tm.activeTabID,
    openProject: tm.openProject,
    openRecent: tm.openRecent,
    addTab: tm.addTab,
    saveTab,
    setShowNewProjectForm: tm.setShowNewProjectForm,
  });

  // --- Render ---
  // The hidden macOS title bar places the window controls over the sidebar.
  const isMac = isMacDesktop();
  // The Active Filter is per-project-tab and applies with a project loaded.
  const filterTabID = tm.activeTabID;
  const hasFiles = !!tm.activeTab && !tm.activeTab.isEmpty && !!tm.activeTab.info.path;
  const filterEnabled = hasFiles && !!picked;
  // The block cache of the project in front follows its files, also while "All
  // projects" is picked over it; nobody runs an extract.
  useProjectStoreSync(
    hasFiles && !tm.activeTab?.info.context_only ? (tm.activeTabID ?? undefined) : undefined,
  );
  // A checkout holding state an earlier kapi left, or a location with state
  // recorded for another folder, is told once, with the import or relink.
  const checkoutState = useCheckoutStateNotices(
    tm.activeTabID,
    tm.activeTab?.info.name ?? "",
    hasFiles && !tm.activeTab?.info.context_only,
  );
  // Until two projects are registered the home is the Open screen. With no
  // folder open it fills the window: no sidebar, no top bar, nothing to act on
  // but the ways in (see firstScreen).
  const openScreen = (workspace?.projects.length ?? 0) < 2;
  const screen = firstScreen({
    workspace,
    workspaceError,
    tabCount: tm.tabs.length,
    restoring: tm.restoring,
    view: tm.effectiveView,
  });
  // The Open screen fills the window and stands in for Home; every other page
  // view is counted where the page is drawn (ViewSwitch).
  const opening = screen === "open";
  useEffect(() => {
    if (opening) capturePageview("home");
  }, [opening]);
  const dialogs = (
    <>
      {tm.showNewProjectForm && (
        <NewProjectDialog
          onCreate={tm.createProject}
          onCancel={() => tm.setShowNewProjectForm(false)}
          shortenHome={shortenHome}
        />
      )}
      {checkoutState.dialog}
      {showTelemetryNotice && (
        <TelemetryNoticeDialog onClose={() => setShowTelemetryNotice(false)} />
      )}
      {closeGuard.open && (
        <WindowCloseDialog
          rows={closeGuard.rows}
          failed={closeGuard.failed}
          saving={closeGuard.saving}
          onSaveAll={() => void closeGuard.saveAll()}
          onDiscardAll={() => void closeGuard.discardAll()}
          onCancel={() => void closeGuard.cancel()}
        />
      )}
    </>
  );
  // Tours and Help sit above both screens, so a tour can open any page. A tour
  // is about a project, so it brings the one in front forward.
  const guideNav = {
    navigate: (view: string) => {
      if (tm.activeTabID) tm.openTabOn(tm.activeTabID, view);
      else tm.navigate(view);
    },
    hasProject: !!tm.activeTab && !tm.activeTab.info.context_only,
  };
  if (screen !== "app") {
    return (
      <DesktopGuide {...guideNav}>
        <div className="flex h-screen flex-col bg-background text-foreground">
          <div
            className="h-12 shrink-0"
            style={{ WebkitAppRegion: "drag" } as React.CSSProperties}
          />
          <main className="min-h-0 flex-1">
            {screen === "open" && (
              <OpenScreen
                workspace={workspace}
                onChooseFolder={() => void tm.openProject()}
                onOpenPath={(path) => void tm.openRecent(path)}
                onTrySample={() => tm.createSampleProject("kapimart")}
                onOpenSettings={() => tm.navigate("all:settings")}
              />
            )}
          </main>
          {dialogs}
        </div>
      </DesktopGuide>
    );
  }

  return (
    <DesktopGuide {...guideNav}>
      <ActiveFilterProvider tabID={filterTabID} enabled={filterEnabled}>
        <div className="flex h-screen flex-col bg-background text-foreground">
          <div className="flex min-h-0 flex-1">
            {/* Icon sidebar */}
            <div className="flex shrink-0 flex-col bg-sidebar">
              {isMac && (
                <div
                  className="h-12 shrink-0"
                  style={{ WebkitAppRegion: "drag" } as React.CSSProperties}
                />
              )}
              <div className="flex-1 border-r border-border">
                <IconSidebar place={addressOf(tm.effectiveView).place} onOpen={openPlace} />
              </div>
            </div>

            {/* Right: top bar + content */}
            <div className="flex flex-1 flex-col overflow-hidden">
              {/* Top bar */}
              <div
                className="flex h-12 shrink-0 items-end border-b border-border bg-sidebar"
                style={{ WebkitAppRegion: "drag" } as React.CSSProperties}
              >
                {/* Undo / Redo, of the picked project's recipe. They keep their place
                  while All projects is picked, so the tabs stay where they are. */}
                <div
                  className={`flex shrink-0 items-center gap-0.5 pb-1.5 ${isMac ? "pl-16" : "pl-2"}`}
                  style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}
                >
                  <SimpleTooltip content="Undo (⌘Z)">
                    <span className="inline-flex">
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        onClick={history.undo}
                        disabled={!picked || !history.canUndo}
                        aria-label="Undo"
                        className="h-7 w-7"
                      >
                        <Undo2 size={14} />
                      </Button>
                    </span>
                  </SimpleTooltip>
                  <SimpleTooltip content="Redo (⌘⇧Z)">
                    <span className="inline-flex">
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        onClick={history.redo}
                        disabled={!picked || !history.canRedo}
                        aria-label="Redo"
                        className="h-7 w-7"
                      >
                        <Redo2 size={14} />
                      </Button>
                    </span>
                  </SimpleTooltip>
                </div>
                {/* The tabs, and after them the rest of the row, which moves
                  the window. */}
                <div
                  className="min-w-0 shrink pl-2"
                  style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}
                >
                  <TabBar
                    tabs={tm.tabs.map(({ info }) => ({
                      ...info,
                      name: history.snapshot(info.id)?.name || info.name,
                    }))}
                    activeTabID={picked?.info.id ?? null}
                    onSelect={tm.selectTab}
                    onSelectAll={tm.selectAllProjects}
                    onClose={handleCloseTab}
                    onRename={(id, name) => {
                      const project = history.snapshot(id);
                      if (project) history.set({ ...project, name }, id);
                    }}
                  />
                </div>
                <div className="h-full flex-1" />
                {/* Filter, job feed and AI activity */}
                <div
                  className="flex shrink-0 items-center gap-1.5 px-3 pb-1.5"
                  style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}
                >
                  {filterEnabled && <FilterMenu key={tm.activeTabID} project={history.project} />}
                  <JobFeedButton
                    canViewJob={(job) => tm.tabs.some((tab) => tab.info.id === job.tabID)}
                    onViewJob={(job) => {
                      if (job.tabID) tm.openTabOn(job.tabID, `content:run:${job.id}`);
                    }}
                  />
                  <AIActivityButton />
                </div>
              </div>

              {/* Content */}
              <main className="flex-1 overflow-auto">
                <ViewSwitch
                  key={tm.activeTabID}
                  effectiveView={tm.effectiveView}
                  allProjects={tm.allProjects}
                  activeTab={tm.activeTab}
                  history={history}
                  updateProject={updateProject}
                  navigate={tm.navigate}
                  updateTab={tm.updateTab}
                  workspace={workspace}
                  workspaceError={workspaceError}
                  standings={standings}
                  startHereDismissed={startHereDismissed}
                  onDismissStartHere={dismissStartHere}
                  onRestoreStartHere={restoreStartHere}
                  hasOpenProject={tm.tabs.length > 0}
                  onOpenWhatsNew={openWhatsNew}
                  onOpenProjectOn={openProjectOn}
                  onOpenCheckout={tm.openRecent}
                  onOpenContext={tm.openWorkspaceContext}
                  onForgetProject={forgetProject}
                  onNewProject={() => tm.setShowNewProjectForm(true)}
                  onOpenProject={tm.openProject}
                  onCreateSampleProject={tm.createSampleProject}
                  onResetSample={async (id) => {
                    const project = await tm.resetSample(id);
                    if (project) history.replace(project, id);
                  }}
                  onOpenPath={(path) => void tm.openRecent(path)}
                  openScreen={openScreen}
                />
              </main>
            </div>
          </div>

          {picked && (
            <SaveBar key={tm.activeTabID} isDirty={history.isDirty} onSave={handleSaveProject} />
          )}

          {/* Dialogs */}
          {dialogs}
          {pendingFlowCloseTabID && (
            <RunningFlowDialog
              onCancelFlow={() => void handleFlowCancelAndClose()}
              onKeepRunning={() => setPendingFlowCloseTabID(null)}
            />
          )}
          {pendingCloseTabID && (
            <UnsavedDialog
              saving={savingBeforeClose}
              onSave={() => void handleUnsavedSave()}
              onDiscard={handleUnsavedDiscard}
              onCancel={() => setPendingCloseTabID(null)}
            />
          )}
        </div>
      </ActiveFilterProvider>
    </DesktopGuide>
  );
}

/** The tabs whose latest flow has finished: a job ended and none runs. */
function finishedTabs(jobs: { tabID?: string; status: string }[]): string[] {
  const running = new Set(jobs.filter((j) => j.status === "running").map((j) => j.tabID));
  const out = new Set<string>();
  for (const job of jobs) {
    if (job.tabID && job.status !== "running" && !running.has(job.tabID)) out.add(job.tabID);
  }
  return [...out];
}
