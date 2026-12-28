// Starting a run by hand: the dialog that says what it drafts and costs, from
// the pre-flight estimate, and the request that starts it.

import { useEffect, useState, type ReactNode } from "react";
import { Link, useRouteContext } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AnalyticsEvents,
  ErrorNotice,
  countBucket,
  creditBucket,
  sharePercentBucket,
  useAnalytics,
  useApi,
  type ConvergenceEstimate,
} from "@neokapi/ui";
import {
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Skeleton,
  uiLocaleTag,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { convergenceEstimateQueryOptions } from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { allProjects } from "../project-scope";
import { sourceRemedy } from "./drafting";
import type { ScreensScope } from "./project-screens-port";

export interface RunNow {
  /** Opens the dialog. */
  ask: () => void;
  starting: boolean;
  dialog: ReactNode;
}

const formatCount = (n: number) => new Intl.NumberFormat(uiLocaleTag()).format(n);

/** An estimate, with two significant digits. */
const rounded = (n: number) => Number(n.toPrecision(2));

/** One line of the estimate: what it is, how much, and what follows from it. */
function Line({ label, value, children }: { label: string; value: number; children?: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-2">
      <dt className="min-w-0">
        {label}
        {children && <span className="block text-xs text-muted-foreground">{children}</span>}
      </dt>
      <dd className="font-medium tabular-nums">{formatCount(value)}</dd>
    </div>
  );
}

/** What a run would draft, from where, and what the AI part costs. */
function Estimate({ estimate, scope }: { estimate: ConvergenceEstimate; scope: ScreensScope }) {
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const { source, totals, credits } = estimate;
  const needsPerson = totals.needs_person ?? 0;
  const short = !!credits && !credits.covers_all_ai && totals.via_ai > 0;
  const setsUpAI = activeWorkspace.role === "owner" || activeWorkspace.role === "admin";
  return (
    <dl className="divide-y divide-border/60 text-sm">
      <Line label={t("Texts to draft")} value={totals.pending} />
      {totals.via_memory > 0 && <Line label={t("From content memory")} value={totals.via_memory} />}
      {totals.via_ai > 0 && (
        <Line label={t("With AI")} value={totals.via_ai}>
          {estimate.own_ai
            ? t("Runs on your workspace's own AI, no credits used")
            : credits &&
              t("About {credits, number} credits", { credits: rounded(credits.estimated_credits) })}
        </Line>
      )}
      {credits && !credits.unlimited && totals.via_ai > 0 && (
        <Line label={t("Your credits")} value={Math.max(credits.balance, 0)}>
          {short && (
            <>
              <span className="text-warning-ink">
                {credits.balance > 0
                  ? t(
                      "{count, plural, one {Enough for about # text} other {Enough for about # texts}}",
                      {
                        count: credits.covers_ai_units,
                      },
                    )
                  : t(
                      "{count, plural, one {None left, about # credit missing} other {None left, about # credits missing}}",
                      { count: rounded(credits.estimated_credits - credits.balance) },
                    )}
              </span>{" "}
              {setsUpAI && (
                <Link
                  to="/$workspace/settings/connections"
                  params={{ workspace: scope.ws }}
                  search={allProjects}
                  className="text-primary hover:underline"
                >
                  {t("AI settings")}
                </Link>
              )}
            </>
          )}
        </Line>
      )}
      {needsPerson > 0 && (
        <Line label={t("Left for a person")} value={needsPerson}>
          {t("AI could not draft these. Translate them yourself, or change the original.")}
        </Line>
      )}
      {source.held > 0 && (
        <Line label={t("Source texts not ready yet")} value={source.held}>
          {sourceRemedy()}
        </Line>
      )}
    </dl>
  );
}

/** Starts a run of one stream of a project. */
export function useRunNow(scope: ScreensScope): RunNow {
  const { ws, projectId, stream } = scope;
  const api = useApi();
  const queryClient = useQueryClient();
  const { capture } = useAnalytics();
  const [open, setOpen] = useState(false);

  // Read only while the dialog is open.
  const estimateQuery = useQuery({
    ...convergenceEstimateQueryOptions(api, ws, projectId, stream),
    enabled: open && !!ws && !!projectId,
  });
  const estimate = estimateQuery.data;

  // Says how much work the run would do, in buckets: never an exact credit
  // amount, a token count, or anything of the content.
  useEffect(() => {
    if (!open || !estimate) return;
    const viaMemory = estimate.totals?.via_memory ?? 0;
    const viaAi = estimate.totals?.via_ai ?? 0;
    // Where billing is unconfigured (self-hosted) the estimate carries no
    // credit section; the demand is still the token estimate (1 token ≈ 1
    // credit), so fall back to it rather than reporting a false zero.
    const credits = estimate.credits?.estimated_credits ?? estimate.totals?.token_estimate ?? 0;
    capture(AnalyticsEvents.convergenceEstimateViewed, {
      source_held: (estimate.source.held ?? 0) > 0,
      covers_all_ai: estimate.credits?.covers_all_ai ?? true,
      estimated_credits_bucket: creditBucket(credits),
      ai_units_bucket: countBucket(viaAi),
      memory_leverage_pct_bucket: sharePercentBucket(viaMemory, viaMemory + viaAi),
    });
  }, [open, estimate, capture]);

  const start = useMutation({
    mutationFn: () =>
      api.startConvergenceRun(ws, projectId, { trigger: "manual", stream, confirmed: true }),
    onSuccess: () => {
      capture(AnalyticsEvents.convergenceRunStarted, {
        source_held: (estimate?.source.held ?? 0) > 0,
      });
      setOpen(false);
      void queryClient.invalidateQueries({ queryKey: ["convergenceRuns", ws, projectId] });
    },
  });

  return {
    ask: () => {
      start.reset();
      setOpen(true);
    },
    starting: start.isPending,
    dialog: (
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-[440px]" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>{t("Run now")}</DialogTitle>
          </DialogHeader>
          {estimate ? (
            <Estimate estimate={estimate} scope={scope} />
          ) : estimateQuery.error ? (
            <ErrorNotice
              error={estimateQuery.error}
              title={t("What there is to draft could not be read")}
            />
          ) : (
            <Skeleton className="h-24 w-full" />
          )}
          {start.error && <ErrorNotice error={start.error} title={t("The run was not started")} />}
          <DialogFooter>
            <Button variant="ghost" onClick={() => setOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button
              data-slot="run-now-confirm"
              disabled={!estimate || estimate.totals.pending === 0 || start.isPending}
              onClick={() => start.mutate()}
            >
              {t("Run now")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    ),
  };
}
