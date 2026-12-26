// The lenses of the project map (Apache-2.0): terms, voice profiles and the
// people who decide, each as tiles sized by how much of the project the node
// reaches and shaded by what needs a look, and the time strip, one column per
// day or week sized by how much changed and coloured by what kind of change it
// was. A measure the venue could not answer is drawn as not answered, never
// as zero.

import { useMemo } from "react";
import { cn } from "@neokapi/ui-primitives";
import { useContainerWidth } from "@neokapi/concept-ui";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import { AudioLines, Tag, User, Wrench } from "lucide-react";
import type { Lens, LensSummary, LensTile } from "../types";
import {
  LENS_MEASURES,
  PERIOD_KINDS,
  isToolActor,
  lensGroups,
  lensTone,
  measureOf,
  unavailableReason,
  type LensMeasure,
  type LensTone,
  type NodeLens,
  type PeriodKind,
} from "./lens";
import { squarify, tileTint } from "./model";
import { TINT_CLASS } from "./ProjectMap";

/** A lens's name, as its chip reads. */
export function lensLabel(lens: Lens): string {
  switch (lens) {
    case "places":
      return t("Places");
    case "terms":
      return t("Terms");
    case "voices":
      return t("Voices");
    case "people":
      return t("People");
    case "time":
      return t("Time");
  }
}

/** A measure's name, as the legend lists it. */
export function measureLabel(measure: LensMeasure): string {
  switch (measure) {
    case "breaks":
      return t("Breaks");
    case "suggestions":
      return t("Suggestions");
    case "findings":
      return t("Findings of the last check");
    case "failing_tone":
      return t("Failing tone rules");
    case "waiting":
      return t("Waiting reviews");
  }
}

/**
 * A measure the venue could not answer, as one phrase. Each measure has its
 * own message, so a translator words the whole of it rather than a name
 * dropped into a frame.
 */
export function measureUnanswered(measure: LensMeasure): string {
  switch (measure) {
    case "breaks":
      return t("Breaks (not available)");
    case "suggestions":
      return t("Suggestions (not available)");
    case "findings":
      return t("Findings (not available)");
    case "failing_tone":
      return t("Failing tone rules (not available)");
    case "waiting":
      return t("Waiting reviews (not available)");
  }
}

/** A measure's count on a tile, with its unit. */
function measurePhrase(measure: LensMeasure, count: number): string {
  switch (measure) {
    case "breaks":
      return t("{count, plural, one {# break} other {# breaks}}", { count });
    case "suggestions":
      return t("{count, plural, one {# suggestion} other {# suggestions}}", { count });
    case "findings":
      return t("{count, plural, one {# finding} other {# findings}}", { count });
    case "failing_tone":
      return t("{count, plural, one {# tone rule fails} other {# tone rules fail}}", { count });
    case "waiting":
      return t("{count, plural, one {# waiting} other {# waiting}}", { count });
  }
}

/** What a tile's size counts, with its unit. */
export function sizePhrase(size: LensSummary["size"], count: number): string {
  switch (size) {
    case "decisions":
      return t("{count, plural, one {# decision} other {# decisions}}", { count });
    case "operations":
      return t("{count, plural, one {# change} other {# changes}}", { count });
    default:
      return t("{count, plural, one {# block} other {# blocks}}", { count });
  }
}

/** The name of a value of a lens's grouping. */
export function groupLabel(value: string): string {
  switch (value) {
    case "approved":
      return t("Approved");
    case "suggested":
      return t("Suggested");
    case "forbidden":
      return t("Forbidden");
    case "never_translate":
      return t("Never translate");
    case "person":
      return t("People");
    case "agent":
      return t("Agents");
    case "tool":
      return t("Tools");
    case "":
      return t("Other");
    default:
      return value;
  }
}

/** The name of a kind of operation on the time strip. */
export function periodKindLabel(kind: string): string {
  switch (kind) {
    case "decision":
      return t("Decisions");
    case "rule":
      return t("Rule changes");
    case "suggestion":
      return t("Suggestions");
    case "check":
      return t("Checks");
    case "push":
      return t("Pushes");
    default:
      return kind;
  }
}

/** A kind of change the venue could not count for a period, as one phrase. */
export function periodKindUnanswered(kind: string): string {
  switch (kind) {
    case "decision":
      return t("Decisions (not available)");
    case "rule":
      return t("Rule changes (not available)");
    case "suggestion":
      return t("Suggestions (not available)");
    case "check":
      return t("Checks (not available)");
    case "push":
      return t("Pushes (not available)");
    default:
      return t("{kind} (not available)", { kind });
  }
}

/** How many changes of one kind a period holds, with its unit. */
export function periodKindCount(kind: string, count: number): string {
  switch (kind) {
    case "decision":
      return t("{count, plural, one {# decision} other {# decisions}}", { count });
    case "rule":
      return t("{count, plural, one {# rule change} other {# rule changes}}", { count });
    case "suggestion":
      return t("{count, plural, one {# suggestion} other {# suggestions}}", { count });
    case "check":
      return t("{count, plural, one {# check} other {# checks}}", { count });
    case "push":
      return t("{count, plural, one {# push} other {# pushes}}", { count });
    default:
      return t("{kind}: {count, number}", { kind, count });
  }
}

/** What a lens tile is called. A person the workspace does not list has no name. */
export function lensTileLabel(tile: LensTile): string {
  if (tile.ref.label) return tile.ref.label;
  if (tile.ref.id) return tile.ref.id;
  return tile.ref.kind === "person" ? t("Unknown person") : "–";
}

const LENS_TONE_CLASS: Record<Exclude<LensTone, "settled">, string> = {
  alert: "border-2 border-destructive bg-destructive/5",
  attention: "border border-warning bg-warning/25",
  empty: "border border-dashed bg-muted/40",
};

/** The fill of each kind of operation; the legend draws the same. */
export const PERIOD_KIND_CLASS: Record<PeriodKind, string> = {
  decision: "bg-sky-500/70",
  rule: "bg-violet-500/70",
  suggestion: "bg-amber-500/70",
  check: "bg-emerald-500/70",
  push: "bg-slate-500/60",
};

function TileMark({ lens, tile }: { lens: NodeLens; tile: LensTile }) {
  const cls = "size-3.5 shrink-0 text-muted-foreground";
  if (lens === "people") {
    return isToolActor(tile) ? (
      <Wrench className={cls} aria-label={t("Agent or tool")} data-testid="tool-marker" />
    ) : (
      <User className={cls} aria-hidden />
    );
  }
  if (lens === "voices") return <AudioLines className={cls} aria-hidden />;
  return <Tag className={cls} aria-hidden />;
}

/** One group of a lens as a treemap of its tiles. */
function LensTreemap({
  summary,
  tiles,
  largest,
  onOpen,
}: {
  summary: LensSummary;
  tiles: LensTile[];
  largest: number;
  onOpen?: (tile: LensTile) => void;
}) {
  const lens = summary.lens as NodeLens;
  const [boxRef, measured] = useContainerWidth<HTMLDivElement>();
  const width = measured || 600;
  // A group holding a small share of the lens gets a shorter box.
  const share = largest > 0 ? tiles.reduce((s, x) => s + x.size, 0) / largest : 1;
  const height = Math.round(Math.min(Math.max(width * 0.3 * Math.min(1, 0.4 + share), 120), 340));
  const rects = useMemo(
    () => squarify(tiles, (tile) => tile.size, width, height),
    [tiles, width, height],
  );
  const biggest = tiles.reduce((m, x) => Math.max(m, x.size), 0);
  const empty = tiles.filter((x) => x.size === 0);
  const unanswered = (m: LensMeasure) => unavailableReason(summary.unavailable, m) !== undefined;

  const titleOf = (tile: LensTile) =>
    [
      lensTileLabel(tile),
      sizePhrase(summary.size, tile.size),
      ...LENS_MEASURES[lens].map((m) => {
        const v = measureOf(tile, m);
        return v === undefined ? measureUnanswered(m) : measurePhrase(m, v);
      }),
    ].join(" · ");

  return (
    <div className="flex flex-col gap-2">
      <div
        ref={boxRef}
        className="relative w-full overflow-hidden rounded-lg"
        style={{ height: rects.length > 0 ? height : undefined }}
      >
        {rects.map(({ item: tile, x, y, w, h }) => {
          const tone = lensTone(lens, tile);
          const tiny = w < 72 || h < 52;
          const facts = LENS_MEASURES[lens]
            .map((m) => ({ m, v: measureOf(tile, m) }))
            .filter(({ m, v }) => (v ?? 0) > 0 && !unanswered(m));
          return (
            <button
              key={`${tile.ref.kind}:${tile.ref.id}`}
              type="button"
              onClick={() => onOpen?.(tile)}
              disabled={!onOpen}
              data-testid="lens-tile"
              data-tone={tone}
              data-id={tile.ref.id}
              title={titleOf(tile)}
              className={cn(
                "absolute flex flex-col items-start justify-between gap-1 overflow-hidden rounded-md p-2 text-left text-sm text-foreground transition-shadow hover:shadow-md focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default",
                tone === "settled"
                  ? TINT_CLASS[tileTint(tile.size, biggest)]
                  : LENS_TONE_CLASS[tone],
                tiny && "p-1",
              )}
              style={{
                left: `${(x / width) * 100}%`,
                top: y,
                width: `calc(${(w / width) * 100}% - 4px)`,
                height: Math.max(h - 4, 0),
              }}
            >
              <span className="flex min-w-0 max-w-full items-center gap-1.5">
                <TileMark lens={lens} tile={tile} />
                <span className="truncate font-medium" translate="no">
                  {lensTileLabel(tile)}
                </span>
              </span>
              <span
                hidden={tiny}
                className="flex flex-wrap gap-x-2 text-[11px] text-muted-foreground tabular-nums"
              >
                <span>{sizePhrase(summary.size, tile.size)}</span>
                {facts.map(({ m, v }) => (
                  <span
                    key={m}
                    className={cn(
                      (m === "breaks" || m === "failing_tone") && "text-destructive",
                      (m === "suggestions" || m === "findings" || m === "waiting") &&
                        "text-warning-ink",
                    )}
                  >
                    {measurePhrase(m, v!)}
                  </span>
                ))}
              </span>
            </button>
          );
        })}
      </div>
      {empty.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {empty.map((tile) => (
            <button
              key={`${tile.ref.kind}:${tile.ref.id}`}
              type="button"
              onClick={() => onOpen?.(tile)}
              disabled={!onOpen}
              data-testid="lens-tile"
              data-tone="empty"
              data-id={tile.ref.id}
              title={titleOf(tile)}
              className="inline-flex items-center gap-1.5 rounded-md border border-dashed px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted"
            >
              <TileMark lens={lens} tile={tile} />
              {t("{name}, {size}", {
                name: lensTileLabel(tile),
                size: sizePhrase(summary.size, 0),
              })}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

export interface LensMapProps {
  /** A terms, voices or people lens. */
  summary: LensSummary;
  onOpen?: (tile: LensTile) => void;
  className?: string;
}

/** A lens's tiles, one treemap per group when the lens is grouped. */
export function LensMap({ summary, onOpen, className }: LensMapProps) {
  const groups = lensGroups(summary);
  const largest = groups.reduce(
    (m, g) =>
      Math.max(
        m,
        g.tiles.reduce((s, x) => s + x.size, 0),
      ),
    0,
  );
  if (summary.tiles.length === 0) {
    return (
      <p className={cn("text-xs text-muted-foreground", className)} data-testid="lens-map">
        {t("Nothing of this kind within these filters.")}
      </p>
    );
  }
  return (
    <div className={cn("flex flex-col gap-4", className)} data-testid="lens-map">
      {groups.map((g) => (
        <section
          key={g.value}
          aria-label={summary.group_by ? groupLabel(g.value) : undefined}
          data-testid="lens-group"
          data-group={g.value}
          className="flex flex-col gap-1.5"
        >
          {summary.group_by && (
            <h3 className="flex items-baseline gap-1.5 text-xs font-medium text-muted-foreground">
              {groupLabel(g.value)}
              <span className="tabular-nums">{g.tiles.length}</span>
            </h3>
          )}
          <LensTreemap summary={summary} tiles={g.tiles} largest={largest} onOpen={onOpen} />
        </section>
      ))}
    </div>
  );
}

/** What a lens tile's outline and fill say, and which measures were not answered. */
export function LensLegend({ summary }: { summary: LensSummary }) {
  const lens = summary.lens as NodeLens;
  if (lens === "time") return <TimeLegend summary={summary} />;
  const alert: LensMeasure | undefined =
    lens === "terms" ? "breaks" : lens === "voices" ? "failing_tone" : undefined;
  const attention = LENS_MEASURES[lens].filter((m) => m !== alert);
  const item = (m: LensMeasure, swatch: string) => {
    const why = unavailableReason(summary.unavailable, m);
    return (
      <li
        key={m}
        className={cn("flex items-center gap-1.5", why && "opacity-60")}
        title={why}
        data-testid="lens-legend-item"
        data-measure={m}
        data-answered={why ? "false" : "true"}
      >
        <span className={cn("size-3 rounded-sm", swatch)} />
        {why ? measureUnanswered(m) : measureLabel(m)}
      </li>
    );
  };
  return (
    <ul className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-muted-foreground">
      <li className="flex items-center gap-1.5">
        <span className="size-3 rounded-sm border border-sky-500/40 bg-sky-500/30" />
        {t("Settled")}
      </li>
      {alert && item(alert, "border-2 border-destructive")}
      {attention.map((m) => item(m, "border border-warning bg-warning/25"))}
    </ul>
  );
}

function TimeLegend({ summary }: { summary: LensSummary }) {
  return (
    <ul className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-muted-foreground">
      {PERIOD_KINDS.map((k) => {
        const why = unavailableReason(summary.unavailable, k);
        return (
          <li
            key={k}
            className={cn("flex items-center gap-1.5", why && "opacity-60")}
            title={why}
            data-testid="lens-legend-item"
            data-measure={k}
            data-answered={why ? "false" : "true"}
          >
            <span className={cn("size-3 rounded-sm", PERIOD_KIND_CLASS[k])} />
            {why ? periodKindUnanswered(k) : periodKindLabel(k)}
          </li>
        );
      })}
    </ul>
  );
}

export interface TimeStripProps {
  /** A time lens. */
  summary: LensSummary;
  /** Open the feed for a period; without it the columns are not buttons. */
  onOpen?: (tile: LensTile) => void;
  className?: string;
}

/** The time strip: one column per period, oldest first, stacked by kind of change. */
export function TimeStrip({ summary, onOpen, className }: TimeStripProps) {
  const { locale } = useNeokapi();
  const tiles = useMemo(
    () => [...summary.tiles].sort((a, b) => (a.from ?? a.ref.id).localeCompare(b.from ?? b.ref.id)),
    [summary.tiles],
  );
  const largest = tiles.reduce((m, x) => Math.max(m, x.size), 0);
  const fmt = useMemo(() => {
    try {
      return new Intl.DateTimeFormat(locale || undefined, {
        month: "short",
        day: "numeric",
        timeZone: "UTC",
      });
    } catch {
      return new Intl.DateTimeFormat(undefined, {
        month: "short",
        day: "numeric",
        timeZone: "UTC",
      });
    }
  }, [locale]);
  const dayOf = (iso: string | undefined) => {
    if (!iso) return "";
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? iso : fmt.format(d);
  };
  const unanswered = (k: string) => unavailableReason(summary.unavailable, k) !== undefined;

  if (tiles.length === 0) {
    return (
      <p className={cn("text-xs text-muted-foreground", className)} data-testid="time-strip">
        {t("Nothing changed in these periods.")}
      </p>
    );
  }
  return (
    <div className={cn("overflow-x-auto", className)}>
      <ol
        className="flex min-w-max items-end gap-1 pb-1"
        style={{ height: 200 }}
        data-testid="time-strip"
        aria-label={summary.period === "week" ? t("Weeks") : t("Days")}
      >
        {tiles.map((tile) => {
          const label =
            summary.period === "week"
              ? t("Week of {date}", { date: dayOf(tile.from ?? tile.ref.id) })
              : dayOf(tile.from ?? tile.ref.id);
          const kinds = PERIOD_KINDS.map((k) => ({ k, n: tile.kinds?.[k] ?? 0 })).filter(
            (x) => x.n > 0,
          );
          const facts = PERIOD_KINDS.map((k) =>
            unanswered(k) ? periodKindUnanswered(k) : periodKindCount(k, tile.kinds?.[k] ?? 0),
          );
          const share = largest > 0 ? tile.size / largest : 0;
          return (
            <li key={tile.ref.id} className="flex h-full w-10 shrink-0 flex-col items-center">
              <button
                type="button"
                onClick={() => onOpen?.(tile)}
                disabled={!onOpen}
                data-testid="period-tile"
                data-id={tile.ref.id}
                data-size={tile.size}
                title={[label, sizePhrase("operations", tile.size), ...facts].join(" · ")}
                aria-label={t("{period}: {changes}", {
                  period: label,
                  changes: sizePhrase("operations", tile.size),
                })}
                className="group flex w-full flex-1 flex-col items-stretch justify-end rounded-md px-1 pt-1 hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default"
              >
                <span className="mb-0.5 text-center text-[10px] text-muted-foreground tabular-nums">
                  {tile.size > 0 ? tile.size : ""}
                </span>
                <span
                  className={cn(
                    "flex w-full flex-col-reverse overflow-hidden rounded-sm",
                    tile.size === 0 && "border border-dashed",
                  )}
                  style={{ height: `${Math.max(share * 100, tile.size > 0 ? 6 : 2)}%` }}
                >
                  {kinds.map(({ k, n }) => (
                    <span
                      key={k}
                      data-kind={k}
                      className={PERIOD_KIND_CLASS[k]}
                      style={{ height: `${(n / Math.max(tile.size, 1)) * 100}%` }}
                    />
                  ))}
                </span>
              </button>
              <span className="mt-1 w-full truncate text-center text-[10px] text-muted-foreground">
                {dayOf(tile.from ?? tile.ref.id)}
              </span>
            </li>
          );
        })}
      </ol>
    </div>
  );
}
