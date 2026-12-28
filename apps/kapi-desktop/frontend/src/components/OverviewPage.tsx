// Home of a project: the page its tab opens on, in the overview shape
// (packages/ui/docs/page-patterns.md). It answers what the project needs from
// the person and what changed in it. At the side stand its languages, its files
// and what the last check found, each leading to the page that holds them.
//
// "Needs you" counts what Review lists, from the same reads (useWaiting), so the
// two never disagree. The rest renders from one read, OverviewSummary (see
// useOverviewSummary). Findings come from the last checks run over the whole
// project: the page runs one the first time it opens a tab that has none, and
// again when the person asks.
//
// "Deeper look with AI" reads the files with the connected model and files what
// it proposes as suggestions, which Review then asks about. With no model
// connected the button opens the Connect your AI card in its place.

import { useEffect, useState } from "react";
import { useMutation, useMutationState, useQuery, useQueryClient } from "@tanstack/react-query";
import { Play, RefreshCw, Sparkles } from "lucide-react";
import {
  Button,
  ErrorNotice,
  LoadingFrame,
  LoadingSpinner,
  RowsShape,
  SubtitleShape,
  TextShape,
  PageContainer,
  PageHeader,
  ScrollArea,
  StatRow,
  type StatItem,
  useOptionalGuide,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import {
  FilesList,
  NeedsYou,
  NeedsYouShape,
  OverviewSteps,
  ReadLine,
  type PausedWork,
  type QueueCounts,
  type QueueFilter,
  type ScreenTarget,
} from "@neokapi/project-screens";
import { api } from "../hooks/useApi";
import { ConnectAICard } from "./ConnectAICard";
import { qk } from "../lib/queryKeys";
import { desktopView } from "../lib/screenTargets";
import { useConvergence, type ConvergenceRead } from "../hooks/useConvergence";
import { useOverviewSummary } from "../hooks/useOverviewSummary";
import { useProjectKey } from "../hooks/useProjectKey";
import { useWaiting } from "../hooks/useWaiting";
import { AddFilesButton } from "./DocumentsPage";
import { HomeLanguages } from "./HomeLanguages";
import { WhatChanged } from "./WhatChanged";
import { GUIDE_IDS } from "../guide/guides";
import type {
  ContextFeed,
  DeeperLookModel,
  DeeperLookResult,
  OverviewSummary,
  RecycledNote,
} from "../types/api";

/** The tabs the Overview has run a first check for in this session. */
const autoChecked = new Set<string>();

/** How long the deeper look's result line stays, in milliseconds. */
export const DEEPER_LOOK_RESULT_MS = 6000;

/** What the deeper look's row shows. */
export interface DeeperLookState {
  /** The model a run asks; null when none is connected. */
  model: string | null;
  /** Whether a model is connected is not known yet; the button waits. */
  pending?: boolean;
  /** A run is in progress. */
  running?: boolean;
  /** The run that just ended, shown for a few seconds. */
  result?: DeeperLookResult | null;
  error?: unknown;
}

/** Whether an error is the refusal for a project with no model to ask. */
function noModelError(error: unknown): boolean {
  return /no AI provider configured/.test(String((error as Error)?.message ?? error));
}

/** Answers already read, for Storybook and tests, which reach no backend. */
export interface GivenOverview {
  summary: OverviewSummary;
  waiting?: QueueCounts;
  feed?: ContextFeed;
  convergence?: ConvergenceRead;
}

export interface OverviewPageProps {
  tabID: string;
  /** The project's name, the page title. */
  projectName: string;
  /** Whether the project declares a target language. One without has no languages block. */
  languages: boolean;
  given?: GivenOverview;
  /** Pre-loaded deeper look model, for Storybook and tests. */
  deeperLookModel?: DeeperLookModel;
  /** Go to another page of the project: "content:checks", "home:activity", … */
  onNavigate: (view: string) => void;
  /** Open Review on what waits, narrowed to a kind and a language. */
  onOpenReview: (to: QueueFilter) => void;
  /**
   * The project waits to be set up: its folder is empty, or it matches a
   * preset. The files' empty state then leads to the page that sets it up.
   */
  setupPending?: boolean;
  /** What stops work on the project, drawn above the rest (OverviewNotices). */
  notices?: React.ReactNode;
}

/** What the page shows under its title until the summary is there. */
function OverviewBodyShape() {
  return (
    <LoadingFrame className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_21rem] lg:items-start">
      <div className="min-w-0 space-y-8">
        <div className="space-y-2">
          <TextShape size="xs" className="w-20" />
          <NeedsYouShape />
        </div>
        <div className="space-y-2">
          <TextShape size="xs" className="w-28" />
          <RowsShape look="card" rows={4} mark="icon" second trail />
        </div>
      </div>
      <div className="min-w-0 space-y-2">
        <TextShape size="xs" className="w-20" />
        <RowsShape look="card" rows={3} trail />
      </div>
    </LoadingFrame>
  );
}

/** The hint for a connected assistant that has files to update. */
function AssistantFilesNotice({ onOpen }: { onOpen: () => void }) {
  return (
    <div
      data-slot="assistant-files"
      className="flex items-center gap-3 rounded-lg border border-border px-4 py-2.5"
    >
      <RefreshCw size={16} aria-hidden className="shrink-0 text-muted-foreground" />
      <p className="min-w-0 flex-1 text-sm">
        Update the assistant's files with{" "}
        <code className="font-mono text-xs" translate="no">
          kapi connect
        </code>
      </p>
      <Button size="sm" variant="outline" data-slot="assistant-files-open" onClick={onOpen}>
        Open Assistants
      </Button>
    </div>
  );
}

export function OverviewPage({
  tabID,
  projectName,
  languages,
  given,
  deeperLookModel: givenModel,
  onNavigate,
  onOpenReview,
  setupPending,
  notices,
}: OverviewPageProps) {
  const guide = useOptionalGuide();
  const qc = useQueryClient();
  const key = qk.overviewSummary(tabID);
  const { summary, error, syncing } = useOverviewSummary(tabID, given?.summary);

  const dismissSteps = useMutation({
    mutationFn: () => api.dismissOverviewSteps(tabID),
    onSettled: () => qc.invalidateQueries({ queryKey: key }),
  });

  // The run outlives the page: a person who comes back finds it still running,
  // or why it failed, rather than a page that knows of no check.
  const runKey = ["run-checks", tabID];
  const run = useMutation({
    mutationKey: runKey,
    gcTime: Infinity,
    mutationFn: (by: "person" | "app") =>
      (by === "app" ? api.runFirstChecks : api.runChecks)(tabID, {
        id: "",
        name: "",
        languages: summary?.target_languages ?? [],
      }),
    onSettled: () => qc.invalidateQueries({ queryKey: key }),
  });
  const runs = useMutationState({
    filters: { mutationKey: runKey, exact: true },
    select: (mutation) => mutation.state,
  });
  const lastRun = runs[runs.length - 1];
  const running = lastRun?.status === "pending";

  // A tab that has not been checked in this session is checked once, as soon
  // as the files are read, so the findings count is there when the page is. This
  // run is the app's own: it does not take the person's step "Check the files".
  useEffect(() => {
    if (given || !summary || syncing || running) return;
    if (summary.findings !== null || summary.files === 0 || autoChecked.has(tabID)) return;
    autoChecked.add(tabID);
    run.mutate("app");
  }, [given, summary, syncing, running, run, tabID]);

  const read = useConvergence(tabID, {}, languages && !given);
  const standing = given ? given.convergence : read;

  const navigate = (target: ScreenTarget) => onNavigate(desktopView(target));

  if (!summary) {
    return (
      <PageContainer width="wide">
        <PageHeader help="overview" title={projectName} subtitle={!error && <SubtitleShape />} />
        {error ? (
          <ErrorNotice error={error} title={t("The project could not be read")} />
        ) : (
          <OverviewBodyShape />
        )}
      </PageContainer>
    );
  }

  return (
    <ScrollArea className="h-full">
      <PageContainer width="wide" data-slot="overview" className="space-y-8">
        <div className="flex flex-col gap-5">
          <PageHeader
            help="overview"
            className="mb-0"
            title={projectName}
            subtitle={<ReadLine summary={summary} />}
            actions={
              <Button
                size="sm"
                variant="outline"
                data-slot="overview-run"
                disabled={running || summary.files === 0}
                onClick={() => run.mutate("person")}
              >
                {running ? <LoadingSpinner size="sm" /> : <Play size={14} />}
                {running ? <>Checking</> : <>Run on everything</>}
              </Button>
            }
          />
          {lastRun?.status === "error" && (
            <ErrorNotice error={lastRun.error} title={t("The checks did not run")} />
          )}
          {notices}
          {summary.assistant === "outdated" && (
            <AssistantFilesNotice onOpen={() => navigate({ kind: "connect-assistant" })} />
          )}
        </div>

        <div className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_21rem] lg:items-start">
          <div className="min-w-0 space-y-8">
            {summary.files === 0 && (
              <section data-slot="overview-files">
                <FilesList
                  rows={summary.file_rows}
                  setupPending={setupPending}
                  addFiles={<AddFilesButton tabID={tabID} />}
                  navigate={navigate}
                />
              </section>
            )}
            {summary.steps && summary.steps.length > 0 && (
              <OverviewSteps
                steps={summary.steps}
                onRun={() => run.mutate("person")}
                running={running}
                onDismiss={given ? undefined : () => dismissSteps.mutate()}
                onGuide={guide ? () => guide.start(GUIDE_IDS.project) : undefined}
                navigate={navigate}
              />
            )}
            <div className="space-y-3">
              <Waiting
                tabID={tabID}
                languages={languages}
                given={given}
                paused={languages ? pausedWork(standing, onNavigate) : []}
                onOpenReview={onOpenReview}
              />
              <DeeperLook
                tabID={tabID}
                given={givenModel}
                disabled={summary.files === 0}
                onDone={() => {
                  void qc.invalidateQueries({ queryKey: key });
                  void qc.invalidateQueries({ queryKey: qk.rulesDecide(tabID) });
                }}
              />
            </div>
            <Changed
              tabID={tabID}
              given={given?.feed}
              recycled={standing?.plan?.recycled}
              onNavigate={onNavigate}
            />
          </div>
          <aside className="min-w-0 space-y-6">
            {languages && (
              <HomeLanguages
                report={standing?.convergence ?? null}
                error={standing?.derivationError}
                onOpen={() => onNavigate("content:languages")}
              />
            )}
            <Counts summary={summary} running={running} onNavigate={onNavigate} />
          </aside>
        </div>
      </PageContainer>
    </ScrollArea>
  );
}

/** What a person decides next, counted as Review lists it. */
function Waiting({
  tabID,
  languages,
  given,
  paused,
  onOpenReview,
}: {
  tabID: string;
  languages: boolean;
  given?: GivenOverview;
  paused: readonly PausedWork[];
  onOpenReview: (to: QueueFilter) => void;
}) {
  const { counts, looking, error } = useWaiting(tabID, languages, given?.waiting);
  return (
    <NeedsYou
      counts={counts}
      looking={looking ?? given?.summary.looking}
      error={error}
      paused={paused}
      link={(to, props) => <button type="button" onClick={() => onOpenReview(to)} {...props} />}
    />
  );
}

/** What keeps the project's translations standing still until a person acts. */
function pausedWork(
  read: ConvergenceRead | undefined,
  onNavigate: (view: string) => void,
): PausedWork[] {
  const act = (label: string, view: string) => (
    <Button
      variant="link"
      size="sm"
      className="h-auto p-0 text-xs"
      onClick={() => onNavigate(view)}
    >
      {label}
    </Button>
  );
  if (!read) return [];
  if (read.filesMissing) {
    return [
      {
        id: "files-missing",
        title: t("Project files are missing or moved"),
        detail: t("Reopen the project to continue."),
      },
    ];
  }
  const paused: PausedWork[] = [];
  if (read.lastRunError && read.lastRunError.kind !== "canceled") {
    paused.push({
      id: "run",
      title: t("The last run failed"),
      action: act(t("Languages"), "content:languages"),
    });
  }
  if (read.plan?.plan?.no_targets) {
    paused.push({
      id: "no-targets",
      title: t("No target folder set"),
      action: act(t("Set target folder"), "settings:files"),
    });
  }
  return paused;
}

/** The project's newest sessions, each opening in Activity. */
function Changed({
  tabID,
  given,
  recycled,
  onNavigate,
}: {
  tabID: string;
  given?: ContextFeed;
  recycled?: RecycledNote;
  onNavigate: (view: string) => void;
}) {
  const { key, isPending, error } = useProjectKey(tabID, !given);
  // A project the workspace holds no context for has recorded nothing.
  const none = !isPending && !error && !key;
  return (
    <WhatChanged
      projectKey={key}
      error={error}
      feed={given ?? (none ? NO_FEED : undefined)}
      recycled={recycled}
      onOpen={(session) => onNavigate(session ? `home:activity:${session}` : "home:activity")}
    />
  );
}

const NO_FEED: ContextFeed = { groups: [], truncated: false, read_only: false };

/**
 * The project's files and what the last check found in them, each leading to its
 * page. Before a first check there is nothing found and nothing ruled out, so it
 * says that in place of a number.
 */
function Counts({
  summary,
  running,
  onNavigate,
}: {
  summary: OverviewSummary;
  running: boolean;
  onNavigate: (view: string) => void;
}) {
  const { files, findings } = summary;
  const items: StatItem[] = [
    {
      id: "files",
      value: files,
      label: t("{count, plural, one {file} other {files}}", "a count on the Overview", {
        count: files,
      }),
      onClick: () => onNavigate("content:documents"),
    },
  ];
  if (findings !== null) {
    items.push({
      id: "findings",
      value: findings,
      label: t("{count, plural, one {finding} other {findings}}", "a count on the Overview", {
        count: findings,
      }),
      tone: findings > 0 ? "warning" : "default",
      hint: running ? t("Checking") : undefined,
      onClick: () => onNavigate("content:checks"),
    });
  }
  return (
    <div className="flex flex-wrap items-center gap-x-7 gap-y-3">
      <StatRow data-slot="overview-counts" items={items} />
      {findings === null && files > 0 && (
        <span data-slot="overview-unchecked" className="text-xs text-muted-foreground">
          {running ? t("Checking") : t("Not checked yet")}
        </span>
      )}
    </div>
  );
}

/** The deeper look, with the card that connects a model when there is none. */
function DeeperLook({
  tabID,
  given,
  disabled,
  onDone,
}: {
  tabID: string;
  given?: DeeperLookModel;
  disabled: boolean;
  onDone: () => void;
}) {
  const qc = useQueryClient();
  const modelKey = qk.deeperLookModel(tabID);
  const modelQuery = useQuery({
    queryKey: modelKey,
    queryFn: () => api.deeperLookModel(tabID),
    enabled: !given,
  });
  const model = given ?? modelQuery.data ?? null;
  const [connectOpen, setConnectOpen] = useState(false);
  const [result, setResult] = useState<DeeperLookResult | null>(null);
  const look = useMutation({
    mutationFn: () => api.deeperLook(tabID),
    onMutate: () => setResult(null),
    onSuccess: (res) => {
      if (res) setResult(res);
    },
    onError: (error) => {
      if (noModelError(error)) {
        void qc.invalidateQueries({ queryKey: modelKey });
        setConnectOpen(true);
      }
    },
    onSettled: onDone,
  });
  useEffect(() => {
    if (!result) return;
    const id = setTimeout(() => setResult(null), DEEPER_LOOK_RESULT_MS);
    return () => clearTimeout(id);
  }, [result]);
  return (
    <>
      <DeeperLookRow
        state={{
          model: model?.connected ? (model.model ?? model.provider ?? "") : null,
          pending: model === null,
          running: look.isPending,
          result,
          error: look.error && !noModelError(look.error) ? look.error : undefined,
        }}
        disabled={disabled}
        onRun={() => {
          // Until the backend says whether a model is connected, a click has
          // nothing to run and nothing to offer.
          if (model === null) return;
          if (!model.connected) setConnectOpen((open) => !open);
          else look.mutate();
        }}
      />
      {connectOpen && model && !model.connected && (
        <ConnectAICard
          description={t(
            "Pick the model kapi reads your files with. You can change it any time in App settings.",
          )}
          onConfigured={() => {
            setConnectOpen(false);
            void qc.invalidateQueries({ queryKey: ["ai"] });
          }}
        />
      )}
    </>
  );
}

/**
 * The deeper look's button and its one line: what it does, the model it is
 * reading with while it runs, and what it filed for a few seconds after.
 */
export function DeeperLookRow({
  state,
  disabled,
  onRun,
}: {
  state: DeeperLookState;
  disabled?: boolean;
  onRun: () => void;
}) {
  const { model, pending, running, result, error } = state;
  let line: React.ReactNode = t("Reads your files with the connected model and suggests rules.");
  if (running) line = null;
  else if (result && result.filed > 0) {
    line = t(
      "{count, plural, one {# new suggestion} other {# new suggestions}} from {model}",
      "after the deeper look on the Overview",
      { count: result.filed, model: result.model },
    );
  } else if (result) line = t("Nothing more to suggest");
  return (
    <div className="space-y-2 pt-2">
      <div data-slot="overview-deeper-look" className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Button
          size="sm"
          variant="outline"
          data-slot="overview-deeper-look-run"
          data-connected={model !== null}
          disabled={pending || running || disabled}
          onClick={onRun}
        >
          {running ? <LoadingSpinner size="sm" /> : <Sparkles size={14} />}
          {running ? (
            t("Reading with {model}", "the deeper look's button while it runs", {
              model: model ?? "",
            })
          ) : (
            <>Deeper look with AI</>
          )}
        </Button>
        {line && (
          <span
            data-slot="overview-deeper-look-line"
            data-result={result ? "done" : undefined}
            aria-live="polite"
            className="text-xs text-muted-foreground"
          >
            {line}
          </span>
        )}
      </div>
      {!!error && <ErrorNotice error={error} title={t("The deeper look did not run")} />}
    </div>
  );
}
