import { useCallback, useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { AppWindow } from "lucide-react";
import {
  Button,
  EmptyState,
  PageContainer,
  PageHeaderShape,
  RowsShape,
} from "@neokapi/ui-primitives";
import type { QueueKind } from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import type { FlowSpec, KapiProject, WorkspaceHome, WorkspaceProject } from "../types/api";
import type { TabState } from "../hooks/useTabManager";
import type { ProjectHistory } from "../hooks/useProjectHistory";
import { useJobFeed } from "../context/JobFeedContext";
import { languageTranslated } from "../lib/convergeRun";
import { collectionLanguages, declaresTargetLanguages } from "../lib/languages";
import { capturePageview } from "../analytics";
import { heatmapScreen } from "../lib/heatmap";
import { addressOf, analyticsRoute, pageOf, type Place, type TabFacts } from "../lib/places";
import { documentOf, documentView, type OpenDocument } from "../lib/screenTargets";
import { ActivityPage } from "./ActivityPage";
import { AppHome } from "./AppHome";
import { AssistantPanel } from "./AssistantPanel";
import { AssistantsPage } from "./AssistantsPage";
import { ChecksPanel } from "./ChecksPanel";
import { ChooseProject } from "./ChooseProject";
import { ContextAtlasView } from "./ContextAtlasView";
import { ContextExplorerView, type ContextPin } from "./ContextExplorerView";
import { DocumentPage } from "./DocumentPage";
import { DocumentsPage } from "./DocumentsPage";
import { FlowsPage } from "./FlowsPage";
import { LanguagesPage } from "./LanguagesPage";
import { MemoriesPage } from "./MemoriesPage";
import { OpenScreen } from "./OpenScreen";
import { OverviewPage } from "./OverviewPage";
import { OverviewNotices } from "./OverviewNotices";
import { PlaceFrame } from "./PlaceFrame";
import { ProjectContentPage } from "./ProjectContentPage";
import { ProjectErrorBoundary } from "./ProjectErrorBoundary";
import { ProjectPresetPage } from "./ProjectPresetPage";
import { ProjectSettingsPage } from "./ProjectSettingsPage";
import { ProjectSetupPage } from "./ProjectSetupPage";
import { ProjectPictures } from "./ProjectPictures";
import { ReviewDigestPage } from "./ReviewDigestPage";
import { ReviewPage, forgetReviewPosition, type ReviewScope } from "./ReviewPage";
import { RulesPage } from "./RulesPage";
import { RunnerPage } from "./RunnerPage";
import { SettingsPage, type SettingsTab } from "./SettingsPage";
import { SharePanel } from "./SharePanel";
import { TermsPage } from "./TermsPage";
import { VoicePage } from "./VoicePage";

/**
 * The run page on a job the feed holds: the one an address names, else the
 * newest of the project. A project shows its last run this way when the person
 * comes back to it from another project. Falls back to Home with no job.
 */
function RunnerViewFallback({
  jobID,
  tabID,
  project,
  navigate,
  onOpenReview,
}: {
  jobID?: string;
  tabID: string;
  project: KapiProject;
  navigate: (view: string) => void;
  onOpenReview: (scope?: ReviewScope) => void;
}) {
  const { jobs } = useJobFeed();
  // The feed holds the newest job first.
  const selectedJob = jobs.find((job) => job.tabID === tabID && (!jobID || job.id === jobID));

  useEffect(() => {
    if (!selectedJob) {
      navigate("home:overview");
    }
  }, [selectedJob, navigate]);

  if (!selectedJob) return null;

  const converge = !!selectedJob.converge && declaresTargetLanguages(project);
  return (
    <RunnerPage
      tabID={tabID}
      jobID={selectedJob.id}
      converge={converge}
      flowName={selectedJob.flowName}
      flow={project.flows?.[selectedJob.flowName]}
      project={project}
      onOpenReview={onOpenReview}
      onNavigate={navigate}
      onClose={() => navigate(converge ? "content:languages" : "settings:flows")}
    />
  );
}

/** The setup page on a project with nothing left to set up: back to Home. */
function SetupDone({ navigate }: { navigate: (view: string) => void }) {
  useEffect(() => {
    navigate("home:overview");
  }, [navigate]);
  return null;
}

/** What an address of Review narrows its list to. */
const REVIEW_KINDS: Readonly<Record<string, QueueKind>> = {
  suggestions: "suggestion",
  source: "source",
  translations: "translation",
};

/** The address of Review narrowed to a kind that waits on Home. */
const REVIEW_PAGES: Readonly<Partial<Record<QueueKind, string>>> = {
  suggestion: "suggestions",
  source: "source",
};

interface ViewSwitchProps {
  /** The address of the page on view, for what is picked. */
  effectiveView: string;
  /** "All projects" is picked: the pages are about every project. */
  allProjects: boolean;
  activeTab: TabState | null;
  history: ProjectHistory;
  updateProject: (project: KapiProject) => void;
  navigate: (view: string) => void;
  updateTab: (id: string, patch: Partial<TabState>) => void;
  // Home page props
  workspace: WorkspaceHome | null;
  workspaceError?: unknown;
  /** The home's Get started card was hidden. */
  startHereDismissed: boolean;
  onDismissStartHere: () => void;
  onRestoreStartHere: () => void;
  /** A project tab is open, so the home's tours have a project to show. */
  hasOpenProject: boolean;
  /** Open a project on one page, wherever it is: a folder here, or its context alone. */
  onOpenProjectOn: (project: WorkspaceProject, view: string) => void;
  /** Open a project from one of its checkouts, by recipe path. */
  onOpenCheckout: (recipe: string) => void;
  /** Open a project with no checkout here, on its context alone. */
  onOpenContext: (key: string) => void;
  /** Remove a project and the context the workspace holds for it. */
  onForgetProject: (key: string) => Promise<void> | void;
  onNewProject: () => void;
  onOpenProject: () => void;
  onCreateSampleProject: (name: string) => void | Promise<void>;
  /** Reset an out-of-date sample project to the version bundled with this kapi. */
  onResetSample: (tabID: string) => void;
  /** Open a folder, a recipe or a file inside a folder, by path. */
  onOpenPath: (path: string) => void;
  /**
   * The home is the Open screen rather than the workspace overview: fewer than
   * two projects are registered, so there is nothing to compare.
   */
  openScreen: boolean;
}

/**
 * Count a page view under the page's name (analyticsRoute), which never holds a
 * project's name or a file's path. `counted` is the last page counted, so the
 * same page of another project is not counted again. Returns that name.
 */
function usePageview(
  counted: RefObject<string | undefined>,
  place: Place,
  page: string | undefined,
  all: boolean,
): string | undefined {
  const route = page || all ? analyticsRoute(place, page, all) : undefined;
  useEffect(() => {
    if (!route || counted.current === route) return;
    counted.current = route;
    capturePageview(route);
  }, [counted, route]);
  return route;
}

/** The page on view, in the frame of its place. */
export function ViewSwitch(props: ViewSwitchProps) {
  const counted = useRef<string | undefined>(undefined);
  const { allProjects, activeTab } = props;
  if (allProjects || !activeTab) return <AllProjectsPage {...props} counted={counted} />;
  // Keyed by the project, so what a page holds (the run it started, the page
  // Review opened on) stays with its project.
  return <ProjectPage key={activeTab.info.id} {...props} activeTab={activeTab} counted={counted} />;
}

type PageProps = ViewSwitchProps & { counted: RefObject<string | undefined> };

/** A page with "All projects" picked: Home for all of them, or the app's settings. */
function AllProjectsPage({
  effectiveView,
  navigate,
  workspace,
  workspaceError,
  startHereDismissed,
  onDismissStartHere,
  onRestoreStartHere,
  hasOpenProject,
  onOpenProjectOn,
  onOpenCheckout,
  onOpenContext,
  onForgetProject,
  onNewProject,
  onOpenProject,
  onCreateSampleProject,
  onOpenPath,
  openScreen,
  counted,
}: PageProps) {
  const address = addressOf(effectiveView);
  const { place } = address;
  const page = pageOf(address, null);
  const heatmap = heatmapScreen(usePageview(counted, place, page, true));

  // Home until two projects are registered: the ways in, and nothing to compare.
  if (place === "home" && page === "overview" && openScreen) {
    return (
      <OpenScreen
        workspace={workspace}
        onChooseFolder={onOpenProject}
        onOpenPath={onOpenPath}
        onTrySample={() => onCreateSampleProject("kapimart")}
        onOpenSettings={() => navigate("settings")}
      />
    );
  }

  const content = ((): ReactNode => {
    if (place === "home" && page === "activity") {
      return (
        <ActivityPage defaultSelected={address.detail} onBack={() => navigate("home:overview")} />
      );
    }
    if (place === "home") {
      return (
        <AppHome
          workspace={workspace}
          workspaceError={workspaceError}
          startHereDismissed={startHereDismissed}
          onDismissStartHere={onDismissStartHere}
          hasOpenProject={hasOpenProject}
          onOpenReview={(project) => onOpenProjectOn(project, "review:suggestions")}
          onOpenActivity={(session) =>
            navigate(session ? `home:activity:${session}` : "home:activity")
          }
          onOpenCheckout={onOpenCheckout}
          onOpenContext={onOpenContext}
          onForgetProject={onForgetProject}
          onNewProject={onNewProject}
          onOpenProject={onOpenProject}
          onCreateSampleProject={onCreateSampleProject}
        />
      );
    }
    if (place === "settings") {
      return (
        <SettingsPage
          section={page as SettingsTab}
          startHereDismissed={startHereDismissed}
          onRestoreStartHere={onRestoreStartHere}
        />
      );
    }
    return (
      <ChooseProject
        place={place}
        workspace={workspace}
        onChoose={(project) => onOpenProjectOn(project, effectiveView)}
        onOpenFolder={onOpenProject}
      />
    );
  })();

  return (
    <PlaceFrame place={place} page={page} facts={null} onNavigate={navigate} heatmap={heatmap}>
      {content}
    </PlaceFrame>
  );
}

/** A page of the project in front. */
function ProjectPage({
  effectiveView,
  activeTab,
  history,
  updateProject,
  navigate,
  updateTab,
  onResetSample,
  counted,
}: PageProps & { activeTab: TabState }) {
  // State for the runner view — set when the user clicks Run on a flow. runId is
  // a fresh token per Run click so the runner auto-launches exactly once per
  // request (not once per mount): re-navigating to the runner remounts the page
  // but must not relaunch the flow.
  const [runnerState, setRunnerState] = useState<{
    flowName: string;
    flow?: FlowSpec;
    runId: number;
    scopePaths?: string[];
    scopeLabel?: string;
    /** Convergence run (Catch up): the runner renders passes and
     *  launches through the shared `kapi up` engine. */
    converge?: boolean;
    /** The page the run was started on, which closing it returns to. */
    back: string;
  } | null>(null);
  const runCounter = useRef(0);
  const launchedRunIdRef = useRef<number | null>(null);

  const tabID = activeTab.info.id;

  // Languages opens the translations of Review, and a ship-gate cell or a run
  // opens the ones of a collection and a language. A counter keys the page, so
  // each starts the list anew.
  const [reviewScope, setReviewScope] = useState<ReviewScope | null>(null);
  const reviewEntry = useRef(0);
  const handleOpenReview = useCallback(
    (scope?: ReviewScope) => {
      reviewEntry.current += 1;
      setReviewScope(scope ?? null);
      forgetReviewPosition(tabID);
      navigate("review:translations");
    },
    [navigate, tabID],
  );

  // Whether the saved recipe declares a target language. Review, Content
  // memory and Languages read the same answer.
  const languages = declaresTargetLanguages(activeTab.project);
  const contextOnly = !!activeTab.info.context_only;
  const facts: TabFacts = { languages, contextOnly };
  const address = addressOf(effectiveView);
  const { place } = address;
  const page = pageOf(address, facts);
  const heatmap = heatmapScreen(usePageview(counted, place, page, false));

  // A check finding names the rule that fired and the point it is scoped to,
  // and opens Explore standing there. The pin holds until the person leaves
  // Explore; a counter keys the page so a new pin resets it.
  const [contextPin, setContextPin] = useState<ContextPin | null>(null);
  const contextEntry = useRef(0);
  const handleOpenContext = useCallback(
    (pin?: ContextPin) => {
      contextEntry.current += 1;
      setContextPin(pin ?? null);
      navigate("context:explore");
    },
    [navigate],
  );
  const exploring = place === "context" && page === "explore";
  useEffect(() => {
    if (!exploring) setContextPin(null);
  }, [exploring]);

  const handleOpenDocument = useCallback<OpenDocument>(
    (at, back) => navigate(documentView(at, back)),
    [navigate],
  );
  // A document's page stays while the person goes from text to text in it.
  const target = documentOf(effectiveView);
  const shown = target ? documentView({ doc: target.at.doc }) : effectiveView;

  // The language Documents opens a file in: the one the person chose last, and
  // after a run that translated into one language, that one.
  const [readIn, setReadIn] = useState<string>();
  const { jobs } = useJobFeed();
  const lastRun = jobs.find((j) => j.tabID === tabID && j.converge && j.status === "complete");
  const translatedInto = lastRun && languageTranslated(lastRun.events);
  useEffect(() => {
    if (translatedInto) setReadIn(translatedInto);
  }, [lastRun?.id, translatedInto]);

  // Run a project flow: navigate to the runner view. An optional scope (the
  // per-collection "Run") restricts the run to a single collection's files.
  const handleRunFlow = useCallback(
    (flowName: string, spec: FlowSpec, opts?: { scopePaths?: string[]; scopeLabel?: string }) => {
      runCounter.current += 1;
      setRunnerState({
        flowName,
        flow: spec,
        runId: runCounter.current,
        scopePaths: opts?.scopePaths,
        scopeLabel: opts?.scopeLabel,
        back: effectiveView,
      });
      navigate("content:run");
    },
    [effectiveView, navigate],
  );

  // Catch up: the page's card launches the run (so a synchronous launch error
  // stays inline on it); this handler fires only after a successful launch and
  // merely opens the runner's convergence view on the already-running job.
  // Marking the runId consumed keeps RunnerPage from relaunching (and
  // duplicating) the run on mount.
  const handleBringUpToDate = useCallback(() => {
    const project = history.project;
    const flowName = project?.defaults?.flow ?? "";
    runCounter.current += 1;
    launchedRunIdRef.current = runCounter.current;
    setRunnerState({
      flowName,
      flow: flowName ? project?.flows?.[flowName] : undefined,
      runId: runCounter.current,
      converge: true,
      back: "content:languages",
    });
    navigate("content:run");
  }, [history, navigate]);

  const content = ((): ReactNode => {
    switch (page && `${place}:${page}`) {
      case "home:overview":
        return (
          <OverviewPage
            tabID={tabID}
            projectName={activeTab.info.name || history.project.name}
            languages={languages}
            onNavigate={navigate}
            onOpenReview={({ kind, locale }) => {
              if (kind === "translation") handleOpenReview(locale ? { locale } : undefined);
              else navigate(`review:${(kind && REVIEW_PAGES[kind]) ?? "all"}`);
            }}
            setupPending={!!activeTab.isEmpty || !!activeTab.detectedPreset}
            notices={
              <OverviewNotices
                tabID={tabID}
                onNavigate={navigate}
                pluginsResolved={activeTab.pluginsResolved}
                pluginIssues={activeTab.pluginIssues}
                onResetSample={() => onResetSample(tabID)}
              />
            }
          />
        );

      case "home:activity":
        return (
          <ActivityPage
            tabID={tabID}
            defaultSelected={address.detail}
            onBack={contextOnly ? undefined : () => navigate("home:overview")}
          />
        );

      // Setting up an empty folder, or one that matches a preset. Home's and
      // Documents' empty file list leads here.
      case "home:setup":
        if (activeTab.isEmpty) {
          return (
            <ProjectSetupPage
              tabID={tabID}
              onDone={() => {
                updateTab(tabID, { isEmpty: false, detectedPreset: undefined });
                navigate("home:overview");
              }}
            />
          );
        }
        if (activeTab.detectedPreset) {
          return (
            <ProjectPresetPage
              tabID={tabID}
              detectedPreset={activeTab.detectedPreset}
              onApplied={(updated) => {
                history.replace(updated);
                updateTab(tabID, { project: updated, detectedPreset: undefined });
                navigate("home:overview");
              }}
              onSkip={() => {
                updateTab(tabID, { detectedPreset: undefined });
                navigate("home:overview");
              }}
            />
          );
        }
        return <SetupDone navigate={navigate} />;

      case "review:all":
      case "review:suggestions":
      case "review:source":
      case "review:translations":
        return contextOnly ? (
          <ReviewDigestPage tabID={tabID} row={address.detail} onNavigate={navigate} />
        ) : (
          <ReviewPage
            // Another address opens the list anew.
            key={`${reviewEntry.current} ${effectiveView}`}
            tabID={tabID}
            kind={REVIEW_KINDS[page!]}
            row={address.detail}
            scope={reviewScope ?? undefined}
            languages={languages}
            onOpenDocument={handleOpenDocument}
            onNavigate={navigate}
          />
        );

      case "content:documents":
        return (
          <DocumentsPage
            tabID={tabID}
            onNavigate={navigate}
            onOpenDocument={handleOpenDocument}
            languageOf={(file) =>
              readIn &&
              collectionLanguages(activeTab.project, file.collection ?? "").includes(readIn)
                ? readIn
                : undefined
            }
            setupPending={!!activeTab.isEmpty || !!activeTab.detectedPreset}
          />
        );

      case "content:languages":
        return (
          <LanguagesPage
            tabID={tabID}
            project={history.project}
            hasTargetLanguages={languages}
            onUpdate={updateProject}
            onBringUpToDate={handleBringUpToDate}
            onOpenSettings={navigate}
            onOpenReview={() => handleOpenReview()}
            onOpenChecks={() => navigate("content:checks")}
          />
        );

      case "content:checks":
        return (
          <ChecksPanel
            tabID={tabID}
            onOpenContext={handleOpenContext}
            onOpenDocument={handleOpenDocument}
          />
        );

      case "content:document":
        if (!target) return null;
        return (
          <DocumentPage
            tabID={tabID}
            project={activeTab.project}
            at={target.at}
            back={target.back}
            onNavigate={navigate}
            onLanguage={setReadIn}
          />
        );

      case "content:run":
        // Catch up is language work: on a project whose saved recipe
        // declares no target language, a convergence request opens the
        // selected job instead of the Catch up view.
        if (!address.detail && runnerState && (!runnerState.converge || languages)) {
          return (
            <RunnerPage
              tabID={tabID}
              flowName={runnerState.flowName}
              flow={runnerState.flow}
              project={history.project}
              autoRun={runnerState.runId !== launchedRunIdRef.current}
              scopePaths={runnerState.scopePaths}
              scopeLabel={runnerState.scopeLabel}
              converge={runnerState.converge}
              onOpenReview={handleOpenReview}
              onNavigate={navigate}
              onLaunched={() => {
                launchedRunIdRef.current = runnerState.runId;
              }}
              onClose={() => {
                setRunnerState(null);
                navigate(runnerState.back);
              }}
            />
          );
        }
        // View-only runner for a job selected from the feed (no runnerState).
        return (
          <RunnerViewFallback
            jobID={address.detail}
            tabID={tabID}
            project={history.project}
            navigate={navigate}
            onOpenReview={handleOpenReview}
          />
        );

      case "context:explore":
        // The explorer reads the project's files; the atlas reads the context.
        if (contextOnly) return <ContextAtlasView tabID={tabID} />;
        return (
          <ContextExplorerView
            key={contextEntry.current}
            tabID={tabID}
            projectName={history.project.name}
            pin={contextPin ?? undefined}
            onOpenText={(at) => navigate(documentView(at, "context:explore"))}
            onOpenAtlas={() => navigate("context:atlas")}
          />
        );

      case "context:atlas":
        return (
          <ContextAtlasView
            tabID={tabID}
            onOpenEvidence={contextOnly ? undefined : (path) => handleOpenContext({ path })}
            onBack={() => navigate("context:explore")}
          />
        );

      case "context:terms":
        return <TermsPage tabID={tabID} />;

      case "context:rules":
        return <RulesPage tabID={tabID} onNavigate={navigate} />;

      case "context:voice":
        return <VoicePage tabID={tabID} />;

      case "context:memory":
        return (
          <MemoriesPage
            tabID={tabID}
            // An approved answer names the unit it was approved for; Explore is
            // where that unit's governance is read.
            onOpenUnit={contextOnly ? undefined : (path) => handleOpenContext({ path })}
          />
        );

      case "settings:general":
        return (
          <ProjectSettingsPage
            tabID={tabID}
            project={history.project}
            onUpdate={updateProject}
            pluginIssues={activeTab.pluginIssues}
            onNavigate={navigate}
          />
        );

      case "settings:files":
        return (
          <ProjectContentPage
            tabID={tabID}
            project={history.project}
            displayName={activeTab.info.name}
            onUpdate={updateProject}
            onRunFlow={handleRunFlow}
            onOpenReview={handleOpenReview}
            onOpenPoint={handleOpenContext}
            hasTargetLanguages={languages}
          />
        );

      case "settings:assistants":
        return (
          <PageContainer width="standard">
            <AssistantsPage
              tabID={tabID}
              projectName={contextOnly ? activeTab.info.name : history.project.name}
              onShowReads={() => navigate("settings:reads")}
              onOpenSession={(id) => navigate(id ? `home:activity:${id}` : "home:activity")}
            />
          </PageContainer>
        );

      case "settings:reads":
        return (
          <PageContainer width="standard">
            <AssistantPanel tabID={tabID} onBack={() => navigate("settings:assistants")} />
          </PageContainer>
        );

      case "settings:flows":
        return (
          <FlowsPage
            tabID={tabID}
            projectFlows={history.project.flows}
            onRunFlow={handleRunFlow}
            onFlowChange={(name, spec) => {
              updateProject({
                ...history.project,
                flows: { ...history.project.flows, [name]: spec },
              });
            }}
            onFlowDelete={(name) => {
              const { [name]: _, ...rest } = history.project.flows ?? {};
              updateProject({ ...history.project, flows: rest });
            }}
          />
        );

      case "settings:sharing":
        return (
          <PageContainer width="standard">
            <SharePanel
              tabID={tabID}
              projectName={contextOnly ? activeTab.info.name : history.project.name}
              contextOnly={contextOnly}
            />
          </PageContainer>
        );

      case undefined:
        if (!contextOnly) {
          return (
            <PageContainer width="wide">
              <PageHeaderShape />
              <RowsShape />
            </PageContainer>
          );
        }
        // The place has no page here, which only a project with no folder on
        // this machine leaves empty.
        return (
          <PageContainer width="narrow" data-slot="no-folder">
            <EmptyState
              title={t("Nothing to show without the project's folder")}
              description={t(
                "This page reads the project's files. Clone the repository on this machine and open its folder.",
              )}
              action={
                <Button size="sm" variant="outline" onClick={() => navigate("context")}>
                  Open its context
                </Button>
              }
            />
          </PageContainer>
        );

      default:
        return null;
    }
  })();

  return (
    <div className="flex h-full min-h-0 flex-col">
      {contextOnly && (
        <div className="shrink-0 border-b border-border bg-muted/30 px-6 py-2 text-xs text-muted-foreground">
          No copy of {activeTab.info.name} is on this machine. Its context is readable here; its
          content is not. Clone the repository and run Kapi in it to reunite the two.
        </div>
      )}
      <div className="min-h-0 flex-1">
        <PlaceFrame
          place={place}
          page={page}
          facts={facts}
          onNavigate={navigate}
          heatmap={heatmap}
          actions={
            place === "settings" && (
              <Button
                size="sm"
                variant="ghost"
                data-slot="open-app-settings"
                onClick={() => navigate("all:settings")}
              >
                <AppWindow size={14} />
                App settings
              </Button>
            )
          }
        >
          {/* A single project that cannot be opened (a recipe whose formats
              come from a plugin that is not installed, issue #4) shows a
              recoverable install prompt instead of crashing the webview. The
              key includes pluginsResolved, so a successful install remounts
              the page. */}
          <ProjectErrorBoundary
            key={`${tabID}:${shown}:${activeTab.pluginsResolved}`}
            pluginIssues={activeTab.pluginIssues}
            onNavigate={navigate}
          >
            <ProjectPictures tabID={tabID}>{content}</ProjectPictures>
          </ProjectErrorBoundary>
        </PlaceFrame>
      </div>
    </div>
  );
}
