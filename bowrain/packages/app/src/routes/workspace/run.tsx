// One run of the drafting: how far each language is, why it stopped, and what
// the reader can do about that.

import { useEffect, type ReactNode } from "react";
import { Link, useNavigate, useParams, useRouteContext } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ConvergenceRunView,
  ErrorNotice,
  RunSkeleton,
  useApi,
  useCallerPermissions,
  type ConvergenceRun,
  type ConvergenceRunModel,
} from "@neokapi/ui";
import {
  Alert,
  AlertDescription,
  AlertTitle,
  Button,
  PageContainer,
  PageHeader,
  When,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { useConvergenceRunEvents } from "../../hooks/useConvergenceRunEvents";
import { usePlatform } from "../../platform";
import { convergenceRunQueryOptions, translationDashboardQueryOptions } from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { inProject, useProjectScope } from "../project-scope";
import { useCreditsRemedy } from "./credits";
import { TryAgain, pauseReason, pauseRemedy, sourceRemedy } from "./drafting";
import type { ScreensScope } from "./project-screens-port";

/** How often a run is read again on a host that has no live events. */
const POLL_MS = 5_000;

/** What started a run, or undefined when it took up work it found. */
function startedBy(trigger: string): string | undefined {
  switch (trigger) {
    case "manual":
      return t("Started by hand");
    case "cli":
      return t("Started with kapi");
    case "push":
      return t("After a push");
    case "preview":
      return t("For a preview");
    case "upload":
      return t("After an upload");
    case "fetch":
      return t("After a fetch");
    case "review":
      return t("After a review");
    case "source-change":
      return t("After a change to the source text");
    case "recheck":
      return t("Checked again");
    case "try-again":
      return t("Tried again");
    case "drafting":
      return t("Drafting was turned on");
    case "hold_released":
      return t("After a pause");
    default:
      return undefined;
  }
}

/** The run as its record holds it. */
function recorded(run: ConvergenceRun): ConvergenceRunModel {
  const done = run.state !== "running";
  const locales = run.locales ?? [];
  const rows = locales.map((l) => ({
    locale: l.locale,
    units: l.units ?? 0,
    done: l.produced ?? 0,
    viaMemory: l.via_memory ?? 0,
    viaAI: l.via_ai ?? 0,
    viaDraft: l.via_drafts ?? 0,
    state: done ? ("done" as const) : ("running" as const),
  }));
  const failing = Object.fromEntries(locales.map((l) => [l.locale, l.failing_checks ?? 0]));
  return {
    passes: rows.length
      ? [
          {
            pass: Math.max(run.passes, 1),
            maxPasses: 0,
            rows,
            failingChecks: run.failing_checks,
            failing,
          },
        ]
      : [],
    done,
  };
}

/**
 * Whether the translations can be checked again from here: the run did what it
 * could, and nothing but a person holds the rest.
 */
function checkable({ state, stall_reason: reason }: ConvergenceRun): boolean {
  if (state !== "parked" && state !== "converged") return false;
  if (reason === "no_target_locales") return false;
  return !pauseReason(reason) || reason === "needs_person";
}

/** What a run came to that the reader should know, and what they can do about it. */
function RunNotice({
  run,
  scope,
  manages,
}: {
  run: ConvergenceRun;
  scope: ScreensScope;
  manages: boolean;
}) {
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const params = { workspace: scope.ws };
  const search = inProject(scope.projectId, scope.stream);
  const reason = run.stall_reason;
  const { role } = activeWorkspace;
  const credits = useCreditsRemedy(scope.ws, role, reason === "needs_credits");
  const drafted = (run.locales ?? []).reduce((sum, l) => sum + (l.produced ?? 0), 0);

  let title: string | undefined;
  let detail: ReactNode;
  let action: ReactNode;
  let failed = false;
  if (reason === "drive_panicked") {
    failed = true;
    title = t("Drafting stopped because of an error in Bowrain");
    detail = t("What it drafted is saved. The next push starts it again.");
  } else if (reason === "no_target_locales") {
    title = t("The project has no languages to translate into");
    action = manages && (
      <Button asChild size="sm" variant="outline">
        <Link to="/$workspace/settings" params={params} search={search}>
          {t("Project settings")}
        </Link>
      </Button>
    );
  } else if (pauseReason(reason)) {
    title = pauseReason(reason);
    detail = reason === "source_not_ready" ? sourceRemedy() : undefined;
    action =
      reason === "needs_person"
        ? manages && <TryAgain {...scope} />
        : pauseRemedy(reason, { ws: scope.ws, role, search, credits });
  } else if (run.state === "failed") {
    failed = true;
    title = t("Drafting failed");
    detail = run.error && <span translate="no">{run.error}</span>;
  } else if (run.state === "canceled") {
    title = t("Somebody stopped this");
    detail = t("What it drafted is saved.");
  } else if (run.state === "parked" || (run.state === "converged" && drafted > 0)) {
    title = t("Drafts wait for a person");
    action = (
      <Button asChild size="sm" variant="outline">
        <Link to="/$workspace/review" params={params} search={{ ...search, kind: "translation" }}>
          {t("Review")}
        </Link>
      </Button>
    );
  }
  if (!title) return null;
  return (
    <Alert
      variant={failed ? "destructive" : "default"}
      className="flex items-center justify-between gap-4"
      data-slot="run-notice"
    >
      <span className="min-w-0">
        <AlertTitle>{title}</AlertTitle>
        {detail && <AlertDescription>{detail}</AlertDescription>}
      </span>
      {action}
    </Alert>
  );
}

export function RunRoute() {
  const { run: runId = "" } = useParams({ strict: false });
  const { projectId = "", stream } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = activeWorkspace.slug;
  const api = useApi();
  const qc = useQueryClient();
  const navigate = useNavigate();
  // The run's events are a request of the browser with its session. The desktop
  // app reaches the server another way, and reads the record of the run.
  const live = usePlatform().kind === "web";
  const { data: permissions, can } = useCallerPermissions(projectId);

  const query = useQuery({
    ...convergenceRunQueryOptions(api, ws, projectId, runId),
    refetchInterval: ({ state }) => (!live && state.data?.state === "running" ? POLL_MS : false),
  });
  const run = query.data;
  const { model, connecting } = useConvergenceRunEvents(live ? ws : undefined, projectId, runId);

  const refresh = () => void qc.invalidateQueries({ queryKey: ["convergenceRuns", ws, projectId] });
  const ended = !!model.done;
  useEffect(() => {
    if (!ended) return;
    for (const key of ["convergenceRuns", "translationDashboard"]) {
      void qc.invalidateQueries({ queryKey: [key, ws, projectId] });
    }
  }, [ended, qc, ws, projectId]);

  const cancel = useMutation({
    mutationFn: () => api.cancelConvergenceRun(ws, projectId, runId),
    onSuccess: refresh,
  });
  const recheck = useMutation({
    mutationFn: () => api.recheckStream(ws, projectId, stream),
    onSuccess: ({ run_id: next }) => {
      refresh();
      if (!next) return;
      void navigate({
        to: "/$workspace/runs/$run",
        params: { workspace: ws, run: next },
        search: inProject(projectId, stream),
      });
    },
  });

  useEffect(() => {
    document.title = `${t("Drafting")} · ${activeWorkspace.name} · Bowrain`;
  }, [activeWorkspace.name]);

  const running = run?.state === "running" && !ended;
  // The events say more than the record, and an old run may have none left.
  const heard = live && (ended || model.passes.length > 0);
  // The languages with a text that fails a check now. A run counts more than
  // the documents do, such as a word of the source text that a rule forbids,
  // and somebody may have corrected since what it found.
  const { data: failing } = useQuery({
    ...translationDashboardQueryOptions(api, ws, projectId, stream),
    enabled: !running && !!run?.failing_checks,
    select: (stats) => stats.locale_stats.filter((l) => l.failing_checks).map((l) => l.locale),
  });

  if (query.error && !run) {
    return (
      <PageContainer width="standard">
        <ErrorNotice error={query.error} title={t("This run could not be read")} />
      </PageContainer>
    );
  }
  if (!run) return <RunSkeleton />;

  const may = (permission: "translate" | "manage_project") => !!permissions && can(permission);
  const cause = startedBy(run.trigger);
  const failure = cancel.error ?? recheck.error;

  return (
    <PageContainer width="standard" className="space-y-4" data-testid="run">
      <PageHeader
        className="mb-4"
        title={t("Drafting")}
        subtitle={
          <>
            {cause}
            {cause && run.created_at && " · "}
            {run.created_at && <When iso={run.created_at} />}
          </>
        }
        actions={
          running
            ? may("translate") && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={cancel.isPending}
                  onClick={() => cancel.mutate()}
                >
                  {t("Stop")}
                </Button>
              )
            : checkable(run) &&
              may("manage_project") && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={recheck.isPending}
                  onClick={() => recheck.mutate()}
                >
                  {t("Check translations again")}
                </Button>
              )
        }
      />
      {failure && <ErrorNotice error={failure} title={t("That did not go through")} />}
      {!running && (
        <RunNotice run={run} scope={{ ws, projectId, stream }} manages={may("manage_project")} />
      )}
      <ConvergenceRunView
        model={heard ? model : recorded(run)}
        connecting={live && connecting}
        running={running}
        // The same texts as behind Home's line about a language.
        link={({ locale }, props) =>
          failing?.includes(locale) ? (
            <Link
              to="/$workspace/content"
              params={{ workspace: ws }}
              search={{ ...inProject(projectId, stream), locale, show: "failing" }}
              {...props}
            />
          ) : null
        }
      />
    </PageContainer>
  );
}
