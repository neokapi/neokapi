// A geo slice (Apache-2.0): the places of the axis on a map, with every place
// of the slice listed beside it in its containment tree. The map draws a
// country or a subdivision by its shape and a smaller place with a centroid
// as a dot, using the built-in shapes and projection of @neokapi/context-atlas.
// A place it cannot draw (a territory, the world, a place with no centroid)
// is in the list, under the places that contain it.

import { useEffect, useMemo, useState } from "react";
import { geoPath } from "d3-geo";
import { cn } from "@neokapi/ui-primitives";
import { useContainerWidth } from "@neokapi/concept-ui";
import { t } from "@neokapi/i18n-react/runtime";
import { MapPin } from "lucide-react";
import {
  type PlaceFeature,
  type ShapeSet,
  countryOfSubdivision,
  loadCountries,
  loadSubdivisions,
} from "@neokapi/context-atlas/geo/index.ts";
import { SPHERE, around, fittedProjection, mainland } from "@neokapi/context-atlas/geo/shape.ts";
import type { MapTile } from "../types";
import { sliceValueLabel } from "./labels";
import { tileTint, tileTone } from "./model";
import { placeTree } from "./slice";
import { TileCounts, type SliceViewProps } from "./SliceViews";
import { tileClass } from "./ProjectMap";

type Target = Parameters<typeof fittedProjection>[0];
type Geometry = PlaceFeature["geometry"];

interface Shapes {
  world?: ShapeSet;
  subs: Map<string, ShapeSet | null>;
  failed: boolean;
}

/** The world and the subdivision files of the countries the slice's subdivisions sit in. */
function useShapes(countries: readonly string[]): Shapes {
  const key = [...new Set(countries)].filter(Boolean).sort().join(",");
  const [state, setState] = useState<Shapes>({ subs: new Map(), failed: false });
  useEffect(() => {
    let live = true;
    const ccs = key ? key.split(",") : [];
    Promise.all([
      loadCountries(),
      Promise.all(ccs.map((cc) => loadSubdivisions(cc).then((s) => [cc, s] as const))),
    ])
      .then(([world, subs]) => {
        if (live) setState({ world, subs: new Map(subs), failed: false });
      })
      .catch(() => {
        if (live) setState((prev) => ({ ...prev, failed: true }));
      });
    return () => {
      live = false;
    };
  }, [key]);
  return state;
}

/** The SVG fill and outline of a drawn place, by how it stands. */
function placeFill(tile: MapTile, largest: number): string {
  switch (tileTone(tile)) {
    case "over_limit":
      return "fill-destructive/20 stroke-destructive";
    case "stale":
      return "fill-warning/40 stroke-warning";
    case "empty":
      return "fill-muted stroke-border";
    default:
      return {
        1: "fill-sky-500/20 stroke-sky-600",
        2: "fill-sky-500/35 stroke-sky-600",
        3: "fill-sky-500/50 stroke-sky-700",
        4: "fill-sky-500/65 stroke-sky-700",
      }[tileTint(tile.blocks, largest)];
  }
}

interface Drawn {
  tile: MapTile;
  /** A shape, or a centroid drawn as a dot. */
  shape?: Geometry;
  centroid?: [number, number];
}

export function GeoView({ tiles, axis, onOpen }: SliceViewProps) {
  const subdivisionCountries = useMemo(
    () =>
      tiles
        .filter((tile) => tile.place?.type === "subdivision" && tile.value)
        .map((tile) => countryOfSubdivision(tile.value!)),
    [tiles],
  );
  const shapes = useShapes(subdivisionCountries);
  const largest = useMemo(() => tiles.reduce((m, tile) => Math.max(m, tile.blocks), 0), [tiles]);

  // Each place the map can show: a built-in shape for a country or a
  // subdivision, a dot for any other place that states a centroid.
  const drawn = useMemo<Drawn[]>(() => {
    if (!shapes.world) return [];
    const out: Drawn[] = [];
    for (const tile of tiles) {
      const id = tile.value;
      if (!id || tile.blocks === 0) continue;
      const type = tile.place?.type;
      const shape =
        type === "country"
          ? shapes.world.get(id)?.geometry
          : type === "subdivision"
            ? shapes.subs.get(countryOfSubdivision(id))?.get(id)?.geometry
            : undefined;
      const c = tile.place?.centroid;
      if (shape) out.push({ tile, shape });
      else if (c && c.length >= 2) out.push({ tile, centroid: [c[0]!, c[1]!] });
    }
    return out;
  }, [tiles, shapes]);
  const drawnIds = useMemo(() => new Set(drawn.map((d) => d.tile.value)), [drawn]);

  const [boxRef, measured] = useContainerWidth<HTMLDivElement>();
  const width = measured || 600;
  const height = Math.round(Math.min(380, Math.max(220, width * 0.55)));

  const target = useMemo<Target>(() => {
    const features = drawn.map((d) => ({
      type: "Feature" as const,
      properties: {},
      geometry: d.shape ? mainland(d.shape) : around(d.centroid!, 1.5),
    }));
    return features.length > 0 ? { type: "FeatureCollection", features } : SPHERE;
  }, [drawn]);
  const projection = useMemo(
    () => fittedProjection(target, width, height),
    [target, width, height],
  );
  const path = useMemo(() => geoPath(projection), [projection]);

  // Shapes before dots, and larger places first, so a city's dot sits on its country.
  const ordered = useMemo(
    () => [...drawn].sort((a, b) => Number(!!a.centroid) - Number(!!b.centroid)),
    [drawn],
  );
  const tree = useMemo(() => placeTree(tiles), [tiles]);

  return (
    <div className="flex flex-col gap-3 lg:flex-row lg:items-start" data-testid="slice-geo">
      {drawn.length > 0 && (
        <div ref={boxRef} className="w-full min-w-0 lg:flex-[3]">
          <svg
            width="100%"
            height={height}
            viewBox={`0 0 ${width} ${height}`}
            role="group"
            aria-label={t("Map of the places")}
            className="rounded-lg border bg-muted/20"
          >
            <g aria-hidden>
              {shapes.world?.features.map((f, k) =>
                f.id !== undefined && drawnIds.has(String(f.id)) ? null : (
                  <path
                    key={f.id === undefined ? `land-${k}` : String(f.id)}
                    d={path(f) ?? ""}
                    className="fill-muted stroke-border"
                    strokeWidth={0.5}
                  />
                ),
              )}
            </g>
            {ordered.map(({ tile, shape, centroid }) => {
              const label = sliceValueLabel(tile, axis);
              const common = {
                role: "button",
                tabIndex: 0,
                "aria-label": label,
                "data-testid": "geo-place",
                "data-value": tile.value,
                "data-tone": tileTone(tile),
                className: cn(
                  "cursor-pointer outline-none transition-opacity hover:opacity-80 focus-visible:stroke-foreground",
                  placeFill(tile, largest),
                ),
                onClick: () => onOpen(tile),
                onKeyDown: (e: React.KeyboardEvent) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    onOpen(tile);
                  }
                },
              };
              if (shape) {
                return (
                  <path key={tile.value} {...common} d={path(shape) ?? ""} strokeWidth={1.2}>
                    <title>{`${label} · ${tile.blocks}`}</title>
                  </path>
                );
              }
              const at = projection([centroid![1], centroid![0]]);
              if (!at) return null;
              return (
                <g key={tile.value}>
                  <circle {...common} cx={at[0]} cy={at[1]} r={7} strokeWidth={1.5}>
                    <title>{`${label} · ${tile.blocks}`}</title>
                  </circle>
                  <text
                    x={at[0] + 10}
                    y={at[1] + 4}
                    className="pointer-events-none fill-foreground text-[11px]"
                    aria-hidden
                  >
                    {label}
                  </text>
                </g>
              );
            })}
          </svg>
          {shapes.failed && (
            <p className="mt-1 text-xs text-muted-foreground">
              {t("The map shapes did not load.")}
            </p>
          )}
        </div>
      )}

      <ul
        className={cn("flex flex-col gap-1", drawn.length > 0 && "lg:flex-[2]")}
        aria-label={t("Places")}
      >
        {tree.map(({ tile, depth }) => {
          if (!tile.value) {
            return (
              <li
                key="unset"
                data-testid="map-tile"
                data-value=""
                data-tone="empty"
                className="flex flex-col gap-0.5 rounded-md border border-dashed bg-muted/40 px-2 py-1.5 text-sm"
                title={t("Files with no value on this axis")}
              >
                <span className="font-medium">{sliceValueLabel(tile, axis)}</span>
                <TileCounts tile={tile} />
              </li>
            );
          }
          const onMap = drawnIds.has(tile.value);
          return (
            <li key={tile.value} style={{ paddingInlineStart: `${depth * 1.25}rem` }}>
              <button
                type="button"
                onClick={() => onOpen(tile)}
                data-testid="map-tile"
                data-value={tile.value}
                data-tone={tileTone(tile)}
                title={`${sliceValueLabel(tile, axis)} · ${tile.blocks}`}
                className={cn(
                  "flex w-full flex-col gap-0.5 rounded-md px-2 py-1.5 text-left text-sm text-foreground transition-shadow hover:shadow-md focus-visible:outline-2 focus-visible:outline-ring",
                  tileClass(tile, largest),
                )}
              >
                <span className="flex items-center gap-1.5">
                  <span className="truncate font-medium" translate="no">
                    {sliceValueLabel(tile, axis)}
                  </span>
                  {onMap && (
                    <MapPin
                      className="size-3 shrink-0 text-muted-foreground"
                      aria-label={t("On the map")}
                    />
                  )}
                </span>
                <TileCounts tile={tile} />
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
