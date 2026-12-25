import { useState } from "react";
import { FolderOpen, Lock, Plus } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  NEEDS_YOU_COVER,
  NeedsYouFrame,
  NeedsYouPaused,
  NeedsYouRow,
  waitingLabel,
} from "@neokapi/project-screens";
import {
  Badge,
  Button,
  ErrorNotice,
  PageContainer,
  PageHeader,
  SectionHeading,
  SimpleTooltip,
} from "@neokapi/ui-primitives";
import { useShortenHome } from "../hooks/useShortenHome";
import { ConnectAICard } from "./ConnectAICard";
import { RemoveProjectDialog } from "./RemoveProjectDialog";
import { StartHere } from "./StartHere";
import { WhatChanged } from "./WhatChanged";
import { WorkspaceConflicts } from "./WorkspaceConflicts";
import { WorkspaceProjectRow, lastSegment } from "./WorkspaceProjectRow";
import { WorkspaceRules } from "./WorkspaceRules";
import type {
  AIDetectionResult,
  ContextFeed,
  KeptConflict,
  WorkspaceHome,
  WorkspaceProject,
  WorkspaceRule,
} from "../types/api";

interface AppHomeProps {
  /** The workspace and the projects it holds, null while it is being read. */
  workspace: WorkspaceHome | null;
  /** Why the workspace could not be read, when it could not. */
  workspaceError?: unknown;
  /** Pre-loaded feed for Storybook and tests, which reach no backend. */
  feed?: ContextFeed;
  /** Pre-loaded workspace rules for Storybook and tests, which reach no backend. */
  workspaceRules?: WorkspaceRule[];
  /** The Get started card was hidden. */
  startHereDismissed: boolean;
  onDismissStartHere: () => void;
  /** A project tab is open, so Get started can tour it. */
  hasOpenProject: boolean;
  /** Open Review on what waits in a project. */
  onOpenReview: (project: WorkspaceProject) => void;
  /** Open Activity over every project: on one session, or on the newest. */
  onOpenActivity: (session?: string) => void;
  /** Open a project from one of its checkouts, by recipe path. */
  onOpenCheckout: (recipe: string) => void;
  /** Open a project with no checkout here, on its context alone. */
  onOpenContext: (key: string) => void;
  /** Remove a project and the context the workspace holds for it. */
  onForgetProject: (key: string) => Promise<void> | void;
  onNewProject: () => void;
  onOpenProject: () => void;
  onCreateSampleProject: (name: string) => void | Promise<void>;
  /** Pre-loaded AI detection for Storybook/tests — forwarded to ConnectAICard. */
  aiDetection?: AIDetectionResult;
  /** Pre-loaded .kpz document conflicts for Storybook and tests. */
  documentConflicts?: KeptConflict[];
}

/**
 * Home with "All projects" picked, in the overview shape (packages/ui/docs/page-patterns.md):
 * what needs the person, a row for each project with something waiting, what
 * changed in any of them, and the projects.
 *
 * Every project kapi has run in is listed, whichever surface ran it. A
 * repository set up from a terminal appears without anyone opening it in the
 * app, and a folder opened here joins the same list.
 */
export function AppHome({
  workspace,
  workspaceError,
  feed,
  workspaceRules,
  startHereDismissed,
  onDismissStartHere,
  hasOpenProject,
  onOpenReview,
  onOpenActivity,
  onOpenCheckout,
  onOpenContext,
  onForgetProject,
  onNewProject,
  onOpenProject,
  onCreateSampleProject,
  aiDetection,
  documentConflicts,
}: AppHomeProps) {
  const [removing, setRemoving] = useState<WorkspaceProject | null>(null);
  const projects = workspace?.projects ?? [];
  // On a first visit nothing is registered, so Get started comes first and
  // the sections that would only say "nothing yet" wait until there is a
  // project to fill them.
  const empty = !workspaceError && !!workspace && projects.length === 0;
  const startHere = !startHereDismissed && (
    <StartHere
      onDismiss={onDismissStartHere}
      onCreateSampleProject={onCreateSampleProject}
      hasOpenProject={hasOpenProject}
    />
  );
  const projectsSection = (
    <Projects
      workspace={workspace}
      error={workspaceError}
      onNew={onNewProject}
      onOpen={onOpenProject}
      onOpenCheckout={onOpenCheckout}
      onOpenContext={onOpenContext}
      onRemove={setRemoving}
    />
  );

  return (
    <PageContainer width="wide" data-slot="app-home" className="flex flex-col gap-8">
      <PageHeader
        help="your-context"
        className="mb-0"
        title={t("All projects")}
        actions={
          <>
            {workspace?.location && <WorkspaceLocation location={workspace.location} />}
            {workspace?.read_only && (
              <SimpleTooltip
                content={t(
                  "This workspace is open for reading only, so nothing new registers here.",
                )}
              >
                <Badge
                  variant="outline"
                  data-slot="workspace-read-only"
                  tabIndex={0}
                  className="text-[11px] font-normal text-muted-foreground"
                >
                  <Lock aria-hidden />
                  Read only
                </Badge>
              </SimpleTooltip>
            )}
          </>
        }
      />

      {/* A .kpz document whose other version did not land, in a project or in
          none: decided here, so one outside every project has a place. */}
      <div className="empty:hidden">
        <WorkspaceConflicts conflicts={documentConflicts} />
      </div>

      {empty && startHere}

      {/* The projects stand at the side of what needs the person and what
          changed; with none yet they carry the page alone. */}
      {empty ? (
        projectsSection
      ) : (
        <div className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_24rem] lg:items-start">
          <div className="min-w-0 space-y-8">
            {workspace && <Waiting projects={projects} onOpen={onOpenReview} />}
            {!workspaceError && (
              <WhatChanged projectKey={null} feed={feed} onOpen={onOpenActivity} />
            )}
          </div>
          <aside className="min-w-0 space-y-8">
            {projectsSection}
            <WorkspaceRules rules={workspaceRules} />
          </aside>
        </div>
      )}

      {!empty && startHere}

      <RemoveProjectDialog
        project={removing}
        onClose={() => setRemoving(null)}
        onConfirm={onForgetProject}
      />

      {/* First-run: connect an AI provider. The card renders only when no
          provider is configured anywhere, and disappears once one is. */}
      <div className="empty:hidden">
        <ConnectAICard detection={aiDetection} />
      </div>
    </PageContainer>
  );
}

/** Every project kapi has run in, from any surface. */
function Projects({
  workspace,
  error,
  onNew,
  onOpen,
  onOpenCheckout,
  onOpenContext,
  onRemove,
}: {
  workspace: WorkspaceHome | null;
  error?: unknown;
  onNew: () => void;
  onOpen: () => void;
  onOpenCheckout: (recipe: string) => void;
  onOpenContext: (key: string) => void;
  onRemove: (project: WorkspaceProject) => void;
}) {
  const projects = workspace?.projects ?? [];
  return (
    <section data-slot="home-projects" aria-labelledby="home-projects-heading">
      <div className="mb-1 flex items-center justify-between gap-3">
        <div id="home-projects-heading">
          <SectionHeading>Projects</SectionHeading>
        </div>
        <div className="flex items-center gap-1">
          <Button variant="ghost" size="sm" onClick={onNew}>
            <Plus size={14} />
            New project
          </Button>
          <Button variant="ghost" size="sm" onClick={onOpen}>
            <FolderOpen size={14} />
            Open a folder
          </Button>
        </div>
      </div>

      {error ? (
        <ErrorNotice error={error} title="Your workspace could not be read" />
      ) : projects.length > 0 ? (
        <div className="divide-y divide-border/50">
          {projects.map((project) => (
            <WorkspaceProjectRow
              key={project.key}
              project={project}
              onOpenCheckout={onOpenCheckout}
              onOpenContext={onOpenContext}
              onRemove={onRemove}
            />
          ))}
        </div>
      ) : (
        workspace && (
          <p className="text-sm text-muted-foreground">
            Nothing here yet. Projects appear as soon as kapi runs in them, whether you open one
            here or run{" "}
            <code className="font-mono text-xs" translate="no">
              kapi
            </code>{" "}
            in a folder.
          </p>
        )
      )}
    </section>
  );
}

/**
 * What waits in Review, a row for each project, the most first. A project whose
 * data this build cannot open has nothing to review until that is solved, so it
 * says why instead.
 */
function Waiting({
  projects,
  onOpen,
}: {
  projects: readonly WorkspaceProject[];
  onOpen: (project: WorkspaceProject) => void;
}) {
  const unreadable = projects.filter((p) => p.context?.unreadable);
  const waiting = projects
    .map((project) => ({
      project,
      count: project.context?.unreadable
        ? 0
        : (project.context?.suggested ?? 0) + (project.context?.conflicts ?? 0),
    }))
    .filter((row) => row.count > 0)
    .sort((a, b) => b.count - a.count);
  return (
    <NeedsYouFrame
      total={waiting.length > 1 ? waiting.reduce((n, row) => n + row.count, 0) : undefined}
    >
      {waiting.map(({ project, count }) => (
        <NeedsYouRow key={project.key} count={count} data-project={project.key}>
          <button type="button" className={NEEDS_YOU_COVER} onClick={() => onOpen(project)}>
            <span translate="no">{project.name}</span>
          </button>
          <span className="text-xs text-muted-foreground">{waitingLabel("suggestion", count)}</span>
        </NeedsYouRow>
      ))}
      {unreadable.map(({ key, name, context }) => (
        <NeedsYouPaused
          key={key}
          title={name}
          detail={
            context?.newer
              ? t("A newer version of kapi wrote its data. Update Kapi Desktop to open it.")
              : context?.unreadable
          }
        />
      ))}
    </NeedsYouFrame>
  );
}

/**
 * Where the workspace is, as a value: the last segment of its directory in a
 * mono chip, and the whole path in the tooltip.
 */
function WorkspaceLocation({ location }: { location: string }) {
  const shortenHome = useShortenHome();
  return (
    <SimpleTooltip
      content={
        <span className="block max-w-80">
          {t("Where Kapi stores the context of every project you work on")}
          <span className="mt-0.5 block font-mono break-all" translate="no">
            {shortenHome(location)}
          </span>
        </span>
      }
    >
      <span
        data-slot="workspace-location"
        tabIndex={0}
        translate="no"
        className="max-w-40 truncate rounded-md border border-border/70 px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground"
      >
        {lastSegment(location)}
      </span>
    </SimpleTooltip>
  );
}
