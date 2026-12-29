// Starting a run by hand: the dialog that says what it drafts and costs, from
// the pre-flight estimate, and the request that starts it.

import { useEffect, useMemo, useState, type ReactNode } from "react";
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
  ChangeButton,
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
import { CreditsShort, creditsStopAll, ownAI, rounded } from "./credits";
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

/** When the numbers were counted, if something changed since. It stands with the number. */
export function CountedBefore({ estimate }: { estimate: ConvergenceEstimate }) {
  const { counted_at, counting, stale } = estimate;
  if (!counted_at || !(counting || stale)) return null;
  const { text, title } = formatWhen(counted_at, { relative: true });
  return (
    <span
      role="status"
      title={title}
      className="flex items-center gap-2"
      data-slot="counted-before"
    >
      {counting && <LoadingSpinner size="sm" />}
      {counting
        ? t("Counted {when}, being counted again", { when: text })
        : t("Counted {when}, changed since", { when: text })}
    </span>
  );
}

/** Whether a run drafts any text. */
const draftsSomething = (estimate: ConvergenceEstimate) =>
  estimate.totals.pending > 0 && !creditsStopAll(estimate);

/** What a run would draft, from where, and what the AI part costs. */
function Estimate({ estimate, scope }: { estimate: ConvergenceEstimate; scope: ScreensScope }) {
  const { source, totals, credits } = estimate;
  const needsPerson = totals.needs_person ?? 0;
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  return (
    <dl className="divide-y divide-border/60 text-sm">
      <EstimateLine label={t("Blocks to draft")} value={totals.pending}>
        <CountedBefore estimate={estimate} />
      </EstimateLine>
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
        <EstimateLine label={t("Source blocks not ready yet")} value={source.held}>
          {sourceRemedy()}
        </EstimateLine>
      )}
    </dl>
  );
}

/** What a run would do and cost, for a question that shows it. */
export interface RunEstimate {
  /** The numbers, with `counting` from the moment a count is needed. */
  estimate?: ConvergenceEstimate;
  /** Why there are no new numbers. */
  error: unknown;
  /** Reads or counts again after an error. */
  retry: () => void;
}

/**
 * What a run would do and cost. It is read only while somebody is asked about it. When
 * the server has no counts or something changed since, one count starts. The next one
 * starts when the question is asked again, or by `retry`.
 */
export function useRunEstimate(
  { ws, projectId, stream }: Omit<ScreensScope, "stream"> & { stream?: string },
  asked: boolean,
): RunEstimate {
  const api = useApi();
  const queryClient = useQueryClient();
  const { capture } = useAnalytics();
  const options = convergenceEstimateQueryOptions(api, ws, projectId, stream);
  const {
    data,
    error: readError,
    refetch,
  } = useQuery({ ...options, enabled: asked && !!ws && !!projectId });
  const {
    data: begun,
    error: countError,
    status,
    mutate: count,
    reset,
  } = useMutation({
    mutationFn: () => api.countConvergenceEstimate(ws, projectId, stream),
    // A read from before the count would show that nothing is being counted.
    onMutate: () => queryClient.cancelQueries({ queryKey: options.queryKey }),
    onSuccess: (now) => queryClient.setQueryData(options.queryKey, now),
  });
  const old = !!data && !data.counting && (!data.counted_at || !!data.stale);
  useEffect(() => {
    if (!asked) reset();
    else if (old && status === "idle") count();
  }, [asked, old, status, count, reset]);

  const withoutCounts =
    old && status === "success" && begun.counting && begun.counted_at === data.counted_at;
  const error =
    readError ??
    countError ??
    (withoutCounts ? new Error(t("The blocks could not be counted")) : null);
  const counting = !error && (!!data?.counting || (old && status !== "success"));
  const estimate = useMemo(() => data && { ...data, counting }, [data, counting]);

  // Says how much work the run would do, in buckets: never an exact credit
  // amount, a token count, or anything of the content.
  useEffect(() => {
    if (!asked || !estimate?.counted_at || estimate.counting) return;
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
  return { estimate, error, retry: readError ? () => void refetch() : reset };
}

/** Starts a run of one stream of a project. */
export function useRunNow(scope: ScreensScope): RunNow {
  const { ws, projectId, stream } = scope;
  const api = useApi();
  const queryClient = useQueryClient();
  const { capture } = useAnalytics();
  const [open, setOpen] = useState(false);
  const { estimate, error, retry } = useRunEstimate(scope, open);
  // Before the first count of a stream has ended, there are no numbers.
  const counted = estimate?.counted_at ? estimate : undefined;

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
          {counted && <Estimate estimate={counted} scope={scope} />}
          {error ? (
            <ErrorNotice
              error={error}
              title={t("What there is to draft could not be read")}
              onRetry={retry}
            />
          ) : (
            !counted && <BeingCounted />
          )}
          {start.error && <ErrorNotice error={start.error} title={t("The run was not started")} />}
          <DialogFooter>
            <Button variant="ghost" onClick={() => setOpen(false)}>
              {t("Cancel")}
            </Button>
            <ChangeButton
              data-slot="run-now-confirm"
              disabled={!counted || !draftsSomething(counted) || start.isPending}
              onClick={() => start.mutate()}
            >
              {t("Run now")}
            </ChangeButton>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    ),
  };
}
