// The review plan of a project, beside its queue: what the project asks of its
// reviewers, ordered by the reach of each decision. The coordinates and the
// context generate the text, so they come first; then the exceptions, the
// interfaces read in context, and what the involvement leaves to the checks.
// The server counts every level (GET /:ws/:id/review/plan); each step links to
// the page that decides it.

import { Fragment, useState } from "react";
import { CircleHelp } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { inProject } from "../project-scope";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  ChangeButton,
  ErrorNotice,
  useApi,
  useCallerPermissions,
  useLocales,
} from "@neokapi/ui";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
  LinesShape,
  SimpleTooltip,
  StepList,
  type StepItem,
  type StepState,
} from "@neokapi/ui-primitives";
import { invalidateProjectQueries, invalidateReviewLanguages } from "../../queries";
import { followJob, JobFailed, useFollowing } from "./follow-job";
import {
  coordinatesOpen,
  planFromServer,
  type CoordinateChange,
  planProducts,
  planRuleLabel,
  pointKey,
  pointLabel,
  type PlanLevel,
  type ReviewInvolvement,
  type ReviewPlan,
} from "@neokapi/bowrain-client";

/**
 * Why the term scan waits, in a sentence, or nothing while nothing holds it
 * back. A push starts the scan on its own.
 */
function ScanWaiting({
  waiting,
  quotaResetsAt,
}: {
  waiting: ReviewPlan["context"]["scanWaiting"];
  quotaResetsAt?: string;
}) {
  switch (waiting) {
    case "waiting_content":
      return <p>The scan for terms starts when content arrives.</p>;
    case "waiting_push":
      return <p>The scan for terms starts with the next push.</p>;
    case "waiting_quota": {
      if (!quotaResetsAt) return <p>The scan for terms waits for the AI limit to reset.</p>;
      const date = new Date(quotaResetsAt).toLocaleDateString(undefined, {
        dateStyle: "long",
        timeZone: "UTC",
      });
      return <p>The scan for terms waits for the AI limit to reset on {date}.</p>;
    }
    case "waiting_credits":
      return <p>The scan for terms waits for AI credits: this workspace has none left.</p>;
    case "read_only":
      return <p>The scan for terms waits for a subscription: this workspace is read-only.</p>;
    case "no_ai":
      return <p>The scan for terms waits for an AI provider: this server has none set up.</p>;
    default:
      return null;
  }
}

/**
 * What the job proposing target terms is doing, why it waits, or why the last
 * one stopped on the workspace's own AI provider. It shows nothing while no job
 * runs and nothing holds one back. The
 * server starts the job when a term scan completes, a target language is
 * added or a push lands.
 */
function ProposalsState({
  context,
}: {
  context: Pick<ReviewPlan["context"], "proposals" | "proposalsWaiting" | "quotaResetsAt">;
}) {
  const status = context.proposals?.status;
  if (status === "queued" || status === "processing") {
    return <p>Proposing terms in your target languages.</p>;
  }
  switch (context.proposalsWaiting) {
    case "waiting_quota": {
      if (!context.quotaResetsAt) return <p>Term proposals wait for the AI limit to reset.</p>;
      const date = new Date(context.quotaResetsAt).toLocaleDateString(undefined, {
        dateStyle: "long",
        timeZone: "UTC",
      });
      return <p>Term proposals wait for the AI limit to reset on {date}.</p>;
    }
    case "waiting_credits":
      return <p>Term proposals wait for AI credits: this workspace has none left.</p>;
    case "read_only":
      return <p>Term proposals wait for a subscription: this workspace is read-only.</p>;
    case "no_ai":
      return <p>Term proposals wait for an AI provider: this server has none set up.</p>;
  }
  if (status === "failed" && context.proposals?.error) {
    return (
      <div data-testid="plan-proposals-error">
        <p className="text-warning-ink">Term proposals stopped.</p>
        <p>{context.proposals.error}</p>
        <p>Term proposals start again with the next push.</p>
      </div>
    );
  }
  return null;
}

export interface ReviewPlanPanelProps {
  ws: string;
  projectId: string;
  stream: string;
}

/** Each involvement, as what a person reads. */
const INVOLVEMENT_LABELS: Record<ReviewInvolvement, () => string> = {
  context: () => t("A sample of the pages"),
  interfaces: () => t("Every page"),
  every: () => t("Every translation"),
};

/** The rules shown before "Show all". */
const RULES_SHOWN = 4;

/** One line of an open step: what it is about, and its count. */
function Line({ label, tag, count }: { label: string; tag?: string; count: number }) {
  return (
    <li className="flex min-h-7 items-center gap-2">
      <span className="min-w-0 flex-1 truncate" title={label}>
        {label}
      </span>
      {tag && <span className="text-muted-foreground shrink-0 text-xs">{tag}</span>}
      <span className="w-8 shrink-0 text-right tabular-nums">{count.toLocaleString()}</span>
    </li>
  );
}

/** The rules behind the most findings, in the source and in each language. */
function RuleList({ plan }: { plan: ReviewPlan }) {
  const { getDisplayName } = useLocales();
  const [all, setAll] = useState(false);
  const { source, targets } = plan.exceptions.byRule;
  const rules = [
    ...source.map((rule) => ({ rule, place: plan.coordinates.sourceLanguage })),
    ...plan.languages.flatMap((l) =>
      (targets[l.locale] ?? []).map((rule) => ({ rule, place: l.locale })),
    ),
  ].sort((a, b) => b.rule.count - a.rule.count);
  if (rules.length === 0) return null;
  const shown = all ? rules : rules.slice(0, RULES_SHOWN);
  return (
    <div>
      <ul data-testid="plan-rules">
        {shown.map(({ rule, place }) => (
          <Line
            key={`${place}-${rule.key}`}
            label={planRuleLabel(rule)}
            tag={getDisplayName(place)}
            count={rule.count}
          />
        ))}
      </ul>
      {shown.length < rules.length && (
        <Button size="sm" variant="link" className="px-0" onClick={() => setAll(true)}>
          {t("Show all {count, number} rules", { count: rules.length })}
        </Button>
      )}
    </div>
  );
}

function placeOf(coords: Record<string, string> | undefined): string {
  return [coords?.product, coords?.channel].filter(Boolean).join(" / ");
}

/** One change against the confirmed coordinates. */
function ChangeText({ change: c }: { change: CoordinateChange }) {
  const { getDisplayName } = useLocales();
  const where = placeOf(c.coordinates);
  switch (c.kind) {
    case "point_added":
      return (
        <>
          New: {c.collection} at {where}
        </>
      );
    case "point_removed":
      return (
        <>
          Removed: {c.collection} at {where}
        </>
      );
    case "point_moved":
      return (
        <>
          Moved: {c.collection} from {placeOf(c.previousCoordinates)} to {where}
        </>
      );
    case "voice_changed":
      return c.voice ? (
        <>
          Voice: {c.collection} now uses {c.voice}
        </>
      ) : (
        <>Voice: {c.collection} no longer has a voice</>
      );
    case "source_only_changed":
      return c.sourceOnly ? (
        <>{c.collection} is now source only</>
      ) : (
        <>{c.collection} now receives translations</>
      );
    case "language_added":
      return <>Language added: {getDisplayName(c.locale ?? "")}</>;
    case "language_removed":
      return <>Language removed: {getDisplayName(c.locale ?? "")}</>;
  }
}

/** A step's state in the list, from the server's state for it. */
function stepState(plan: ReviewPlan, level: PlanLevel, done: boolean, waits = false): StepState {
  if (plan.next === level) return "next";
  const state = plan.steps.find((st) => st.level === level)?.state;
  if (state === "attention") return "attention";
  if (state ? state === "done" : done) return "done";
  return waits || state === "not_started" ? "waiting" : "open";
}

/** The plan's steps, drawn from the server's answer. */
export function ReviewPlanSteps({
  plan,
  ws,
  projectId,
  stream,
  onConfirmCoordinates,
  onInvolvement,
  onSettle,
  onScan,
  onCheckSource,
  checking,
  busy,
}: {
  plan: ReviewPlan;
  ws: string;
  projectId: string;
  stream: string;
  onConfirmCoordinates?: () => void;
  onInvolvement?: (v: ReviewInvolvement) => void;
  onSettle?: () => void;
  onScan?: () => void;
  /** Runs the checks on the source text of every document. */
  onCheckSource?: () => void;
  /** The person asked for that check, and it has not ended. */
  checking?: boolean;
  busy?: boolean;
}) {
  const { getDisplayName } = useLocales();
  const { coordinates, context, exceptions, languages, policy } = plan;
  const sum = (of: (l: ReviewPlan["languages"][number]) => number) =>
    languages.reduce((n, l) => n + of(l), 0);
  const failing = sum((l) => l.failing);
  const pages = sum((l) => l.pages);
  const pagesTotal = sum((l) => l.pagesTotal);
  const settleable = sum((l) => l.settleable);
  const held = plan.held ? sum((l) => l.held) : 0;
  const toConfirm = coordinatesOpen(coordinates);
  const untranslated = Object.entries(context.untranslated).filter(([, n]) => n > 0);
  const scanning = context.scan?.status === "queued" || context.scan?.status === "processing";
  const checkingSource = checking || exceptions.checking;
  const findings = (exceptions.sourceFindings ?? 0) + failing;
  const contextOpen = plan.steps.find((st) => st.level === "context");
  const params = { workspace: ws };
  const search = inProject(projectId, stream);
  const variant = (level: PlanLevel) => (plan.next === level ? "default" : "outline");

  const steps: StepItem[] = [
    {
      id: "coordinates",
      title: t("Where context applies"),
      state: stepState(plan, "coordinates", !toConfirm),
      fact:
        coordinates.confirmed && coordinates.changes.length > 0
          ? t("{count, plural, one {# change} other {# changes}}", {
              count: coordinates.changes.length,
            })
          : toConfirm
            ? t("To confirm")
            : undefined,
      children: (
        <>
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
            <dt className="text-muted-foreground">Languages</dt>
            <dd>
              {[coordinates.sourceLanguage, ...coordinates.targetLanguages]
                .map(getDisplayName)
                .join(", ")}
            </dd>
            {planProducts(coordinates.points).map((p) => (
              <Fragment key={p.product}>
                <dt className="text-muted-foreground">{p.product}</dt>
                <dd>{p.channels.join(", ")}</dd>
              </Fragment>
            ))}
          </dl>
          {coordinates.confirmed && coordinates.changes.length > 0 && (
            <ul data-testid="plan-coordinate-changes" className="space-y-1">
              {coordinates.changes.map((c, i) => (
                <li key={`${c.kind}-${c.collection ?? c.locale}-${i}`}>
                  <ChangeText change={c} />
                </li>
              ))}
            </ul>
          )}
          {toConfirm && onConfirmCoordinates && (
            <Button
              size="sm"
              variant={variant("coordinates")}
              disabled={busy}
              onClick={onConfirmCoordinates}
            >
              Confirm
            </Button>
          )}
        </>
      ),
    },
    {
      id: "context",
      title: t("Terms and rules"),
      state: stepState(
        plan,
        "context",
        context.waiting === 0 && untranslated.length === 0,
        scanning || !!context.scanWaiting,
      ),
      fact: scanning
        ? t("Reading your content, {percent}%", { percent: context.scan?.progress ?? 0 })
        : context.waiting > 0
          ? t("{count, number} to decide", { count: context.waiting })
          : untranslated.length > 0
            ? t("{count, plural, one {# translation missing} other {# translations missing}}", {
                count: untranslated.reduce((n, [, missing]) => n + missing, 0),
              })
            : undefined,
      children: (
        <>
          {untranslated.length > 0 && (
            <ul data-testid="plan-untranslated">
              {untranslated.map(([locale, n]) => (
                <Line
                  key={locale}
                  label={t("Missing in {language}", { language: getDisplayName(locale) })}
                  count={n}
                />
              ))}
            </ul>
          )}
          {contextOpen?.mine !== undefined && contextOpen.mine !== contextOpen.count && (
            <p data-testid="plan-context-team" className="text-muted-foreground">
              {t("{mine, number} of {count, number} are in your languages", {
                count: contextOpen.count,
                mine: contextOpen.mine,
              })}
            </p>
          )}
          <div className="text-muted-foreground space-y-1 empty:hidden">
            {context.scan?.status === "failed" &&
              !context.scanWaiting &&
              (context.scan.error ? (
                <div data-testid="plan-scan-error">
                  <p className="text-warning-ink">The scan for terms stopped.</p>
                  <p>{context.scan.error}</p>
                </div>
              ) : (
                <p>The last scan failed. The next push starts it again.</p>
              ))}
            <ScanWaiting waiting={context.scanWaiting} quotaResetsAt={context.quotaResetsAt} />
            {/* One reason that stops both jobs is shown once. */}
            {(!context.scanWaiting || context.scanWaiting !== context.proposalsWaiting) && (
              <ProposalsState context={context} />
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {(context.waiting > 0 || untranslated.length > 0) && (
              <Button asChild size="sm" variant={variant("context")}>
                <Link
                  to="/$workspace/review"
                  params={params}
                  search={{ ...search, kind: "suggestion" }}
                >
                  Review suggestions
                </Link>
              </Button>
            )}
            {onScan && !scanning && (
              <ChangeButton size="sm" variant="ghost" disabled={busy} onClick={onScan}>
                Scan again
              </ChangeButton>
            )}
          </div>
        </>
      ),
    },
    {
      id: "exceptions",
      title: t("Failed checks"),
      state: stepState(
        plan,
        "exceptions",
        exceptions.sourceFindings !== null && findings === 0 && !checkingSource,
      ),
      fact: checkingSource
        ? t("Checking…")
        : findings > 0
          ? t("{count, number} to fix", { count: findings })
          : exceptions.sourceFindings === null
            ? t("Not checked yet")
            : undefined,
      children: (
        <>
          <RuleList plan={plan} />
          {onCheckSource && (
            <Button
              size="sm"
              variant={exceptions.sourceFindings === null ? variant("exceptions") : "ghost"}
              disabled={checkingSource}
              onClick={onCheckSource}
            >
              {checkingSource
                ? t("Checking…")
                : exceptions.sourceFindings === null
                  ? t("Check the original")
                  : t("Check again")}
            </Button>
          )}
        </>
      ),
    },
    {
      id: "interfaces",
      title: t("Pages to read"),
      state: stepState(plan, "interfaces", pages === 0),
      fact:
        pages === 0
          ? undefined
          : plan.involvement === "context"
            ? t("{pages, number} of {total, number}", { pages, total: pagesTotal })
            : pages.toLocaleString(),
      children: (
        <>
          <label className="flex flex-wrap items-center gap-2">
            <span className="text-muted-foreground">People read</span>
            <select
              data-testid="plan-involvement"
              className="bg-background rounded-md border px-2 py-1 text-sm"
              value={plan.involvement}
              disabled={!onInvolvement || busy}
              onChange={(e) => onInvolvement?.(e.target.value as ReviewInvolvement)}
            >
              {(Object.keys(INVOLVEMENT_LABELS) as ReviewInvolvement[]).map((v) => (
                <option key={v} value={v}>
                  {INVOLVEMENT_LABELS[v]()}
                </option>
              ))}
            </select>
          </label>
          {plan.overrides.length > 0 && (
            <dl
              data-testid="plan-involvement-overrides"
              className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5"
            >
              {plan.overrides.map((o) => (
                <Fragment key={pointKey(o.coordinates)}>
                  <dt className="text-muted-foreground">{pointLabel(o.coordinates)}</dt>
                  <dd>{INVOLVEMENT_LABELS[o.involvement]()}</dd>
                </Fragment>
              ))}
            </dl>
          )}
          {pages > 0 && (
            <Button asChild size="sm" variant={variant("interfaces")}>
              <Link
                to="/$workspace/review"
                params={params}
                search={{ ...search, kind: "translation" }}
              >
                Read the pages
              </Link>
            </Button>
          )}
        </>
      ),
    },
  ];
  // Where a person reads every translation, the checks approve none.
  if (policy.settle !== "none") {
    const canSettle = policy.settle !== "held" && settleable > 0 && onSettle;
    const skipped =
      policy.auto?.skip === "no_one"
        ? t("No translation is approved after a run until a manager confirms step 1.")
        : policy.auto?.skip === "no_permission"
          ? t("No translation is approved after a run: {name} may no longer review this project.", {
              name: policy.auto.byName ?? policy.auto.by ?? "",
            })
          : undefined;
    steps.push({
      id: "policy",
      title: t("Approve the rest"),
      state: stepState(plan, "policy", settleable === 0 && held === 0, held > 0),
      fact:
        held > 0
          ? t("{count, number} after step 2", { count: held })
          : settleable > 0
            ? t("{count, number} ready", { count: settleable })
            : undefined,
      children:
        canSettle || skipped ? (
          <>
            {skipped && <p className="text-warning-ink">{skipped}</p>}
            {canSettle && (
              <ChangeButton
                size="sm"
                variant={variant("policy")}
                disabled={busy}
                onClick={onSettle}
              >
                {t(
                  "{count, plural, one {Approve the translation} other {Approve the # translations}}",
                  { count: settleable },
                )}
              </ChangeButton>
            )}
          </>
        ) : undefined,
    });
  }

  return (
    <section data-testid="review-plan">
      <StepList steps={steps} progress />
    </section>
  );
}

/** The review plan panel, read and written through the server. */
export function ReviewPlanPanel({ ws, projectId, stream }: ReviewPlanPanelProps) {
  const api = useApi();
  const qc = useQueryClient();
  const { can, data: permissions } = useCallerPermissions(projectId);
  const planKey = ["project", ws, projectId, stream, "review-plan"];
  const plan = useQuery({
    queryKey: planKey,
    queryFn: async () => planFromServer(await api.getReviewPlan!(ws, projectId, stream)),
    enabled: !!api.getReviewPlan,
    // Deciding in the queue behind the sheet changes what the plan counts.
    refetchOnMount: "always",
    // A push or a changed rule starts a check of the source.
    refetchInterval: (q) => (q.state.data?.exceptions.checking ? 3000 : false),
  });
  const following = useFollowing();
  const check = useMutation({
    mutationFn: async () => {
      const { job_id } = await api.runProjectChecks(ws, projectId, stream);
      const signal = following();
      const ended = await followJob(api, ws, job_id, signal);
      if (!ended && !signal.aborted) throw new JobFailed(t("The check is not finished yet."));
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: planKey }),
  });
  const update = useMutation({
    mutationKey: ["review-plan", ws, projectId, stream],
    mutationFn: (apply: () => Promise<unknown>) => apply(),
    onSuccess: () => {
      invalidateProjectQueries(qc, ws, projectId);
      // Approving by the plan takes translations off the queue beside it.
      invalidateReviewLanguages(qc, ws, projectId);
    },
  });
  function action<Args extends unknown[]>(
    allowed: boolean,
    apply: ((...args: Args) => Promise<unknown>) | undefined,
  ) {
    if (permissions && allowed && apply) {
      return (...args: Args) => update.mutate(() => apply(...args));
    }
  }

  if (!api.getReviewPlan) return null;
  return (
    <>
      {plan.isPending && <LinesShape lines={4} />}
      {plan.error && (
        <ErrorNotice
          error={plan.error}
          title="Couldn't load the review plan"
          onRetry={() => void plan.refetch()}
        />
      )}
      {update.error && (
        <ErrorNotice
          error={update.error}
          title="Couldn't update the review plan"
          variant="inline"
        />
      )}
      {check.error && (
        <ErrorNotice
          error={check.error}
          title={t("The source text was not checked")}
          variant="inline"
        />
      )}
      {plan.data && (
        <ReviewPlanSteps
          plan={plan.data}
          ws={ws}
          projectId={projectId}
          stream={stream}
          busy={update.isPending}
          onConfirmCoordinates={action(
            stream === "main" && can("manage_project"),
            api.confirmReviewCoordinates?.bind(api, ws, projectId),
          )}
          onInvolvement={action(
            can("manage_project"),
            api.setReviewInvolvement?.bind(api, ws, projectId),
          )}
          onSettle={action(can("review"), api.settleReviewPlan?.bind(api, ws, projectId, stream))}
          onCheckSource={permissions && can("review") ? () => check.mutate() : undefined}
          checking={check.isPending}
          onScan={action(can("manage_voice"), api.startReviewPlanScan?.bind(api, ws, projectId))}
        />
      )}
    </>
  );
}

/** Opens the review plan beside the queue. */
export function ReviewPlanButton(scope: ReviewPlanPanelProps) {
  const api = useApi();
  const [open, setOpen] = useState(false);
  if (!api.getReviewPlan) return null;
  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger asChild>
        <Button size="sm" variant="outline">
          {t("Review plan")}
        </Button>
      </SheetTrigger>
      <SheetContent
        className="flex w-full flex-col gap-0 data-[side=right]:sm:max-w-md"
        aria-describedby={undefined}
        // A step's link opens the queue the sheet covers.
        onClick={(e) => {
          if (e.target instanceof Element && e.target.closest("a:not([data-docs-link])"))
            setOpen(false);
        }}
      >
        <SheetHeader>
          <div className="flex items-center gap-1">
            <SheetTitle>{t("Review plan")}</SheetTitle>
            <SimpleTooltip content={t("How the review plan works")}>
              <Button asChild size="icon-xs" variant="ghost">
                <a
                  href="https://bowrain.cloud/docs/reviewing-a-large-project"
                  target="_blank"
                  rel="noreferrer"
                  data-docs-link
                  aria-label={t("How the review plan works")}
                >
                  <CircleHelp aria-hidden />
                </a>
              </Button>
            </SimpleTooltip>
          </div>
        </SheetHeader>
        <div className="flex-1 space-y-3 overflow-y-auto px-4 pb-4">
          <ReviewPlanPanel {...scope} />
        </div>
      </SheetContent>
    </Sheet>
  );
}
