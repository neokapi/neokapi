// Starting a run by hand: the dialog that says what it drafts and costs, from
// the pre-flight estimate, and the request that starts it.

import { useEffect, useState, type ReactNode } from "react";
import { useRouteContext } from "@tanstack/react-router";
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
  LoadingSpinner,
  formatWhen,
  uiLocaleTag,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { convergenceEstimateQueryOptions } from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { CreditsShort, noCreditsLeft, ownAI, rounded } from "./credits";
import { sourceRemedy } from "./drafting";
import type { ScreensScope } from "./project-screens-port";

export interface RunNow {
  /** Opens the dialog. */
  ask: () => void;
  starting: boolean;
  dialog: ReactNode;
}

const formatCount = (n: number) => new Intl.NumberFormat(uiLocaleTag()).format(n);

/** One line of an estimate: what it is, how much, and what follows from it. */
export function EstimateLine({
  label,
  value,
  children,
}: {
  label: string;
  value: ReactNode;
  children?: ReactNode;
}) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-2">
      <dt className="min-w-0">
        {label}
        {children && <span className="block text-xs text-muted-foreground">{children}</span>}
      </dt>
      <dd className="shrink-0 font-medium tabular-nums">
        {typeof value === "number" ? formatCount(value) : value}
      </dd>
    </div>
  );
}

/** What stands in place of numbers the server does not have yet. */
function BeingCounted() {
  return (
    <div role="status">
      <LoadingSpinner size="sm" text={t("Being counted")} />
    </div>
  );
}

/** When the numbers were counted, where something changed since. */
export function CountedBefore({ estimate }: { estimate: ConvergenceEstimate }) {
  const { counted_at, counting, outdated } = estimate;
  if (!counted_at || !(counting || outdated)) return null;
  const { text, title } = formatWhen(counted_at, { relative: true });
  return (
    <div
      role="status"
      title={title}
      className="flex items-center gap-2 text-xs text-muted-foreground"
      data-slot="counted-before"
    >
      {counting && <LoadingSpinner size="sm" />}
      {counting
        ? t("Counted {when}, being counted again", { when: text })
        : t("Counted {when}, changed since", { when: text })}
    </div>
  );
}

/**
 * Whether a run drafts any text: there are texts to draft, and either the
 * content memory has some of them or there are credits for the AI.
 */
const draftsSomething = (estimate: ConvergenceEstimate) =>
  estimate.totals.pending > 0 && (estimate.totals.via_memory > 0 || !noCreditsLeft(estimate));

/** What a run would draft, from where, and what the AI part costs. */
function Estimate({ estimate, scope }: { estimate: ConvergenceEstimate; scope: ScreensScope }) {
  const { source, totals, credits } = estimate;
  const needsPerson = totals.needs_person ?? 0;
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  return (
    <dl className="divide-y divide-border/60 text-sm">
      <EstimateLine label={t("Texts to draft")} value={totals.pending} />
      {totals.via_memory > 0 && (
        <EstimateLine label={t("From content memory")} value={totals.via_memory} />
      )}
      {totals.via_ai > 0 && (
        <EstimateLine label={t("With AI")} value={totals.via_ai}>
          {estimate.own_ai
            ? ownAI()
            : credits &&
              t("About {credits, number} credits", { credits: rounded(credits.estimated_credits) })}
        </EstimateLine>
      )}
      {credits && !credits.unlimited && totals.via_ai > 0 && (
        <EstimateLine label={t("Your credits")} value={Math.max(credits.balance, 0)}>
          {!credits.covers_all_ai && (
            <CreditsShort credits={credits} role={activeWorkspace.role} {...scope} />
          )}
        </EstimateLine>
      )}
      {needsPerson > 0 && (
        <EstimateLine label={t("Left for a person")} value={needsPerson}>
          {t("AI could not draft these. Translate them yourself, or change the original.")}
        </EstimateLine>
      )}
      {source.held > 0 && (
        <EstimateLine label={t("Source texts not ready yet")} value={source.held}>
          {sourceRemedy()}
        </EstimateLine>
      )}
    </dl>
  );
}

/** What a run would do and cost. It is read only while somebody is asked about it. */
export function useRunEstimate(
  { ws, projectId, stream }: Omit<ScreensScope, "stream"> & { stream?: string },
  asked: boolean,
) {
  const api = useApi();
  const { capture } = useAnalytics();
  const query = useQuery({
    ...convergenceEstimateQueryOptions(api, ws, projectId, stream),
    enabled: asked && !!ws && !!projectId,
  });
  const estimate = query.data;

  // Says how much work the run would do, in buckets: never an exact credit
  // amount, a token count, or anything of the content.
  useEffect(() => {
    if (!asked || !estimate || estimate.counting) return;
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
  }, [asked, estimate, capture]);
  return query;
}

/** Starts a run of one stream of a project. */
export function useRunNow(scope: ScreensScope): RunNow {
  const { ws, projectId, stream } = scope;
  const api = useApi();
  const queryClient = useQueryClient();
  const { capture } = useAnalytics();
  const [open, setOpen] = useState(false);
  const estimateQuery = useRunEstimate(scope, open);
  const estimate = estimateQuery.data;
  // Before the first count of a stream has ended, there are no numbers.
  const counted = estimate?.counting && !estimate.counted_at ? undefined : estimate;

  const start = useMutation({
    mutationFn: () =>
      api.startConvergenceRun(ws, projectId, { trigger: "manual", stream, confirmed: true }),
    onSuccess: () => {
      capture(AnalyticsEvents.convergenceRunStarted, {
        source_held: (counted?.source.held ?? 0) > 0,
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
          {counted ? (
            <>
              <Estimate estimate={counted} scope={scope} />
              <CountedBefore estimate={counted} />
            </>
          ) : estimateQuery.error ? (
            <ErrorNotice
              error={estimateQuery.error}
              title={t("What there is to draft could not be read")}
            />
          ) : (
            <BeingCounted />
          )}
          {start.error && <ErrorNotice error={start.error} title={t("The run was not started")} />}
          <DialogFooter>
            <Button variant="ghost" onClick={() => setOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button
              data-slot="run-now-confirm"
              disabled={!counted || !draftsSomething(counted) || start.isPending}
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
