import type { ReactElement, ReactNode } from "react";
import { CheckCircle2, Circle, Loader2, PauseCircle, TriangleAlert, XCircle } from "lucide-react";
import {
  Card,
  CardContent,
  LocaleLabel,
  LocalePill,
  Progress,
  SimpleTooltip,
  formatLocale,
  statusWord,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import {
  runLocales,
  type ConvergenceLocaleRow,
  type ConvergenceOutcome,
  type ConvergencePassView,
  type ConvergenceRunLocale,
  type ConvergenceRunModel,
} from "./convergence-model";

export interface ConvergenceRunLinkProps {
  className?: string;
  children: ReactNode;
}

export interface ConvergenceRunViewProps {
  /** The run, folded from the host's events or read from its record. */
  model: ConvergenceRunModel;
  /** Whether the run is still in flight. */
  running?: boolean;
  /** Whether the run was cancelled. */
  canceled?: boolean;
  /** True while a live connection (SSE) is opening/reconnecting. */
  connecting?: boolean;
  /**
   * How the run ended, for a host that holds it beside the model
   * (kapi-desktop). Without it the host says that itself.
   */
  result?: ConvergenceOutcome;
  /** Open a review surface filtered to a (collection, locale) scope waiting for review. */
  onOpenReview?: (scope: { collection?: string; locale?: string }) => void;
  /** Draws a link to the texts of a language that fail a check. Without it their number is text. */
  link?: (to: { locale: string }, props: ConvergenceRunLinkProps) => ReactElement;
}

/**
 * A run of the drafting: one row per language with how far it is now, how many
 * of its translations fail a check and where they came from. The row moves
 * while the run works. The passes of a run that needed several, and its log,
 * stand behind Details.
 */
export function ConvergenceRunView({
  model,
  running,
  canceled,
  connecting,
  result,
  onOpenReview,
  link,
}: ConvergenceRunViewProps) {
  const locales = runLocales(model.passes);
  // A run recorded without its counts by language still says how many fail.
  const failing =
    model.passes.reduce((last, p) => p.failingChecks ?? last, 0) -
    locales.reduce((sum, l) => sum + l.failing, 0);
  // One pass says no more than the rows do.
  const passes = model.passes.length > 1 ? model.passes : [];
  const logs = model.logs ?? [];
  const files = model.materializedFiles ?? 0;

  return (
    <Card data-slot="converge-run-view">
      <CardContent className="space-y-3 px-4">
        {locales.length === 0 ? (
          <p className="flex items-center gap-2 text-sm text-muted-foreground">
            {(running || connecting) && <Loader2 size={14} className="animate-spin" aria-hidden />}
            {connecting
              ? t("Connecting…")
              : running
                ? t("Looking for what there is to draft…")
                : t("Nothing was drafted.")}
          </p>
        ) : (
          <ul className="space-y-4">
            {locales.map((row) => (
              <LocaleRow key={row.locale} row={row} running={running} link={link} />
            ))}
          </ul>
        )}
        {failing > 0 && <p className="text-sm text-warning-ink">{failingLabel(failing)}</p>}

        {canceled && (
          <p
            className="flex items-center gap-1.5 border-t border-border pt-2 text-xs text-muted-foreground"
            data-slot="converge-canceled"
          >
            <XCircle size={13} />
            {t("Cancelled. What was drafted so far is kept. Run Catch up again for the rest.")}
          </p>
        )}

        {result ? (
          <ConvergeOutcomeBlock result={result} onOpenReview={onOpenReview} />
        ) : (
          model.done &&
          files > 0 && <p className="text-xs text-muted-foreground">{filesWritten(files)}</p>
        )}

        {passes.length + logs.length > 0 && (
          <details className="text-xs" data-slot="converge-details">
            <summary className="w-fit cursor-pointer rounded-sm text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring">
              {t("Details")}
            </summary>
            {passes.length > 0 && (
              <ol className="mt-2 space-y-2">
                {passes.map((pass, i) => (
                  <PassDetails key={pass.pass || i} pass={pass} />
                ))}
              </ol>
            )}
            {logs.length > 0 && (
              <div
                className="mt-2 max-h-40 space-y-0.5 overflow-y-auto rounded-md bg-muted/50 p-2 font-mono text-[11px]"
                data-slot="converge-logs"
              >
                {logs.map((line, i) => (
                  <div key={i} className="wrap-anywhere">
                    {line}
                  </div>
                ))}
              </div>
            )}
          </details>
        )}
      </CardContent>
    </Card>
  );
}

const filesWritten = (count: number) =>
  t("{count, plural, one {# translated file written} other {# translated files written}}", {
    count,
  });

const failingLabel = (count: number) =>
  t("{count, plural, one {# fails a check} other {# fail a check}}", { count });

/** Where the translations of a row came from: "7 with AI, 2 recycled". */
function origins({ viaAI, viaMemory, viaDraft }: ConvergenceLocaleRow): string {
  const parts: string[] = [];
  if (viaAI > 0) parts.push(t("{count, number} with AI", { count: viaAI }));
  if (viaMemory > 0) parts.push(t("{count, number} recycled", { count: viaMemory }));
  if (viaDraft > 0) parts.push(t("{count, number} from before", { count: viaDraft }));
  return parts.join(", ");
}

const drafted = ({ done, units }: ConvergenceLocaleRow) =>
  t("{done, number} of {units, number} drafted", { done, units });

/** One language: its state, its bar, and what there is to say about it. */
function LocaleRow({
  row,
  running,
  link,
}: { row: ConvergenceRunLocale } & Pick<ConvergenceRunViewProps, "running" | "link">) {
  const from = origins(row);
  return (
    <li
      className="space-y-1.5 text-sm"
      data-slot="converge-locale-row"
      data-locale={row.locale}
      data-state={row.state}
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="flex items-center gap-2 font-medium">
          <LocaleStateIcon row={row} running={running} />
          <LocaleLabel locale={row.locale} hideCode />
        </span>
        <span className="ml-auto flex flex-wrap gap-x-3 tabular-nums">
          {drafted(row)}
          {row.failing > 0 &&
            (link ? (
              link(
                { locale: row.locale },
                {
                  className:
                    "rounded-sm text-warning-ink underline underline-offset-2 outline-none hover:no-underline focus-visible:ring-2 focus-visible:ring-ring",
                  children: failingLabel(row.failing),
                },
              )
            ) : (
              <span className="text-warning-ink">{failingLabel(row.failing)}</span>
            ))}
        </span>
      </div>
      <Progress
        value={row.units > 0 ? Math.round((row.done / row.units) * 100) : 0}
        className="h-1.5"
        aria-label={formatLocale(row.locale).name}
        aria-valuetext={drafted(row)}
      />
      {from && <p className="text-xs text-muted-foreground tabular-nums">{from}</p>}
    </li>
  );
}

/** What one pass did, a line for each language. */
function PassDetails({ pass }: { pass: ConvergencePassView }) {
  return (
    <li data-slot="converge-pass-row" data-pass={pass.pass}>
      <p className="font-medium">
        {pass.maxPasses > 0
          ? t("Pass {n, number} of at most {max, number}", { n: pass.pass, max: pass.maxPasses })
          : t("Pass {n, number}", { n: pass.pass })}
      </p>
      <ul className="text-muted-foreground tabular-nums">
        {pass.rows.map((row) => {
          const failing = pass.failing?.[row.locale] ?? 0;
          return (
            <li key={row.locale} className="flex flex-wrap gap-x-3">
              <LocaleLabel locale={row.locale} hideCode />
              <span>{drafted(row)}</span>
              {origins(row) && <span>{origins(row)}</span>}
              {failing > 0 && <span>{failingLabel(failing)}</span>}
            </li>
          );
        })}
      </ul>
    </li>
  );
}

function LocaleStateIcon({ row, running }: { row: ConvergenceRunLocale; running?: boolean }) {
  if (running && row.state === "running") {
    return <Loader2 size={14} className="shrink-0 animate-spin text-primary" aria-hidden />;
  }
  if (running && row.state === "queued") {
    return <Circle size={14} className="shrink-0 text-muted-foreground/50" aria-hidden />;
  }
  if (row.failing > 0) {
    return <TriangleAlert size={14} className="shrink-0 text-warning-ink" aria-hidden />;
  }
  if (row.units > 0 && row.done >= row.units) {
    return (
      <CheckCircle2 size={14} className="shrink-0 text-success" aria-hidden />
    );
  }
  return <PauseCircle size={14} className="shrink-0 text-muted-foreground" aria-hidden />;
}

/**
 * The converged line. It claims the gates only where a gate matches: a run whose
 * locales no gate matches says no ship gates are declared, and the languages no
 * gate matches are named beside the gated verdict.
 */
function upToDateLine(result: ConvergenceOutcome): string {
  const locales = result.locales ?? [];
  const notGated = locales.filter((l) => l.ship_state === "not_gated").map((l) => l.locale);
  const gated = locales.some((l) => l.gated || l.ship_state !== "not_gated");
  if (locales.length > 0 && !gated) return t("Up to date. No ship gates are declared.");
  if (notGated.length > 0) {
    return t("Up to date. Every language with a ship gate can ship. Without one: {languages}.", {
      languages: notGated.map((l) => formatLocale(l).name).join(", "),
    });
  }
  return t("Up to date. Every language can ship.");
}

/** How the run ended, and what it left for a person (kapi-desktop). */
function ConvergeOutcomeBlock({
  result,
  onOpenReview,
}: {
  result: ConvergenceOutcome;
  onOpenReview?: (scope: { collection?: string; locale?: string }) => void;
}) {
  const parked = result.parked_scopes ?? [];
  const unwritten = result.unwritten ?? [];
  // A watch that ended before the run did leaves a result of what had landed
  // by then. While the run is still going it has no verdict, so neither the
  // up-to-date line nor the waiting-for-review line is shown.
  const watchEnded = result.watch !== undefined && !result.watch.complete;
  const stillRunning = watchEnded && result.run?.state === "running";
  return (
    <div className="border-t border-border pt-2" data-slot="converge-result">
      {watchEnded && (
        <div
          className="mb-2 rounded-md border border-warning/40 bg-warning/5 px-2 py-1.5"
          data-slot="convergence-watch-ended"
          data-run-state={result.run?.state ?? ""}
        >
          <p className="flex items-center gap-1.5 text-xs text-warning-ink">
            <Loader2 size={13} />
            {stillRunning
              ? t("The run is still running on the server.")
              : t("The run ended after the watch on it did.")}
          </p>
          <p className="mt-0.5 text-[11px] text-muted-foreground">
            {result.pull_skipped
              ? t("Nothing was pulled. Run it again to bring its work.")
              : t(
                  "These results are what had landed when the watch ended. Run it again for the rest.",
                )}
          </p>
        </div>
      )}
      {stillRunning ? null : result.converged ? (
        <p className="flex items-center gap-1.5 text-xs text-success">
          <CheckCircle2 size={13} />
          {upToDateLine(result)}
        </p>
      ) : (
        <div className="space-y-1.5">
          <p className="flex items-center gap-1.5 text-xs text-warning-ink">
            <PauseCircle size={13} />
            {t("Waiting for review by a person")}
          </p>
          <ul className="flex flex-wrap gap-1.5">
            {parked.map((s, i) => (
              <li key={`${s.locale}-${s.collection}-${i}`}>
                <SimpleTooltip content={t("Open Review filtered to this scope")}>
                  <button
                    type="button"
                    className="flex items-center gap-1 rounded-full border border-border px-2 py-0.5 text-xs hover:bg-accent"
                    onClick={() =>
                      onOpenReview?.({
                        collection: s.collection ?? "",
                        locale: s.locale,
                      })
                    }
                    data-slot="parked-scope-link"
                    aria-label={t("Review {scope}", {
                      scope: s.collection ? `${s.locale} · ${s.collection}` : s.locale,
                    })}
                  >
                    <LocalePill locale={s.locale} />
                    {s.collection && (
                      <span className="text-muted-foreground" translate="no">
                        {s.collection}
                      </span>
                    )}
                  </button>
                </SimpleTooltip>
              </li>
            ))}
          </ul>
        </div>
      )}
      {(result.blocked_on_source ?? 0) > 0 && (
        <div
          className="mt-2 rounded-md border border-warning/40 bg-warning/5 px-2 py-1.5"
          data-slot="convergence-source-hold"
        >
          <p className="text-[11px] text-warning-ink">
            {t(
              "{count, plural, one {# source text waits} other {# source texts wait}} for review before translation.",
              { count: result.blocked_on_source ?? 0 },
            )}
          </p>
          <p className="mt-0.5 text-[11px] text-muted-foreground">
            {result.stall_reason === "source_not_ready"
              ? t(
                  "Nothing was drafted for any language: a source text has to be {level} first. Approve the source texts on the Review page.",
                  { level: statusWord(result.translate_after || "written") },
                )
              : t("They were drafted in no language. Approve the source texts on the Review page.")}
          </p>
        </div>
      )}
      {unwritten.length > 0 && (
        <div
          className="mt-2 rounded-md border border-warning/40 bg-warning/5 px-2 py-1.5"
          data-slot="convergence-unwritten"
        >
          <p className="text-[11px] text-warning-ink">
            {t(
              "{count, plural, one {# translation was not written} other {# translations were not written}}. Every other translation was written.",
              { count: unwritten.length },
            )}
          </p>
          <ul className="mt-1 space-y-1">
            {unwritten.map((u, i) => (
              <li
                key={`${u.file}-${u.language}-${u.block}-${i}`}
                className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-[11px]"
                data-slot="convergence-unwritten-row"
                data-language={u.language}
              >
                <LocalePill locale={u.language} />
                <span className="font-mono" translate="no">
                  {u.file}
                </span>
                <span className="text-muted-foreground" translate="no">
                  {u.block}
                </span>
                <span className="basis-full text-muted-foreground">{u.reason}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
      {(result.materialized_files ?? 0) > 0 && (
        <p className="mt-1 text-xs text-muted-foreground">
          {filesWritten(result.materialized_files ?? 0)}
        </p>
      )}
    </div>
  );
}
