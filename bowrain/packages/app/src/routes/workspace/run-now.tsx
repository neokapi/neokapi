// Starting a run by hand: the dialog that says what it drafts and costs, from
// the pre-flight estimate, and the request that starts it.

import { useEffect, useState, type ReactNode } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AnalyticsEvents,
  ConvergenceRunNowDialog,
  countBucket,
  creditBucket,
  sharePercentBucket,
  useAnalytics,
  useApi,
  type ConvergenceRun,
  type ConvergenceRunScope,
} from "@neokapi/ui";
import { convergenceEstimateQueryOptions } from "../../queries";
import type { ScreensScope } from "./project-screens-port";

export interface RunNow {
  /** Opens the dialog. */
  ask: () => void;
  starting: boolean;
  dialog: ReactNode;
}

/** Starts a run of one stream of a project. `onStarted` gets the run. */
export function useRunNow(
  { ws, projectId, stream }: ScreensScope,
  onStarted?: (run: ConvergenceRun) => void,
): RunNow {
  const api = useApi();
  const navigate = useNavigate();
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
    mutationFn: (scope: ConvergenceRunScope) =>
      api.startConvergenceRun(ws, projectId, {
        trigger: "manual",
        stream,
        scope,
        confirmed: true,
      }),
    onSuccess: (run, scope) => {
      capture(AnalyticsEvents.convergenceRunStarted, {
        scope,
        source_held: (estimate?.source.held ?? 0) > 0,
      });
      setOpen(false);
      // A run that only delivers starts none, and answers without one.
      if (run) onStarted?.(run);
      void queryClient.invalidateQueries({ queryKey: ["convergenceRuns", ws, projectId] });
    },
  });

  const params = { workspace: ws };
  return {
    ask: () => setOpen(true),
    starting: start.isPending,
    dialog: (
      <ConvergenceRunNowDialog
        open={open}
        onOpenChange={setOpen}
        estimate={estimate}
        loading={estimateQuery.isLoading}
        error={estimateQuery.error ? String(estimateQuery.error) : undefined}
        starting={start.isPending}
        onStart={(scope) => start.mutate(scope)}
        onSettleSource={() => void navigate({ to: "/$workspace/tasks", params })}
        onBuyCredits={() => void navigate({ to: "/$workspace/settings/billing", params })}
      />
    ),
  };
}
