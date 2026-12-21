import type { ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { Alert, AlertDescription, AlertTitle, Button, cn } from "@neokapi/ui-primitives";
import type { ConvergenceRun } from "../types/api";

/**
 * ConvergenceRunContext renders a run's live loop position and a labeled
 * stall/hold banner with a next action (roadmap epic 019, theme B4). It reads
 * the run-context fields the server now carries — current_stage, current_locale,
 * stall_reason, blocked_on_source, last_activity — so a stalled run shows WHY it
 * stopped and what to do, never a silent spinner:
 *
 *  - source_not_ready → "Source not ready — settle N blocks" + Review source
 *  - needs_credits    → "Out of credits, N translations left for the AI" + Buy credits
 *  - quota_exceeded   → "AI usage limit reached" (held until the limit resets)
 *  - provider_quota   → "AI provider quota used up" (held until the workspace's AI settings change)
 *  - needs_ai_key     → "AI provider refused" (held until the workspace's AI settings change)
 *  - ai_unavailable   → "Waiting for the AI service" (held; starts again on its own)
 *  - drafting_off     → "Drafting is off" (a preview: held until main or drafting on)
 *  - needs_person     → "Needs a person" (files whose drafts kept failing)
 *  - drive_panicked   → "Stopped by an internal error" (failed; the next push starts it)
 *  - no_target_locales → "No target languages configured" (add one in settings)
 *  - parked (checks)  → "Waiting for review" + Open review
 *  - running w/ frozen last_activity → "waiting…"
 *
 * A completed run with newly produced translations also renders the awaiting-
 * review element ("N blocks awaiting review" + per-locale breakdown, from the
 * run's locale standing): governed review is on by default, so the closing
 * frame of a run is the review hand-off, not a silent dashboard update.
 *
 * Presentational: the caller wires the next-action navigation via callbacks.
 */
export interface ConvergenceRunContextProps {
  run: ConvergenceRun;
  /** True while the run's SSE stream is live (drives the "waiting…" idle hint). */
  live?: boolean;
  /**
   * Whether the project's review workflow is enabled (default true — governed
   * review is opt-out). When false, the awaiting-review element is suppressed.
   */
  reviewEnabled?: boolean;
  /** Open the source-review worklist/tasks (source_not_ready next action). */
  onSettleSource?: () => void;
  /** Open the buy-credits / upgrade path (needs_credits next action). */
  onBuyCredits?: () => void;
  /** Open the review queue (the next action for a run waiting for review). */
  onOpenReview?: () => void;
  /**
   * Open the review surface for this project/stream (awaiting-review next
   * action after a completed run). Falls back to onOpenReview when unset.
   */
  onOpenReviewSurface?: () => void;
  /**
   * Send the files that need a person back to drafting (needs_person next
   * action). Unset for a member who may not manage the project.
   */
  onTryAgain?: () => void;
  /** True while a try-again request is in flight. */
  tryingAgain?: boolean;
  /**
   * Check the stream's translations again, and draft again the ones a model
   * wrote that fail (needs_person and parked runs). Unset for a member who
   * may not manage the project.
   */
  onRecheck?: () => void;
  /** True while a recheck request is in flight. */
  rechecking?: boolean;
}

/** The name of the loop stage the run reports, or undefined for one it does not know. */
function stageLabel(stage: string): string | undefined {
  switch (stage) {
    case "settle-source":
    case "settle_source":
      return t("settle source", "loop stage");
    case "sync":
      return t("sync", "loop stage");
    case "derive":
      return t("derive", "loop stage");
    case "recycle":
      return t("recycle", "loop stage");
    case "translate":
    case "ai_translate":
      return t("translate", "loop stage");
    case "checks":
      return t("checks", "loop stage");
    case "materialize":
      return t("materialize", "loop stage");
    default:
      return undefined;
  }
}

/** Whether the run's last observable progress is stale (> 45s), i.e. "waiting". */
function isIdle(run: ConvergenceRun): boolean {
  if (!run.last_activity) return false;
  const last = new Date(run.last_activity).getTime();
  if (Number.isNaN(last)) return false;
  return Date.now() - last > 45_000;
}

/** The one-line loop position: "Pass 2 · settle source · nb". */
function positionLine(run: ConvergenceRun, live: boolean): string {
  const parts: string[] = [];
  if (run.passes > 0) parts.push(t("Pass {count}", { count: run.passes }));
  if (run.current_stage) parts.push(stageLabel(run.current_stage) ?? run.current_stage);
  if (run.current_locale) parts.push(run.current_locale);
  if (run.state === "running" && live && isIdle(run)) parts.push(t("waiting…"));
  const line = parts.join(" · ");
  return line;
}

/** Memory/AI totals across the run's locale standing (truthful "Memory N · AI M"). */
function memoryAiSummary(run: ConvergenceRun): string | null {
  const locales = run.locales ?? [];
  let tm = 0;
  let ai = 0;
  for (const l of locales) {
    tm += l.via_memory ?? 0;
    ai += l.via_ai ?? 0;
  }
  if (tm === 0 && ai === 0) return null;
  return t("Memory {memory} · AI {ai}", { memory: tm, ai });
}

export function ConvergenceRunContext({
  run,
  live,
  reviewEnabled,
  onSettleSource,
  onBuyCredits,
  onOpenReview,
  onOpenReviewSurface,
  onTryAgain,
  tryingAgain,
  onRecheck,
  rechecking,
}: ConvergenceRunContextProps) {
  const position = positionLine(run, !!live);
  const memoryAi = memoryAiSummary(run);

  // The labeled stall/hold banner: reason + next action. Only terminal-ish
  // states carry a stall_reason; a running run without one just shows position.
  const banner = stallBanner(run, {
    onSettleSource,
    onBuyCredits,
    onOpenReview,
    onTryAgain,
    tryingAgain,
    onRecheck,
    rechecking,
  });

  // The review hand-off: a converged run whose new translations await a
  // person's approval. A run waiting for review carries the count inside its banner instead.
  const review =
    reviewEnabled !== false && run.state === "converged"
      ? awaitingReviewBanner(run, onOpenReviewSurface ?? onOpenReview)
      : null;

  if (!position && !memoryAi && !banner && !review) return null;

  return (
    <div className="space-y-3">
      {(position || memoryAi) && (
        <div className="flex items-center gap-3 text-xs text-muted-foreground">
          {position && <span className="font-medium text-foreground">{position}</span>}
          {memoryAi && <span className="tabular-nums">{memoryAi}</span>}
        </div>
      )}
      {banner}
      {review}
    </div>
  );
}

/** Blocks this run produced (Memory + AI) per locale — the translations that now
 * sit in the review queue under the default-on governed-review workflow. */
function awaitingReview(run: ConvergenceRun): { total: number; breakdown: string } {
  const locales = run.locales ?? [];
  let total = 0;
  const parts: string[] = [];
  for (const l of locales) {
    const produced = l.produced ?? 0;
    if (produced > 0) {
      total += produced;
      parts.push(`${l.locale} ${produced}`);
    }
  }
  return { total, breakdown: parts.join(" · ") };
}

/** The completion element for a converged run: "N blocks awaiting review" with
 * the per-locale breakdown and a deep link into the review surface. Null when
 * the run produced nothing (nothing new to review). */
function awaitingReviewBanner(run: ConvergenceRun, onOpenReview?: () => void): ReactNode {
  const { total, breakdown } = awaitingReview(run);
  if (total === 0) return null;
  return (
    <BannerAlert
      variant="info"
      title={t("{count, plural, one {# block awaiting review} other {# blocks awaiting review}}", {
        count: total,
      })}
      body={
        breakdown
          ? t("The run converged and queued the new translations for review ({breakdown}).", {
              breakdown,
            })
          : t("The run converged and queued the new translations for review.")
      }
      action={onOpenReview && { label: t("Open review"), onClick: onOpenReview }}
    />
  );
}

/** Build the labeled stall/hold banner for a run, or null when none applies. */
function stallBanner(
  run: ConvergenceRun,
  actions: {
    onSettleSource?: () => void;
    onBuyCredits?: () => void;
    onOpenReview?: () => void;
    onTryAgain?: () => void;
    tryingAgain?: boolean;
    onRecheck?: () => void;
    rechecking?: boolean;
  },
): ReactNode {
  const reason = run.stall_reason;
  const recheck: BannerAction | undefined = actions.onRecheck && {
    label: t("Recheck"),
    onClick: actions.onRecheck,
    disabled: actions.rechecking,
  };

  if (reason === "ai_unavailable") {
    return (
      <BannerAlert
        variant="warning"
        title={t("Waiting for the AI service")}
        body={t(
          "The AI service is unavailable on our side, and we have been alerted. The rest of the work is held and starts again on its own when the service is back. Work so far is saved.",
        )}
      />
    );
  }

  if (reason === "drafting_off") {
    return (
      <BannerAlert
        variant="info"
        title={t("Drafting is off")}
        body={t(
          "This preview drafts nothing with AI. Content memory filled in what it holds. The rest is held, and is translated once the change reaches main or once a member turns drafting on.",
        )}
      />
    );
  }

  if (reason === "source_not_ready" || (run.blocked_on_source ?? 0) > 0) {
    const n = run.blocked_on_source ?? 0;
    return (
      <BannerAlert
        variant="warning"
        title={t("Source not ready")}
        body={
          n > 0
            ? t(
                "{count, plural, one {# block needs settling or source review before translating. Settle your source first (terminology, brand, source checks).} other {# blocks need settling or source review before translating. Settle your source first (terminology, brand, source checks).}}",
                { count: n },
              )
            : t("Some blocks need settling or source review before translating.")
        }
        action={
          actions.onSettleSource && {
            label: t("Review source"),
            onClick: actions.onSettleSource,
          }
        }
      />
    );
  }

  if (reason === "needs_credits") {
    const remaining = aiRemaining(run);
    return (
      <BannerAlert
        variant="destructive"
        title={t("Out of credits")}
        body={
          remaining > 0
            ? t(
                "{count, plural, one {# translation left for the AI. The work is held, and starts again on its own when credits are added. Work so far is saved.} other {# translations left for the AI. The work is held, and starts again on its own when credits are added. Work so far is saved.}}",
                { count: remaining },
              )
            : t(
                "This workspace is out of credits. The work is held, and starts again on its own when credits are added. Work so far is saved.",
              )
        }
        action={actions.onBuyCredits && { label: t("Buy credits"), onClick: actions.onBuyCredits }}
      />
    );
  }

  if (reason === "quota_exceeded") {
    return (
      <BannerAlert
        variant="destructive"
        title={t("AI usage limit reached")}
        body={t(
          "This workspace has reached its monthly AI usage limit, so no more translation jobs were started. The work is held, and starts again on its own when the limit resets or is raised. Work so far is saved.",
        )}
      />
    );
  }

  if (reason === "needs_person") {
    return (
      <BannerAlert
        variant="warning"
        title={t("Needs a person")}
        body={t(
          "Some files kept failing to draft in a language, so they are left for a person to translate. A change to their source, or a translation written by a person, returns them to the loop. Once the cause of the failures is fixed, you can try drafting them again.",
        )}
        actions={[
          actions.onTryAgain && {
            label: t("Try again"),
            onClick: actions.onTryAgain,
            disabled: actions.tryingAgain,
          },
          recheck,
        ]}
      />
    );
  }

  if (reason === "provider_quota") {
    return (
      <BannerAlert
        variant="destructive"
        title={t("AI provider quota used up")}
        body={t(
          "The AI provider configured for this workspace has no quota left. The work is held, and starts again on its own when the workspace's AI provider settings change. Work so far is saved.",
        )}
      />
    );
  }

  if (reason === "needs_ai_key") {
    return (
      <BannerAlert
        variant="destructive"
        title={t("AI provider refused")}
        body={t(
          "The AI provider configured for this workspace refused the request. Check its key and model in the workspace's AI settings. The work is held, and starts again on its own when they change. Work so far is saved.",
        )}
      />
    );
  }

  if (reason === "no_target_locales") {
    return (
      <BannerAlert
        variant="warning"
        title={t("No target languages configured")}
        body={t(
          "This project has no target languages, so there is nothing to converge toward. Add a target language in the project settings; the next run will translate into it.",
        )}
      />
    );
  }

  // A run in the `parked` state with no more specific reason waits for a
  // person's review. The body carries the produced count, so the banner also
  // says how much new work sits in the review queue.
  if (run.state === "parked") {
    const { total, breakdown } = awaitingReview(run);
    const body =
      total === 0
        ? t("The run advanced everything it could. The remainder waits for review.")
        : breakdown
          ? t(
              "{count, plural, one {The run advanced everything it could. The remainder waits for review. # block awaiting review ({breakdown}).} other {The run advanced everything it could. The remainder waits for review. # blocks awaiting review ({breakdown}).}}",
              { count: total, breakdown },
            )
          : t(
              "{count, plural, one {The run advanced everything it could. The remainder waits for review. # block awaiting review.} other {The run advanced everything it could. The remainder waits for review. # blocks awaiting review.}}",
              { count: total },
            );
    return (
      <BannerAlert
        variant="warning"
        title={t("Waiting for review")}
        body={body}
        actions={[
          actions.onOpenReview && { label: t("Open review"), onClick: actions.onOpenReview },
          recheck,
        ]}
      />
    );
  }

  if (reason === "drive_panicked") {
    return (
      <BannerAlert
        variant="destructive"
        title={t("Stopped by an internal error")}
        body={t(
          "The run stopped after repeated internal errors on our side, and we have been alerted. Work so far is saved. The next push starts the run again.",
        )}
      />
    );
  }

  if (run.state === "failed" && run.error) {
    return <BannerAlert variant="destructive" title={t("Run failed")} body={run.error} />;
  }

  return null;
}

/** Translations still pending for the AI, summed over the run's locales. */
function aiRemaining(run: ConvergenceRun): number {
  const locales = run.locales ?? [];
  let remaining = 0;
  for (const l of locales) {
    const units = l.units ?? 0;
    const produced = l.produced ?? 0;
    remaining += Math.max(units - produced, 0);
  }
  return remaining;
}

type BannerVariant = "info" | "warning" | "destructive";

const bannerClass: Record<BannerVariant, string> = {
  info: "border-primary/30 bg-primary/5",
  warning: "border-warning/40 bg-warning/5 text-warning-foreground",
  destructive: "border-destructive/40 bg-destructive/5",
};

export interface OlderPromptBannerProps {
  /** How many AI translations were made with an older prompt. */
  count: number;
  /** What translating them again costs, in credits. */
  credits: number;
  /** Translate them again. Unset for a member who may not manage the project. */
  onRetranslate?: () => void;
  /** Keep them as they are. Unset for a member who may not manage the project. */
  onKeep?: () => void;
  /** True while a decision is in flight. */
  deciding?: boolean;
}

/**
 * OlderPromptBanner tells the people running a project that some of its AI
 * translations were made with an older prompt, what translating them again
 * costs, and, to a member who manages the project, offers to translate them
 * again or keep them. A translation a person wrote is never among them.
 */
export function OlderPromptBanner({
  count,
  credits,
  onRetranslate,
  onKeep,
  deciding,
}: OlderPromptBannerProps) {
  if (count <= 0) return null;
  return (
    <BannerAlert
      variant="info"
      title={t(
        "{count, plural, one {# AI translation made with an older prompt} other {# AI translations made with an older prompt}}",
        { count },
      )}
      body={t(
        "The AI prompt changed since these were made. Translating them again costs about {credits, number} credits. Translations a person wrote stay as they are.",
        { credits },
      )}
      actions={[
        onRetranslate && {
          label: t("Translate again"),
          onClick: onRetranslate,
          disabled: deciding,
        },
        onKeep && { label: t("Keep"), onClick: onKeep, disabled: deciding },
      ]}
    />
  );
}

interface BannerAction {
  label: string;
  onClick: () => void;
  disabled?: boolean;
}

function BannerAlert({
  variant,
  title,
  body,
  action: single,
  actions,
}: {
  variant: BannerVariant;
  title: string;
  body: string;
  action?: BannerAction;
  actions?: (BannerAction | undefined)[];
}) {
  const shown = [single, ...(actions ?? [])].filter((a): a is BannerAction => !!a);
  return (
    <Alert className={cn(bannerClass[variant])}>
      <div className="flex items-start justify-between gap-4">
        <div>
          <AlertTitle>{title}</AlertTitle>
          <AlertDescription>{body}</AlertDescription>
        </div>
        {shown.length > 0 && (
          <div className="flex shrink-0 gap-2">
            {shown.map((action) => (
              <Button
                key={action.label}
                size="sm"
                variant={variant === "destructive" ? "default" : "outline"}
                disabled={action.disabled}
                onClick={action.onClick}
              >
                {action.label}
              </Button>
            ))}
          </div>
        )}
      </div>
    </Alert>
  );
}
