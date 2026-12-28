// The project map with zoom (Apache-2.0). On a source that answers slices it
// groups the project's files by any axis they sit on: tap a tile to keep its
// value as a filter and group by the next axis that splits what is left, tap
// a file to open its page. The trail above the map holds the filters, each
// removable. A source that answers lenses also draws the project through
// terms, voice profiles, people or time, within the same filters. A source
// without slices shows the points, and a tap on a point shows its files.

import { useEffect, useMemo, useRef, useState } from "react";
import { Button, cn } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import {
  AudioLines,
  CalendarDays,
  ChevronRight,
  Focus,
  LayoutGrid,
  MapPin,
  Tag,
  User,
  X,
} from "lucide-react";
import type { ContextDataSource } from "../source";
import type {
  AxisFilter,
  Lens,
  LensQuery,
  LensSummary,
  LensTile,
  MapAxis,
  MapSummary,
  MapTile,
  RelationSubject,
} from "../types";
import { LENSES } from "../types";
import { NoteStrip, PaneError, PaneSkeleton } from "../atoms";
import { AxisRowShape, MapShape } from "../shapes";
import { FocusTrail } from "./FocusTrail";
import { axisLabel, sliceValueLabel } from "./labels";
import { MapLegend, ProjectMap } from "./ProjectMap";
import { LENS_GROUP_BY, type PeriodLink, lensTileRef, periodLink } from "./lens";
import { LensLegend, LensMap, TimeStrip, lensLabel } from "./LensViews";
import {
  OPENING_AXIS,
  type SliceState,
  defaultAxis,
  drawingFor,
  formatFilter,
  needsALook,
  nextAxis,
  shouldAdvance,
  withFilter,
  withoutFilter,
} from "./slice";
import { GeoView } from "./SliceGeo";
import { BandsView, SequenceView, TileCounts } from "./SliceViews";
import { useLens, useMap, useMapSlice } from "./useNav";

export interface ExploreMapProps {
  source: ContextDataSource;
  /** The project's name, the trail's first chip. */
  project: string;
  /** The point to start zoomed into, when a link carried one (a source without slices). */
  point?: string;
  /** Called when the zoom moves, so a surface can mirror it into its URL. */
  onZoom?: (point: string | undefined) => void;
  /** The slice to open at, when a link carried one. */
  slice?: SliceState;
  /** Called when the reader moves the slice, so a surface can mirror it into its URL. */
  onSlice?: (slice: SliceState) => void;
  /** Open a node's Focus page: a point from its tile, a file from a zoomed tile. */
  onOpen: (ref: RelationSubject) => void;
  /** Open the project's feed for a period of the time lens, narrowed by the slice's filters. */
  onOpenPeriod?: (period: PeriodLink) => void;
  className?: string;
}

export function ExploreMap(props: ExploreMapProps) {
  return props.source.mapSlice ? <SlicedMap {...props} /> : <PointMap {...props} />;
}

/** The map of points, for a source that cannot slice. */
function PointMap({ source, project, point, onZoom, onOpen, className }: ExploreMapProps) {
  const [zoom, setZoom] = useState<string | undefined>(point);
  const map = useMap(source, zoom === undefined ? undefined : { point: zoom, by: "document" });

  const move = (next: string | undefined) => {
    setZoom(next);
    onZoom?.(next);
  };

  const steps =
    zoom === undefined
      ? []
      : [{ ref: { kind: "point" as const, id: zoom }, label: zoom || t("Project default") }];

  return (
    <div className={cn("@container flex flex-col gap-3", className)} data-testid="explore-map">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <FocusTrail
          project={project}
          steps={steps}
          onOpen={(ref) => (ref ? onOpen(ref) : move(undefined))}
        />
        {zoom !== undefined && (
          <Button variant="outline" size="sm" onClick={() => onOpen({ kind: "point", id: zoom })}>
            <Focus className="size-3.5" aria-hidden />
            {t("Open this place")}
          </Button>
        )}
      </div>
      {map.loading ? (
        <MapShape />
      ) : map.error ? (
        <PaneError error={map.error} />
      ) : map.data ? (
        <>
          <NoteStrip notes={map.data.notes} />
          <ProjectMap
            summary={map.data}
            onOpen={(tile) => {
              if (tile.ref.kind === "point") move(tile.ref.id);
              else if (tile.ref.kind === "document") onOpen({ kind: "document", id: tile.ref.id });
            }}
          />
        </>
      ) : null}
    </div>
  );
}

function sameWhere(a: readonly AxisFilter[] | undefined, b: readonly AxisFilter[]): boolean {
  const x = (a ?? []).map(formatFilter).join("\n");
  return x === b.map(formatFilter).join("\n");
}

/** The map grouped by an axis within filters. */
function SlicedMap({
  source,
  project,
  slice,
  onSlice,
  onOpen,
  onOpenPeriod,
  className,
}: ExploreMapProps) {
  const [state, setState] = useState<SliceState>(() => ({
    groupBy: slice?.groupBy,
    where: slice?.where ?? [],
    lens: slice?.lens,
    period: slice?.period,
  }));
  // Whether the axis grouped by was picked by a tap rather than by the reader.
  // Only such an axis moves on when the narrower slice turns out to hold one
  // value of it.
  const auto = useRef(false);
  // The names of the values the reader has filtered by, for the trail.
  const names = useRef(new Map<string, string>());
  // The answer that was only needed for the list of axes. It is set until the
  // answer for the axis the map opens on is there, and its tiles are not drawn.
  const [forAxes, setForAxes] = useState<MapSummary>();

  // Follow a slice the surface moves to on its own, such as the browser's Back.
  const asked = `${slice?.groupBy ?? ""}|${slice?.lens ?? ""}|${slice?.period ?? ""}|${(slice?.where ?? []).map(formatFilter).join("\n")}`;
  const mounted = useRef(false);
  useEffect(() => {
    if (!mounted.current) {
      mounted.current = true;
      return;
    }
    setState((cur) =>
      cur.groupBy === slice?.groupBy &&
      cur.lens === slice?.lens &&
      cur.period === slice?.period &&
      sameWhere(slice?.where, cur.where)
        ? cur
        : {
            groupBy: slice?.groupBy,
            where: slice?.where ?? [],
            lens: slice?.lens,
            period: slice?.period,
          },
    );
    // `asked` stands for the slice.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [asked]);

  const request = useMemo(
    () => ({ groupBy: state.groupBy ?? OPENING_AXIS, where: state.where }),
    [state.groupBy, state.where],
  );
  const answer = useMapSlice(source, request);
  const lens: Lens = source.lens ? (state.lens ?? "places") : "places";
  const lensQuery = useMemo<LensQuery | undefined>(
    () =>
      lens === "places"
        ? undefined
        : {
            lens,
            groupBy: LENS_GROUP_BY[lens],
            where: state.where,
            period: lens === "time" ? state.period : undefined,
          },
    [lens, state.where, state.period],
  );
  const lensAnswer = useLens(source, lensQuery);
  const data = answer.data ?? undefined;
  // The answer for the slice asked, not the one before it.
  const current = data && data.group_by === request.groupBy && sameWhere(data.where, request.where);

  const move = (next: SliceState) => {
    setState(next);
    onSlice?.(next);
  };

  useEffect(() => {
    if (!data || !current || !data.axes) return;
    if (state.groupBy === undefined) {
      // Nothing picked yet: group by the coarsest axis that splits the project.
      setForAxes(data);
      setState((s) => ({ ...s, groupBy: defaultAxis(data.axes!, s.where) }));
      return;
    }
    setForAxes(undefined);
    if (auto.current && shouldAdvance(data.axes, state.where, state.groupBy)) {
      move({ ...state, groupBy: nextAxis(data.axes, state.where, state.groupBy) });
    }
    // move and state are read at the answer's arrival; the answer drives this.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data, current]);

  const axis = current ? data?.axis : undefined;
  const axes: MapAxis[] = data?.axes ?? [];
  const opening = !data || state.groupBy === undefined || (!current && data === forAxes);
  const axesLoading = !data && !answer.error;

  const tap = (tile: MapTile) => {
    if (tile.ref.kind === "document") {
      onOpen({ kind: "document", id: tile.ref.id });
      return;
    }
    if (!data?.group_by) return;
    // The "not set" tile keeps the files on no value of the axis: its empty
    // value (absent on the wire) is the filter the venue reads that way.
    const filter = { axis: data.group_by, value: tile.value ?? "" };
    names.current.set(formatFilter(filter), sliceValueLabel(tile, data.axis));
    const where = withFilter(state.where, filter);
    auto.current = true;
    move({ ...state, groupBy: nextAxis(axes, where, data.group_by), where });
  };

  const pick = (name: string) => {
    auto.current = false;
    move({ ...state, groupBy: name });
  };

  const look = current && data ? needsALook(data.tiles) : [];
  const drawing = drawingFor(axis?.kind);
  const viewProps = { tiles: data?.tiles ?? [], axis, onOpen: tap };

  return (
    <div className={cn("@container flex flex-col gap-3", className)} data-testid="explore-map">
      <SliceTrail
        project={project}
        where={state.where}
        axes={axes}
        nameOf={(f) => names.current.get(formatFilter(f)) ?? (f.value || t("Not set"))}
        onProject={() => {
          auto.current = false;
          move({ ...state, groupBy: undefined, where: [] });
        }}
        onRemove={(i) => {
          auto.current = false;
          move({ ...state, where: withoutFilter(state.where, i) });
        }}
      />
      {(source.lens || axes.length > 0 || axesLoading) && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          {source.lens && (
            <LensPicker
              value={lens}
              onPick={(next) => {
                auto.current = false;
                move({ ...state, lens: next === "places" ? undefined : next });
              }}
            />
          )}
          {/* A row of its own, so that the number of axes does not move the map. */}
          {lens === "places" && (axes.length > 0 || axesLoading) && (
            <div className="basis-full">
              {axes.length > 0 ? (
                <AxisPicker axes={axes} value={state.groupBy} onPick={pick} where={state.where} />
              ) : (
                <AxisRowShape />
              )}
            </div>
          )}
          {lens === "time" && (
            <PeriodPicker
              value={state.period ?? "day"}
              onPick={(period) => move({ ...state, period })}
            />
          )}
        </div>
      )}
      {lensQuery ? (
        <LensBody
          query={lensQuery}
          error={lensAnswer.error}
          data={lensAnswer.data ?? undefined}
          onOpen={(tile) => {
            const ref = lensTileRef(tile);
            if (ref) onOpen(ref);
            else onOpenPeriod?.(periodLink(tile, state.where, axes));
          }}
          canOpenPeriod={!!onOpenPeriod}
        />
      ) : answer.error ? (
        <PaneError error={answer.error} />
      ) : opening ? (
        <MapShape counts />
      ) : (
        <div
          className={cn("flex flex-col gap-3", !current && "opacity-60")}
          aria-busy={!current || undefined}
        >
          <p className="text-xs text-muted-foreground tabular-nums">
            {t(
              "{blocks, plural, one {# block} other {# blocks}} in {files, plural, one {# file} other {# files}}",
              { blocks: data.blocks, files: data.files ?? 0 },
            )}
          </p>
          <NoteStrip notes={data.notes} />
          {look.length > 0 && <NeedsALook tiles={look} axis={axis} onOpen={tap} />}
          {drawing === "sequence" ? (
            <SequenceView {...viewProps} />
          ) : drawing === "bands" ? (
            <BandsView {...viewProps} />
          ) : drawing === "geo" ? (
            <GeoView {...viewProps} />
          ) : (
            <ProjectMap
              summary={data}
              onOpen={tap}
              labelOf={(tile) => sliceValueLabel(tile, axis)}
              hideLegend
            />
          )}
          <MapLegend unavailable={data.unavailable} />
        </div>
      )}
    </div>
  );
}

const LENS_ICON: Record<Lens, typeof MapPin> = {
  places: MapPin,
  terms: Tag,
  voices: AudioLines,
  people: User,
  time: CalendarDays,
};

/** Which lens the map is drawn through: places (the map itself), terms, voices, people or time. */
function LensPicker({ value, onPick }: { value: Lens; onPick: (lens: Lens) => void }) {
  return (
    <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label={t("Lens")}>
      {LENSES.map((l) => {
        const on = l === value;
        const Icon = LENS_ICON[l];
        return (
          <button
            key={l}
            type="button"
            aria-pressed={on}
            onClick={() => onPick(l)}
            data-testid="lens-chip"
            data-lens={l}
            className={cn(
              "inline-flex h-7 items-center gap-1.5 rounded-full border px-3 text-xs transition-colors",
              on ? "border-foreground bg-foreground text-background" : "hover:bg-muted",
            )}
          >
            <Icon className="size-3.5" aria-hidden />
            {lensLabel(l)}
          </button>
        );
      })}
    </div>
  );
}

/** The time strip's period: days or weeks. */
function PeriodPicker({
  value,
  onPick,
}: {
  value: "day" | "week";
  onPick: (period: "day" | "week") => void;
}) {
  const options: ("day" | "week")[] = ["day", "week"];
  return (
    <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label={t("Period")}>
      {options.map((o) => (
        <button
          key={o}
          type="button"
          aria-pressed={o === value}
          onClick={() => onPick(o)}
          className={cn(
            "inline-flex h-7 items-center rounded-full border px-3 text-xs transition-colors",
            o === value ? "border-primary bg-primary text-primary-foreground" : "hover:bg-muted",
          )}
        >
          {o === "day" ? t("Days") : t("Weeks")}
        </button>
      ))}
    </div>
  );
}

/** How many nodes a lens holds within the filters. */
function lensCount(data: LensSummary): string {
  switch (data.lens) {
    case "terms":
      return t("{count, plural, one {# term} other {# terms}}", { count: data.total });
    case "voices":
      return t("{count, plural, one {# voice profile} other {# voice profiles}}", {
        count: data.total,
      });
    case "people":
      return t(
        "{count, plural, one {# person, agent or tool} other {# people, agents and tools}}",
        { count: data.total },
      );
    case "time":
      return data.period === "week"
        ? t("{count, plural, one {# week} other {# weeks}}", { count: data.tiles.length })
        : t("{count, plural, one {# day} other {# days}}", { count: data.tiles.length });
  }
}

/** A lens's answer: its counts, notes, tiles or strip, and legend. */
function LensBody({
  query,
  data,
  error,
  onOpen,
  canOpenPeriod,
}: {
  query: LensQuery;
  data?: LensSummary;
  error?: Error | null;
  onOpen: (tile: LensTile) => void;
  canOpenPeriod: boolean;
}) {
  if (error) return <PaneError error={error} />;
  if (!data) return <PaneSkeleton rows={5} />;
  // The answer for the lens asked, not the one before it.
  const current =
    data.lens === query.lens &&
    sameWhere(data.where, query.where ?? []) &&
    (query.lens !== "time" || (data.period ?? "day") === (query.period ?? "day"));
  return (
    <div
      className={cn("flex flex-col gap-3", !current && "opacity-60")}
      aria-busy={!current || undefined}
      data-testid="lens-body"
      data-lens={data.lens}
    >
      <p className="text-xs text-muted-foreground tabular-nums">
        {t("{nodes} in {files, plural, one {# file} other {# files}}", {
          nodes: lensCount(data),
          files: data.files,
        })}
        {data.lens !== "time" && data.total > data.tiles.length && (
          <>
            {" · "}
            {t("the largest {count} shown", { count: data.tiles.length })}
          </>
        )}
        {data.lens === "terms" && (
          <>
            {" · "}
            {t("counted when the files were last read")}
          </>
        )}
        {data.lens === "time" && (
          <>
            {" · "}
            {t("days in UTC")}
          </>
        )}
      </p>
      <NoteStrip notes={data.notes} />
      {data.lens === "time" ? (
        <TimeStrip summary={data} onOpen={canOpenPeriod ? onOpen : undefined} />
      ) : (
        <LensMap summary={data} onOpen={onOpen} />
      )}
      <LensLegend summary={data} />
    </div>
  );
}

/** The trail of a slice: the project, then each filter as a removable chip. */

function SliceTrail({
  project,
  where,
  axes,
  nameOf,
  onProject,
  onRemove,
}: {
  project: string;
  where: readonly AxisFilter[];
  axes: readonly MapAxis[];
  nameOf: (filter: AxisFilter) => string;
  onProject: () => void;
  onRemove: (index: number) => void;
}) {
  const axisOf = (name: string) => axes.find((a) => a.name === name) ?? name;
  return (
    <nav aria-label={t("Trail")} className="min-w-0">
      <ol className="flex flex-wrap items-center gap-1">
        <li>
          <button
            type="button"
            onClick={onProject}
            aria-current={where.length === 0 ? "page" : undefined}
            className="inline-flex h-7 items-center gap-1.5 rounded-full border bg-background px-2.5 text-xs hover:bg-muted"
          >
            <LayoutGrid className="size-3.5 text-muted-foreground" aria-hidden />
            <span className="max-w-40 truncate">{project}</span>
          </button>
        </li>
        {where.map((filter, i) => {
          const label = `${axisLabel(axisOf(filter.axis))}: ${nameOf(filter)}`;
          return (
            <li key={formatFilter(filter)} className="flex min-w-0 items-center gap-1">
              <ChevronRight className="size-3.5 text-muted-foreground" aria-hidden />
              <span
                data-testid="slice-chip"
                className="inline-flex h-7 max-w-64 items-center gap-1 rounded-full border border-foreground/30 bg-muted ps-2.5 pe-1 text-xs"
              >
                <span className="truncate" title={label}>
                  {label}
                </span>
                <button
                  type="button"
                  onClick={() => onRemove(i)}
                  aria-label={t("Remove {filter}", { filter: label })}
                  className="inline-flex size-5 items-center justify-center rounded-full text-muted-foreground hover:bg-background hover:text-foreground"
                >
                  <X className="size-3" aria-hidden />
                </button>
              </span>
            </li>
          );
        })}
      </ol>
    </nav>
  );
}

/** Which axis the slice is grouped by: one chip per axis the slice's files sit on. */
function AxisPicker({
  axes,
  value,
  where,
  onPick,
}: {
  axes: readonly MapAxis[];
  value: string | undefined;
  where: readonly AxisFilter[];
  onPick: (name: string) => void;
}) {
  const filtered = new Set(where.map((f) => f.axis));
  return (
    <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label={t("Group by")}>
      <span className="me-1 text-xs text-muted-foreground">{t("Group by")}</span>
      {axes.map((a) => {
        const on = a.name === value;
        return (
          <button
            key={a.name}
            type="button"
            aria-pressed={on}
            onClick={() => onPick(a.name)}
            data-testid="axis-chip"
            data-axis={a.name}
            title={t("{count, plural, one {# value} other {# values}}", { count: a.values })}
            className={cn(
              "inline-flex h-7 items-center gap-1.5 rounded-full border px-3 text-xs transition-colors",
              on ? "border-primary bg-primary text-primary-foreground" : "hover:bg-muted",
              !on && (a.values <= 1 || filtered.has(a.name)) && "text-muted-foreground",
            )}
          >
            {axisLabel(a)}
            <span
              className={cn(
                "tabular-nums",
                on ? "text-primary-foreground/80" : "text-muted-foreground",
              )}
            >
              {a.values}
            </span>
          </button>
        );
      })}
    </div>
  );
}

/** The slice's tiles with anything over a limit or stale, most pressing first. */
function NeedsALook({
  tiles,
  axis,
  onOpen,
}: {
  tiles: readonly MapTile[];
  axis?: MapAxis;
  onOpen: (tile: MapTile) => void;
}) {
  return (
    <section aria-label={t("Needs a look")} className="flex flex-col gap-1.5">
      <h3 className="text-xs font-medium text-muted-foreground">{t("Needs a look")}</h3>
      <ul className="flex flex-wrap gap-1.5" data-testid="needs-a-look">
        {tiles.map((tile) => (
          <li key={tile.value || tile.ref.id}>
            <button
              type="button"
              onClick={() => onOpen(tile)}
              className="flex flex-col items-start gap-0.5 rounded-md border px-2 py-1 text-left text-xs hover:bg-muted"
            >
              <span className="font-medium" translate="no">
                {sliceValueLabel(tile, axis)}
              </span>
              <TileCounts tile={tile} />
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}
