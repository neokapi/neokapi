// The pieces Explore's pages are made of: the trail of places above a node,
// a chip, a node's card in a shelf, and the shelf itself, which swipes across
// for more of one kind and pages from the server as it nears its end.
import type {
  NavItem,
  NodeKind,
  RelationSubject,
  Shelf as ShelfData,
  ShelfKind,
} from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import type { ComponentProps, ReactNode } from "react";
import { FlatList, Pressable, ScrollView, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { itemTitle, pointName } from "../../lib/explore";
import { kindLabel, shelfLabel } from "../../lib/labels";
import { useLargeText } from "../../lib/textScale";
import { usePaneWidth } from "../Pane";
import { MoreSpinner } from "../Spinner";

type IconName = ComponentProps<typeof Ionicons>["name"];

const KIND_ICON: Record<ShelfKind, IconName> = {
  block: "reorder-three-outline",
  concept: "pricetag-outline",
  point: "location-outline",
  collection: "folder-outline",
  document: "document-text-outline",
  voice: "chatbubble-ellipses-outline",
  decision: "checkmark-done-outline",
  person: "person-outline",
  version: "time-outline",
  rule: "list-outline",
  operation: "git-commit-outline",
};

export function KindIcon({ kind, size = 16 }: { kind: ShelfKind; size?: number }) {
  const muted = useCSSVariable("--color-muted-foreground");
  return <Ionicons name={KIND_ICON[kind] ?? "ellipse-outline"} size={size} color={String(muted)} />;
}

/** A small rounded choice: a lens, a mode, a step of the trail. */
export function Chip({
  label,
  selected = false,
  disabled = false,
  onPress,
  testID,
  icon,
}: {
  label: string;
  selected?: boolean;
  disabled?: boolean;
  onPress?: () => void;
  testID?: string;
  icon?: ReactNode;
}) {
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityState={{ selected, disabled }}
      disabled={disabled || !onPress}
      onPress={onPress}
      className={`min-h-11 flex-row items-center gap-1.5 rounded-full border px-3.5 active:opacity-70 ${
        selected ? "bg-primary border-primary" : "bg-card border-border"
      } ${disabled ? "opacity-40" : ""}`}
    >
      {icon}
      <Text
        numberOfLines={1}
        className={`text-sm font-medium ${selected ? "text-primary-foreground" : "text-foreground"}`}
      >
        {label}
      </Text>
    </Pressable>
  );
}

/** One step of the trail: the project's map, or a node to open. */
export interface TrailChip {
  key: string;
  label: string;
  kind?: NodeKind;
  onPress?: () => void;
}

/**
 * The trail of places above a node, coarsest first: the altitude of the page.
 * The last chip is the page itself and opens nothing.
 */
export function Trail({ steps }: { steps: TrailChip[] }) {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <ScrollView
      horizontal
      showsHorizontalScrollIndicator={false}
      contentContainerClassName="items-center gap-1 px-4 py-2"
      testID="explore-trail"
    >
      {steps.map((s, i) => (
        <View key={s.key} className="flex-row items-center gap-1">
          {i > 0 ? <Ionicons name="chevron-forward" size={14} color={String(muted)} /> : null}
          <Chip
            label={s.label}
            onPress={i < steps.length - 1 ? s.onPress : undefined}
            selected={i === steps.length - 1}
            icon={s.kind && i < steps.length - 1 ? <KindIcon kind={s.kind} size={14} /> : undefined}
          />
        </View>
      ))}
    </ScrollView>
  );
}

/** What a card says under its title: where the node sits and how it relates. */
function itemFacts(item: NavItem): string {
  const facts: string[] = [];
  if (item.ref.kind === "block") {
    if (item.kind) facts.push(item.kind);
    if (item.document) facts.push(item.document.split("/").pop() ?? item.document);
  } else if (item.ref.kind === "decision") {
    if (item.locale) facts.push(item.locale);
    if (item.status) facts.push(item.status);
  } else if (item.ref.kind === "concept" && item.status) {
    facts.push(item.status);
  }
  if (item.ref.kind !== "point" && item.point) {
    facts.push(pointName(item.point, t("Project default")));
  }
  // What a weight counts depends on the kind: a term's occurrences, the
  // blocks a collection or a file holds. A place's weight counts blocks or
  // collections depending on the shelf, and a block's (shared
  // terms, matched words) only orders the shelf.
  if (item.weight && item.ref.kind === "concept") {
    facts.push(
      t("{count, plural, one {{count} use} other {{count} uses}}", { count: item.weight }),
    );
  } else if (item.weight && ["collection", "document"].includes(item.ref.kind)) {
    facts.push(
      t("{count, plural, one {{count} block} other {{count} blocks}}", { count: item.weight }),
    );
  }
  return facts.join(" · ");
}

/** A node in a shelf: its kind, what it is called, and where it sits. */
export function ItemCard({
  item,
  onOpen,
  width,
}: {
  item: NavItem;
  onOpen: (ref: RelationSubject) => void;
  width: number;
}) {
  const { large, lines } = useLargeText();
  const title = itemTitle(item, t("Project default"));
  const facts = itemFacts(item);
  // A previous version is listed, never stepped to: its translation, then
  // the source it translated.
  if ((item.ref.kind as ShelfKind) === "version") {
    return (
      <View
        testID="explore-item-version"
        accessible
        style={{ width }}
        className="bg-card border-border min-h-24 gap-1.5 rounded-2xl border p-3.5"
      >
        <View className="flex-row items-center gap-1.5">
          <KindIcon kind="version" />
          <Text className="text-muted-foreground text-xs uppercase">
            {[t("Previous version"), item.locale].filter(Boolean).join(" · ")}
          </Text>
        </View>
        <Text className="text-foreground text-base" numberOfLines={large ? lines + 1 : 3}>
          {item.target || item.text || ""}
        </Text>
        {item.text && item.target ? (
          <Text className="text-muted-foreground text-sm" numberOfLines={large ? lines : 2}>
            {item.text}
          </Text>
        ) : null}
      </View>
    );
  }
  return (
    <Pressable
      testID={`explore-item-${item.ref.kind}`}
      accessibilityRole="button"
      accessibilityLabel={facts ? `${title}, ${facts}` : title}
      onPress={() => onOpen(item.ref)}
      style={{ width }}
      className="bg-card border-border min-h-24 gap-1.5 rounded-2xl border p-3.5 active:opacity-70"
    >
      <View className="flex-row items-center gap-1.5">
        <KindIcon kind={item.ref.kind} />
        <Text className="text-muted-foreground text-xs uppercase">{kindLabel(item.ref.kind)}</Text>
      </View>
      <Text className="text-foreground text-base" numberOfLines={large ? lines + 1 : 3}>
        {title}
      </Text>
      {facts ? (
        <Text className="text-muted-foreground text-sm" numberOfLines={large ? lines : 1}>
          {facts}
        </Text>
      ) : null}
    </Pressable>
  );
}

/** A shelf's title from the subject's side; an unknown relation reads as sent. */
export function shelfTitle(relation: string, subject: NodeKind): string {
  return shelfLabel(relation, subject === "concept");
}

/**
 * One kind of connection: a header with its count, then the nodes, swiped
 * across. When the server holds more than the page shows, reaching the end
 * reads the next page.
 */
export function Shelf({
  shelf,
  title,
  onOpen,
  controls,
  empty,
  more,
  loadingMore = false,
  onEndReached,
  children,
  counted = true,
  testID,
}: {
  shelf: ShelfData;
  title: string;
  onOpen: (ref: RelationSubject) => void;
  controls?: ReactNode;
  empty?: string;
  /** Items read after the first page. */
  more?: NavItem[];
  loadingMore?: boolean;
  onEndReached?: () => void;
  /** Drawn in place of the cards: a loading or failed state, or another layout. */
  children?: ReactNode;
  /** False until the shelf has loaded: an unknown count is not shown as zero. */
  counted?: boolean;
  testID?: string;
}) {
  const width = usePaneWidth();
  const items = [...shelf.items, ...(more ?? [])];
  const count = shelf.floor ? t("{count}+", { count: shelf.total }) : String(shelf.total);
  return (
    <View className="gap-2.5 py-3" testID={testID}>
      <View className="flex-row items-baseline gap-2 px-5">
        <Text accessibilityRole="header" className="text-foreground text-lg font-semibold">
          {title}
        </Text>
        {counted ? (
          <Text className="text-muted-foreground text-base tabular-nums">{count}</Text>
        ) : null}
      </View>
      {controls ? (
        <ScrollView
          horizontal
          showsHorizontalScrollIndicator={false}
          contentContainerClassName="gap-2 px-4"
        >
          {controls}
        </ScrollView>
      ) : null}
      {children ??
        (items.length === 0 ? (
          <Text className="text-muted-foreground px-5 text-base">
            {empty ?? t("Nothing here yet")}
          </Text>
        ) : (
          // The cards run to the edge of the window, past the column of the text.
          <FlatList
            horizontal
            style={{ width }}
            data={items}
            keyExtractor={(it, i) => `${it.ref.kind}:${it.ref.id}:${i}`}
            showsHorizontalScrollIndicator={false}
            contentContainerClassName="gap-3 px-4"
            renderItem={({ item }) => <ItemCard item={item} onOpen={onOpen} width={240} />}
            onEndReachedThreshold={0.6}
            onEndReached={onEndReached}
            ListFooterComponent={
              loadingMore ? (
                <View className="h-24 justify-center">
                  <MoreSpinner />
                </View>
              ) : undefined
            }
          />
        ))}
    </View>
  );
}
