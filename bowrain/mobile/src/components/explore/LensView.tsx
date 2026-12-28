// The lenses of Explore other than Places: the project laid out by terms,
// voice profiles or people as a map of tiles, and by time as a strip of days
// or weeks. The server sizes each tile and counts what shades it
// (GET /:ws/:id/context/lens); a measure it could not answer reads as not
// answered, never as zero. A term, a voice profile or a person opens its
// page; a day or a week opens the feed of that period.
import type { LensSummary, LensTile, ProjectScope } from "@neokapi/bowrain-client";
import { tileTint } from "@neokapi/context-explorer/explore/model.ts";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useMemo, useRef, useState, type ComponentRef } from "react";
import { Pressable, ScrollView, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import {
  actorKindLabel,
  lensEmptyLabel,
  lensSizeLabel,
  lensToneLabel,
  measureLabel,
  opKindCount,
  opKindName,
  opKindUnansweredLabel,
  sizedByLabel,
  termGroupLabel,
  unansweredLabel,
} from "../../lib/labels";
import { useCSSVariable } from "uniwind";

import {
  isToolActor,
  LENS_MEASURES,
  lensGroups,
  lensTone,
  measureOf,
  PERIOD_KINDS,
  unanswered,
  useLens,
  type LensName,
  type LensTone,
} from "../../lib/lens";
import { inset, mixHex, squarify } from "../../lib/treemap";
import type { SliceFilter } from "../../lib/slice";
import { QueryState } from "../List";
import { useToneColors, type ToneColors } from "./ExploreMap";
import { Chip, KindIcon } from "./parts";
import { useOpenNode } from "./useOpenNode";
import { useReadState } from "../../lib/readState";

const MIN_SHARE = 0.04;
const TINTS = [0, 0.12, 0.25, 0.4, 0.55];

/** The outline a lens tile's tone draws. */
function toneBorder(tone: LensTone, c: ToneColors): { color?: string; dashed?: boolean } {
  switch (tone) {
    case "alert":
      return { color: c.over };
    case "attention":
      return { color: c.stale };
    case "unanswered":
      return { color: c.ink, dashed: true };
    default:
      return {};
  }
}

/** A tile's name as the server gives it. */
function tileLabel(tile: LensTile): string {
  return tile.ref.label || tile.ref.id;
}

function useNum() {
  return useMemo(() => new Intl.NumberFormat(activeLocale()), [activeLocale()]);
}

/** What a tile's size counts, worded with its count. */
function sizeLabel(answer: LensSummary, n: number) {
  return lensSizeLabel(answer.size, n);
}

/** A tile's measures, one phrase each; an unanswered one says so. */
function measureLines(tile: LensTile, lens: LensName): string[] {
  return LENS_MEASURES[lens].map((m) => {
    const n = measureOf(tile, m);
    return n !== undefined ? measureLabel(m, n) : unansweredLabel(m);
  });
}

/** The lens's tiles as a map, sized by the server's count. */
function LensMap({
  answer,
  lens,
  width,
  onOpen,
}: {
  answer: LensSummary;
  lens: LensName;
  width: number;
  onOpen: (tile: LensTile) => void;
}) {
  const c = useToneColors();
  const num = useNum();
  const tiles = answer.tiles;
  const height = Math.round(width * 0.7);
  const largest = tiles.reduce((m, tile) => Math.max(m, tile.size), 0);
  const total = tiles.reduce((s, tile) => s + tile.size, 0);
  const placed = useMemo(
    () =>
      squarify(tiles, (tile) => Math.max(tile.size, total * MIN_SHARE, 1), {
        x: 0,
        y: 0,
        w: width,
        h: height,
      }),
    [tiles, total, width, height],
  );
  return (
    <View testID="explore-lens-map" style={{ width, height }}>
      {placed.map((p) => {
        const tile = p.item;
        const tone = lensTone(tile, lens);
        const border = toneBorder(tone, c);
        const rect = inset(p, 2);
        const name = tileLabel(tile);
        const full = rect.w >= 72 && rect.h >= 44;
        const nameOnly = !full && rect.w >= 40 && rect.h >= 20;
        const fill =
          tone === "empty"
            ? c.muted
            : mixHex(c.paper, c.accent, TINTS[tileTint(tile.size, largest)]);
        return (
          <Pressable
            key={`${tile.ref.kind}:${tile.ref.id}`}
            testID={`explore-lens-tile-${tile.ref.id}`}
            accessibilityRole="button"
            accessibilityLabel={[
              name,
              sizeLabel(answer, tile.size),
              ...measureLines(tile, lens),
            ].join(", ")}
            onPress={() => onOpen(tile)}
            style={{
              position: "absolute",
              left: rect.x,
              top: rect.y,
              width: rect.w,
              height: rect.h,
              backgroundColor: fill,
              borderColor: border.color,
              borderWidth: border.color ? 2.5 : 0,
              borderStyle: border.dashed ? "dashed" : "solid",
              borderRadius: 6,
              padding: full || nameOnly ? 6 : 0,
              overflow: "hidden",
            }}
          >
            {full || nameOnly ? (
              <View className="flex-row items-center gap-1">
                {isToolActor(tile) ? (
                  <Ionicons name="construct-outline" size={13} color={c.ink} />
                ) : null}
                <Text
                  numberOfLines={2}
                  style={{ color: c.ink }}
                  className="shrink text-sm font-semibold"
                >
                  {name}
                </Text>
              </View>
            ) : null}
            {full ? (
              <Text numberOfLines={1} style={{ color: c.ink }} className="text-xs opacity-75">
                {num.format(tile.size)}
              </Text>
            ) : null}
          </Pressable>
        );
      })}
    </View>
  );
}

/** The tones a lens map's key explains, in the order it lists them. */
const LEGEND_TONES = ["alert", "attention", "unanswered"] as const;
type LegendTone = (typeof LEGEND_TONES)[number];

/** The key under a lens map: what each outline means. */
function LensLegend({ lens }: { lens: LensName }) {
  const c = useToneColors();
  const looks: Record<LegendTone, { color: string; dashed?: boolean }> = {
    alert: { color: c.over },
    attention: { color: c.stale },
    unanswered: { color: c.ink, dashed: true },
  };
  const rows = LEGEND_TONES.flatMap((key) => {
    const label = lensToneLabel(lens, key);
    return label ? [{ key, label, ...looks[key] }] : [];
  });
  return (
    <View className="flex-row flex-wrap gap-x-4 gap-y-1 px-5">
      {rows.map(({ label, ...r }) => (
        <View key={r.key} className="flex-row items-center gap-1.5">
          <View
            style={{
              width: 14,
              height: 14,
              borderRadius: 3,
              borderWidth: 2,
              borderColor: r.color,
              borderStyle: r.dashed ? "dashed" : "solid",
              backgroundColor: c.paper,
            }}
          />
          <Text className="text-muted-foreground text-sm">{label}</Text>
        </View>
      ))}
    </View>
  );
}

/** One tile as a row: its name, its size and each measure. */
function LensRow({
  answer,
  lens,
  tile,
  first,
  onOpen,
}: {
  answer: LensSummary;
  lens: LensName;
  tile: LensTile;
  first: boolean;
  onOpen: () => void;
}) {
  const muted = useCSSVariable("--color-muted-foreground");
  const machine = isToolActor(tile);
  const lines = measureLines(tile, lens);
  return (
    <Pressable
      testID={`explore-lens-row-${tile.ref.id}`}
      accessibilityRole="button"
      onPress={onOpen}
      className={`min-h-11 gap-1 px-4 py-3 active:opacity-70 ${first ? "" : "border-border border-t"}`}
    >
      <View className="flex-row items-center gap-2">
        {machine ? (
          <Ionicons name="construct-outline" size={16} color={String(muted)} />
        ) : (
          <KindIcon kind={tile.ref.kind === "period" ? "decision" : tile.ref.kind} />
        )}
        <Text className="text-foreground flex-1 text-base" numberOfLines={1}>
          {tileLabel(tile)}
        </Text>
        <Text className="text-muted-foreground text-sm tabular-nums">
          {sizeLabel(answer, tile.size)}
        </Text>
      </View>
      <Text className="text-muted-foreground text-sm" numberOfLines={2}>
        {[
          machine ? actorKindLabel(tile.group ?? "") : null,
          tile.points !== undefined
            ? t("{count, plural, one {Governs {count} place} other {Governs {count} places}}", {
                count: tile.points,
              })
            : null,
          ...lines,
        ]
          .filter(Boolean)
          .join(" · ")}
      </Text>
    </Pressable>
  );
}

/** The heading of a group of rows: a term status or an actor kind. */
function groupTitle(lens: LensName, value: string) {
  return lens === "people" ? actorKindLabel(value) : termGroupLabel(value);
}

/** The terms, voices or people lens: a map, its key, then the tiles grouped as rows. */
function TileLens({
  answer,
  lens,
  width,
  onOpen,
}: {
  answer: LensSummary;
  lens: LensName;
  width: number;
  onOpen: (tile: LensTile) => void;
}) {
  if (answer.tiles.length === 0) {
    return (
      <Text testID="explore-lens-empty" className="text-muted-foreground px-5 text-base">
        {lensEmptyLabel(lens)}
      </Text>
    );
  }
  return (
    <View className="gap-3">
      <Text className="text-muted-foreground px-5 text-sm">
        {answer.total > answer.tiles.length
          ? t(
              "{count, plural, one {The first {shown} of {count}} other {The first {shown} of {count}}}",
              { shown: answer.tiles.length, count: answer.total },
            )
          : sizedByLabel(answer.size)}
      </Text>
      <View className="px-4">
        <LensMap answer={answer} lens={lens} width={width} onOpen={onOpen} />
      </View>
      <LensLegend lens={lens} />
      {lensGroups(answer).map((g) => (
        <View key={g.value || "rest"} className="gap-2">
          {g.value !== "" ? (
            <Text
              accessibilityRole="header"
              className="text-foreground px-5 pt-2 text-lg font-semibold"
            >
              {groupTitle(lens, g.value)}
            </Text>
          ) : null}
          <View className="bg-card mx-4 overflow-hidden rounded-2xl">
            {g.tiles.map((tile, i) => (
              <LensRow
                key={`${tile.ref.kind}:${tile.ref.id}`}
                answer={answer}
                lens={lens}
                tile={tile}
                first={i === 0}
                onOpen={() => onOpen(tile)}
              />
            ))}
          </View>
        </View>
      ))}
    </View>
  );
}

/** The colour of each kind of operation in the strip. */
function useKindColors(): Record<string, string> {
  const v = useCSSVariable([
    "--color-prism-4",
    "--color-prism-5",
    "--color-prism-2",
    "--color-prism-1",
    "--color-prism-3",
  ]);
  const fb = ["#398ad6", "#8e6ac7", "#dbb155", "#d26b75", "#5dad70"];
  return Object.fromEntries(
    PERIOD_KINDS.map((k, i) => [k, typeof v[i] === "string" ? (v[i] as string) : fb[i]]),
  );
}

const STRIP_HEIGHT = 120;

/** A kind of operation in the strip's key; one the server could not count says so. */
function KindName({ kind, unanswered }: { kind: string; unanswered: boolean }) {
  return (
    <Text className="text-muted-foreground text-sm">
      {unanswered ? opKindUnansweredLabel(kind) : opKindName(kind)}
    </Text>
  );
}

/** The time lens: one column per day or week, stacked by kind of operation. */
function TimeLens({
  answer,
  period,
  onPeriod,
  onOpen,
}: {
  answer: LensSummary;
  period: "day" | "week";
  onPeriod: (p: "day" | "week") => void;
  onOpen: (tile: LensTile) => void;
}) {
  const colors = useKindColors();
  const muted = useCSSVariable("--color-muted");
  // The newest period is at the end of the strip, so it opens scrolled there.
  const strip = useRef<ComponentRef<typeof ScrollView>>(null);
  const largest = answer.tiles.reduce((m, tile) => Math.max(m, tile.size), 0);
  const fmt = useMemo(
    () =>
      new Intl.DateTimeFormat(activeLocale(), { day: "numeric", month: "short", timeZone: "UTC" }),
    [activeLocale()],
  );
  const dateOf = (tile: LensTile) => {
    const d = new Date(tile.from ?? `${tile.ref.id}T00:00:00Z`);
    return Number.isNaN(d.getTime()) ? (tile.ref.label ?? tile.ref.id) : fmt.format(d);
  };
  return (
    <View className="gap-3" testID="explore-time">
      <ScrollView
        horizontal
        showsHorizontalScrollIndicator={false}
        contentContainerClassName="gap-2 px-4"
      >
        {(["day", "week"] as const).map((p) => (
          <Chip
            key={p}
            testID={`explore-period-${p}`}
            label={p === "day" ? t("Days") : t("Weeks")}
            selected={period === p}
            onPress={() => onPeriod(p)}
          />
        ))}
      </ScrollView>
      <ScrollView
        horizontal
        showsHorizontalScrollIndicator={false}
        contentContainerClassName="items-end gap-1.5 px-4"
        testID="explore-time-strip"
        ref={strip}
        onContentSizeChange={() => strip.current?.scrollToEnd({ animated: false })}
      >
        {answer.tiles.map((tile) => {
          const h = largest > 0 ? Math.max((tile.size / largest) * STRIP_HEIGHT, 0) : 0;
          const kinds = PERIOD_KINDS.filter((k) => (tile.kinds?.[k] ?? 0) > 0);
          const label = dateOf(tile);
          return (
            <Pressable
              key={tile.ref.id}
              testID={`explore-period-tile-${tile.ref.id}`}
              accessibilityRole="button"
              accessibilityLabel={[
                label,
                t("{count, plural, one {{count} change} other {{count} changes}}", {
                  count: tile.size,
                }),
                ...kinds.map((k) => opKindCount(k, tile.kinds?.[k] ?? 0)),
              ].join(", ")}
              onPress={() => onOpen(tile)}
              className="items-center gap-1 active:opacity-70"
              style={{ width: period === "week" ? 44 : 34 }}
            >
              <Text className="text-muted-foreground text-xs tabular-nums">
                {tile.size > 0 ? tile.size : ""}
              </Text>
              <View style={{ height: STRIP_HEIGHT, width: "100%", justifyContent: "flex-end" }}>
                {tile.size === 0 ? (
                  <View style={{ height: 3, borderRadius: 2, backgroundColor: String(muted) }} />
                ) : (
                  <View style={{ height: Math.max(h, 4), borderRadius: 4, overflow: "hidden" }}>
                    {kinds.map((k) => (
                      <View
                        key={k}
                        style={{ flex: tile.kinds?.[k] ?? 0, backgroundColor: colors[k] }}
                      />
                    ))}
                  </View>
                )}
              </View>
              <Text
                className="text-muted-foreground text-center text-xs"
                style={{ height: 32 }}
                numberOfLines={2}
              >
                {label}
              </Text>
            </Pressable>
          );
        })}
      </ScrollView>
      <View className="flex-row flex-wrap gap-x-4 gap-y-1 px-5">
        {PERIOD_KINDS.map((k) => (
          <View key={k} className="flex-row items-center gap-1.5" testID={`explore-opkind-${k}`}>
            <View style={{ width: 12, height: 12, borderRadius: 3, backgroundColor: colors[k] }} />
            <KindName kind={k} unanswered={unanswered(answer, k)} />
          </View>
        ))}
      </View>
    </View>
  );
}

/** One lens of the project within the slice's filters. */
export function LensView({
  scope,
  lens,
  filters,
  width,
  onOpenPeriod,
}: {
  scope: ProjectScope;
  lens: LensName;
  filters: readonly SliceFilter[];
  width: number;
  onOpenPeriod: (tile: LensTile) => void;
}) {
  const [period, setPeriod] = useState<"day" | "week">("day");
  const query = useLens(scope, lens, filters, period);
  const read = useReadState(query);
  const { open: openPage } = useOpenNode(scope.workspace, scope.project);
  const answer = query.data;
  // Offline, a period that is not on the phone cannot take the place of this one.
  if (!answer || read === "away") return <QueryState query={query} shape="map" />;
  const settling = query.isPlaceholderData;
  const open = (tile: LensTile) => {
    if (tile.ref.kind === "period") {
      onOpenPeriod(tile);
      return;
    }
    openPage({ kind: tile.ref.kind, id: tile.ref.id, label: tile.ref.label });
  };
  return (
    <View
      testID={`explore-lens-${lens}-view`}
      style={{ opacity: settling ? 0.5 : 1 }}
      pointerEvents={settling ? "none" : "auto"}
    >
      {lens === "time" ? (
        <TimeLens answer={answer} period={period} onPeriod={setPeriod} onOpen={open} />
      ) : (
        <TileLens answer={answer} lens={lens} width={width} onOpen={open} />
      )}
    </View>
  );
}
