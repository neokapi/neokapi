// "Why this?": short rows that say what governs a block, each opening the
// thing it names. The rows come from how governance resolved at the block
// (GET /:ws/:id/context/explain) and, when the block is known by its content
// key, from its shelves: the voice profile in force, the terms in it, the
// length limit, what is kept as is, and the last decision on it. A row the
// server cannot answer is left out; an aspect it reports as unavailable says
// so in one row.
import type {
  ExplainAnswer,
  ExplainAspect,
  NavItem,
  NeighboursAnswer,
  RelationSubject,
} from "@neokapi/bowrain-client";
import { shelfOf } from "@neokapi/context-explorer/explore/model.ts";
import Ionicons from "@expo/vector-icons/Ionicons";
import type { TFunction } from "i18next";
import type { ComponentProps } from "react";
import { Pressable, Text, View } from "react-native";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

import { languageLabel } from "../../lib/feed";
import { pointName } from "../../lib/explore";

type IconName = ComponentProps<typeof Ionicons>["name"];

/** One row of the sheet: what it is, what it says, and what it opens. */
export interface WhyRow {
  key: string;
  icon: IconName;
  label: string;
  value: string;
  detail?: string;
  open?: RelationSubject;
}

/** The layer that won an aspect's resolution, if one did. */
function winner(aspect: ExplainAspect | undefined) {
  return aspect?.layers?.find((l) => l.state === "governs");
}

function aspectOf(ans: ExplainAnswer | undefined, name: ExplainAspect["aspect"]) {
  return ans?.aspects.find((a) => a.aspect === name);
}

/** The place a winning layer names, as a row's detail and target. */
function placeOf(aspect: ExplainAspect | undefined, t: TFunction) {
  const layer = winner(aspect);
  if (!layer) return {};
  return {
    detail: pointName(layer.point, t("explore.projectDefault")),
    open: { kind: "point" as const, id: layer.point },
  };
}

/** The most recent decision on a shelf of decisions. */
function lastDecision(items: readonly NavItem[]): NavItem | undefined {
  return [...items].sort((a, b) => (b.at ?? "").localeCompare(a.at ?? ""))[0];
}

/** A decision's status in the reader's words; a status a newer server adds reads as it is. */
export function statusLabel(status: string, t: TFunction): string {
  return t(`decision.status.${status}`, { defaultValue: status });
}

/** The rows for a block or a file, in the order the sheet draws them. */
export function whyRows(
  explain: ExplainAnswer | undefined,
  node: NeighboursAnswer | undefined,
  t: TFunction,
  uiLanguage: string,
): WhyRow[] {
  const rows: WhyRow[] = [];
  const unavailable = t("why.unavailable");

  const voice = aspectOf(explain, "voice");
  if (voice?.status === "resolved" && voice.binding) {
    rows.push({
      key: "voice",
      icon: "chatbubble-ellipses-outline",
      label: t("why.voice"),
      value: voice.binding,
      detail: placeOf(voice, t).detail,
      open: { kind: "voice", id: voice.binding },
    });
  } else if (voice?.status === "unavailable") {
    rows.push({
      key: "voice",
      icon: "chatbubble-ellipses-outline",
      label: t("why.voice"),
      value: unavailable,
    });
  }

  const terms = node ? shelfOf(node.shelves, "uses_term") : undefined;
  if (terms && terms.items.length > 0) {
    for (const item of terms.items.slice(0, 3)) {
      rows.push({
        key: `term:${item.ref.id}`,
        icon: "pricetag-outline",
        label: t("why.term"),
        value: item.ref.label || item.ref.id,
        open: item.ref,
      });
    }
  } else {
    const store = aspectOf(explain, "terms");
    if (store?.status === "resolved" && store.binding) {
      const place = placeOf(store, t);
      rows.push({
        key: "terms",
        icon: "pricetag-outline",
        label: t("why.terms"),
        value: store.binding,
        detail: place.detail,
        open: place.open,
      });
    }
  }

  const limits = aspectOf(explain, "constraints");
  const max = limits?.status === "resolved" ? limits.constraint?.max_chars : undefined;
  if (max !== undefined) {
    const place = placeOf(limits, t);
    rows.push({
      key: "length",
      icon: "resize-outline",
      label: t("why.length"),
      value: t("why.upTo", { count: max }),
      detail: place.detail,
      open: place.open,
    });
  }

  const kept = aspectOf(explain, "span_rules");
  if (kept?.status === "resolved" && kept.binding) {
    const place = placeOf(kept, t);
    rows.push({
      key: "kept",
      icon: "lock-closed-outline",
      label: t("why.kept"),
      value: kept.binding,
      detail: place.detail,
      open: place.open,
    });
  }

  const decided = node ? shelfOf(node.shelves, "blessed_by") : undefined;
  const last = decided ? lastDecision(decided.items) : undefined;
  if (last) {
    rows.push({
      key: "last",
      icon: "checkmark-done-outline",
      label: t("why.lastTime"),
      value: [
        last.status && statusLabel(last.status, t),
        last.locale && languageLabel(last.locale, uiLanguage),
      ]
        .filter(Boolean)
        .join(" · "),
      detail: last.at ? new Date(last.at).toLocaleDateString(uiLanguage) : undefined,
      open: last.ref,
    });
  }
  return rows;
}

/** The rows, each a button when it opens something. */
export function WhyRowList({
  rows,
  onOpen,
}: {
  rows: WhyRow[];
  onOpen: (ref: RelationSubject) => void;
}) {
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const { t } = useTranslation();
  if (rows.length === 0) {
    return <Text className="text-muted-foreground px-5 text-base">{t("why.nothing")}</Text>;
  }
  return (
    <View className="bg-card mx-4 overflow-hidden rounded-2xl" testID="why-rows">
      {rows.map((r, i) => (
        <Pressable
          key={r.key}
          testID={`why-row-${r.key}`}
          accessibilityRole={r.open ? "button" : "text"}
          disabled={!r.open}
          onPress={() => r.open && onOpen(r.open)}
          className={`min-h-14 flex-row items-center gap-3 px-4 py-3 active:opacity-70 ${
            i > 0 ? "border-border border-t" : ""
          }`}
        >
          <Ionicons name={r.icon} size={20} color={muted} />
          <View className="min-w-0 flex-1">
            <Text className="text-muted-foreground text-xs uppercase">{r.label}</Text>
            <Text className="text-foreground text-base" numberOfLines={2}>
              {r.value}
            </Text>
          </View>
          {r.detail ? (
            <Text className="text-muted-foreground max-w-[40%] text-sm" numberOfLines={1}>
              {r.detail}
            </Text>
          ) : null}
          {r.open ? <Ionicons name="chevron-forward" size={16} color={muted} /> : null}
        </Pressable>
      ))}
    </View>
  );
}
