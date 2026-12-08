// The project map docked beside a Focus page, on a source that answers slices
// (Apache-2.0). It keeps the slice the reader left the Map view at, and
// outlines the tile the page's node sits in: the value its file, collection or
// point takes on the axis the slice groups by.

import { useEffect, useMemo, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextDataSource } from "../source";
import type { AxisFilter, MapSlice, MapTile, NavItem, RelationSubject } from "../types";
import { PaneError, PaneSkeleton } from "../atoms";
import { axisLabel, sliceValueLabel } from "./labels";
import { pointAxes } from "./model";
import { ProjectMap } from "./ProjectMap";
import { FILE_AXIS, OPENING_AXIS, type SliceState, defaultAxis, withFilter } from "./slice";
import { useMapSlice } from "./useNav";

export interface DockedSliceProps {
  source: ContextDataSource;
  /** The slice the Map view stood at; the coarsest axis that splits the project when absent. */
  slice?: SliceState;
  /** The node the page is about, and its answer once it arrives. */
  node?: RelationSubject;
  subject?: NavItem;
  /** Open a file's page from its tile. */
  onOpen: (ref: RelationSubject) => void;
  /** Go to the Map view at a slice, from a tile of a value. */
  onSlice?: (slice: SliceState) => void;
}

/**
 * The filters that pick out where a node sits: its file, its collection, or
 * the product and channel of its point. A point at the project default sits
 * on neither, which the empty value says.
 */
export function placeFilters(
  node: RelationSubject | undefined,
  subject: NavItem | undefined,
): AxisFilter[] | undefined {
  const kind = subject?.ref.kind ?? node?.kind;
  const id = subject?.ref.id ?? node?.id;
  switch (kind) {
    case "document":
      return id ? [{ axis: FILE_AXIS, value: id }] : undefined;
    case "block":
      if (subject?.document) return [{ axis: FILE_AXIS, value: subject.document }];
      return subject?.collection ? [{ axis: "collection", value: subject.collection }] : undefined;
    case "collection":
      return id ? [{ axis: "collection", value: id }] : undefined;
    case "point": {
      const axes = pointAxes(id);
      const product = axes.find((a) => a.axis === "product")?.value ?? "";
      const channel = axes.find((a) => a.axis === "channel")?.value ?? "";
      return [
        { axis: "product", value: product },
        { axis: "channel", value: channel },
      ];
    }
    default:
      return undefined;
  }
}

/** The value a set of place filters names directly on an axis, when it does. */
function directValue(group: string, place: readonly AxisFilter[]): string | undefined {
  return place.find((f) => f.axis === group)?.value;
}

export function DockedSlice({ source, slice, node, subject, onOpen, onSlice }: DockedSliceProps) {
  const where = useMemo(() => slice?.where ?? [], [slice?.where]);
  const [picked, setPicked] = useState<string | undefined>(slice?.groupBy);
  useEffect(() => setPicked(slice?.groupBy), [slice?.groupBy]);

  const request = useMemo<MapSlice>(
    () => ({ groupBy: picked ?? OPENING_AXIS, where }),
    [picked, where],
  );
  const answer = useMapSlice(source, request);
  const data = answer.data ?? undefined;

  // A slice with no axis named opens on the coarsest one that splits it, as
  // the Map view does.
  useEffect(() => {
    if (picked === undefined && data?.axes) setPicked(defaultAxis(data.axes, where));
  }, [picked, data, where]);

  const group = picked;
  const place = placeFilters(node, subject);
  const direct = group && place ? directValue(group, place) : undefined;
  // Where the node sits on an axis it does not name directly is the one tile
  // its own files fall in.
  const lookup = useMapSlice(
    source,
    group && place && direct === undefined ? { groupBy: group, where: place } : undefined,
  );
  const tiles = lookup.data?.tiles ?? [];
  const current = direct ?? (tiles.length === 1 ? (tiles[0].value ?? tiles[0].ref.id) : undefined);

  if (!source.mapSlice) return null;

  const tap = (tile: MapTile) => {
    if (tile.ref.kind === "document") {
      onOpen({ kind: "document", id: tile.ref.id });
      return;
    }
    if (!data?.group_by || !onSlice) return;
    onSlice({
      groupBy: undefined,
      where: withFilter(where, { axis: data.group_by, value: tile.value ?? "" }),
    });
  };

  return (
    <aside className="flex flex-col gap-2" aria-label={t("Project map")} data-testid="docked-slice">
      {answer.error ? (
        <PaneError error={answer.error} />
      ) : !data || group === undefined || data.group_by !== group ? (
        <PaneSkeleton rows={4} />
      ) : (
        <>
          <p className="text-[11px] text-muted-foreground">
            {t("By {axis}", { axis: axisLabel(data.axis ?? group) })}
            {where.length > 0 &&
              ` · ${where
                .map(
                  (f) =>
                    `${axisLabel(data.axes?.find((a) => a.name === f.axis) ?? f.axis)}: ${
                      f.value || t("Not set")
                    }`,
                )
                .join(" › ")}`}
          </p>
          <ProjectMap
            summary={data}
            current={current}
            compact
            labelOf={(tile) => sliceValueLabel(tile, data.axis)}
            canOpen={(tile) => tile.ref.kind === "document" || !!onSlice}
            onOpen={tap}
          />
        </>
      )}
    </aside>
  );
}
