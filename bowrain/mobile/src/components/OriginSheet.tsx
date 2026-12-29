// The origin sheet: the bulk operation that brought a context item in, opened
// from the provenance line on a context card. It says what the operation did,
// who ran it, from which file and host, and when, then lists the other items
// it brought in with the card it was opened from marked. The server names the
// operation and its items; the sheet lays them out.
import type { ContextCard, ContextOrigin, ContextOriginPage } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useInfiniteQuery } from "@tanstack/react-query";
import { memo, useCallback, useState, type ComponentProps } from "react";
import { FlatList, Modal, Pressable, Text, View } from "react-native";
import Animated, { FadeIn, FadeInDown } from "react-native-reanimated";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { contextCardId } from "../lib/contextDeck";
import { isCurrentCard, originSummary } from "../lib/contextOrigin";
import { patternListLabel, personName } from "../lib/labels";
import { Avatar } from "./feed/Avatar";
import { RegexText } from "./RegexText";
import { SafeAreaView } from "./SafeArea";
import { useOnline } from "../lib/online";
import { useReadState } from "../lib/readState";
import { MoreRows, QueryState } from "./List";
import { ButtonSpinner } from "./Spinner";

export interface OriginSheetProps {
  /** The card the sheet was opened from; null closes the sheet. */
  card: ContextCard | null;
  /** Read one page of the items the operation brought in. */
  load: (
    op: string,
    cursor: string | undefined,
    signal?: AbortSignal,
  ) => Promise<ContextOriginPage>;
  onClose: () => void;
}

export function OriginSheet({ card, load, onClose }: OriginSheetProps) {
  const origin = card?.origin;
  return (
    <Modal
      visible={!!origin}
      animationType="slide"
      presentationStyle="pageSheet"
      onRequestClose={onClose}
    >
      {card && origin ? (
        <OriginSheetBody
          key={origin.id}
          card={card}
          origin={origin}
          load={load}
          onClose={onClose}
        />
      ) : null}
    </Modal>
  );
}

type IconName = ComponentProps<typeof Ionicons>["name"];

function originIcon(origin: ContextOrigin): IconName {
  if (origin.kind === "voice_edit" || origin.source === "voice") return "mic-outline";
  if (origin.source === "terms") return "book-outline";
  if (origin.source === "memory") return "library-outline";
  return "document-text-outline";
}

export function OriginSheetBody({
  card,
  origin,
  load,
  onClose,
}: {
  card: ContextCard;
  origin: ContextOrigin;
  load: OriginSheetProps["load"];
  onClose: () => void;
}) {
  const [why, setWhy] = useState(false);
  const [muted, chipInk] = useCSSVariable(["--color-muted-foreground", "--color-chip-foreground"]);

  const items = useInfiniteQuery({
    queryKey: ["context-origin", origin.id],
    queryFn: ({ pageParam, signal }) => load(origin.id, pageParam, signal),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor,
  });
  const online = useOnline();
  const read = useReadState(items);
  const first = items.data?.pages[0];
  const siblings = (items.data?.pages ?? []).flatMap((p) => p.cards);

  const author = origin.author;
  const name = personName(author.name) || t("Unknown author");
  const when = new Date(origin.at);
  const whenText = Number.isNaN(when.getTime())
    ? ""
    : `${when.toLocaleDateString(activeLocale(), { dateStyle: "medium" })} · ${when.toLocaleTimeString(activeLocale(), { timeStyle: "short" })}`;

  const renderItem = useCallback(
    ({ item, index }: { item: ContextCard; index: number }) => (
      <Sibling card={item} current={isCurrentCard(item, card)} index={index} />
    ),
    [card],
  );

  const header = (
    <View className="gap-5 pb-4">
      <View className="flex-row items-start gap-4">
        <View className="from-prism-1 to-prism-3 h-14 w-14 items-center justify-center rounded-2xl bg-linear-to-br">
          <Ionicons name={originIcon(origin)} size={28} color="#ffffff" />
        </View>
        <View className="min-w-0 flex-1 gap-1">
          <Text
            testID="origin-summary"
            accessibilityRole="header"
            className="text-foreground text-2xl leading-tight font-semibold"
          >
            {originSummary(origin)}
          </Text>
          {origin.kind === "voice_edit" && origin.count ? (
            <Text className="text-muted-foreground text-sm">
              {t(
                "{count, plural, one {{count, number} field changed} other {{count, number} fields changed}}",
                { count: origin.count },
              )}
            </Text>
          ) : null}
        </View>
      </View>

      <View className="bg-card border-border gap-3 rounded-2xl border p-4">
        <View className="flex-row items-center gap-3" testID="origin-author">
          <Avatar
            actor={{ id: name, kind: author.agent_authored ? "agent" : author.kind, name }}
            name={name}
            size={36}
          />
          <View className="min-w-0 flex-1">
            <Text className="text-muted-foreground text-xs">Run by</Text>
            <Text className="text-foreground text-base font-semibold" numberOfLines={1}>
              {name}
            </Text>
          </View>
          {author.host ? (
            <View
              testID="origin-host"
              className="bg-chip flex-row items-center gap-1 rounded-full px-3 py-1"
            >
              <Ionicons name="sparkles" size={12} color={String(chipInk)} />
              <Text className="text-chip-foreground text-xs font-semibold">{author.host}</Text>
            </View>
          ) : null}
        </View>
        {origin.path ? (
          <Fact icon="document-outline" label="File">
            <Text testID="origin-path" className="text-foreground font-mono text-sm" selectable>
              {origin.path}
            </Text>
          </Fact>
        ) : null}
        {whenText ? (
          <Fact icon="time-outline" label="When">
            <Text className="text-foreground text-sm">{whenText}</Text>
          </Fact>
        ) : null}
        {origin.note ? <Text className="text-muted-foreground text-sm">{origin.note}</Text> : null}
      </View>

      {first && first.total > 0 ? (
        <View className="gap-2">
          <Text testID="origin-waiting" className="text-foreground text-sm font-semibold">
            {t("{pending, number} of {total, number} wait for review", {
              pending: first.pending,
              total: first.total,
            })}
          </Text>
          <View
            className="bg-muted h-1.5 overflow-hidden rounded-full"
            importantForAccessibility="no"
          >
            <View
              className="from-prism-1 via-prism-3 to-prism-5 h-1.5 rounded-full bg-linear-to-r"
              style={{ width: `${((first.total - first.pending) / first.total) * 100}%` }}
            />
          </View>
        </View>
      ) : null}

      <Pressable
        testID="origin-why"
        accessibilityRole="button"
        accessibilityState={{ expanded: why }}
        onPress={() => setWhy((w) => !w)}
        className="bg-muted gap-2 rounded-2xl px-4 py-3"
      >
        <View className="flex-row items-center gap-2">
          <Ionicons name="help-circle-outline" size={18} color={String(muted)} />
          <Text className="text-foreground flex-1 text-sm font-semibold">
            Why am I seeing this?
          </Text>
          <Ionicons name={why ? "chevron-up" : "chevron-down"} size={16} color={String(muted)} />
        </View>
        {why ? (
          <Animated.View entering={FadeIn.duration(180)} className="gap-2">
            <Text testID="origin-why-body" className="text-muted-foreground text-sm">
              An import puts a whole file in force at once. Each item of the import has its own
              card, so you can keep one and retire another.
            </Text>
            {author.host ? (
              <Text className="text-muted-foreground text-sm">
                {t(
                  "It ran in {host}, an agent host, so a person reviews each item before it counts as reviewed.",
                  { host: author.host },
                )}
              </Text>
            ) : null}
          </Animated.View>
        ) : null}
      </Pressable>

      <Text className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
        What it brought in
      </Text>
    </View>
  );

  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      <View className="items-center pt-2">
        <View className="bg-border h-1 w-10 rounded-full" importantForAccessibility="no" />
      </View>
      <View className="flex-row justify-end px-4 pt-1">
        <Pressable
          testID="origin-close"
          accessibilityRole="button"
          onPress={onClose}
          hitSlop={12}
          className="px-2 py-1"
        >
          <Text className="text-primary text-base font-semibold">Close</Text>
        </Pressable>
      </View>
      <FlatList
        data={siblings}
        keyExtractor={contextCardId}
        renderItem={renderItem}
        ListHeaderComponent={header}
        contentContainerClassName="gap-2 px-5 pb-8"
        ListEmptyComponent={
          read !== "ready" ? (
            <QueryState query={items} shape="text-cards" size="inline" />
          ) : (
            <Text className="text-muted-foreground text-sm">
              Nothing it brought in is a card in this project.
            </Text>
          )
        }
        ListFooterComponent={
          items.hasNextPage && !online ? (
            <MoreRows query={items} />
          ) : items.hasNextPage ? (
            <Pressable
              testID="origin-more"
              accessibilityRole="button"
              accessibilityLabel={items.isFetchingNextPage ? t("Show more") : undefined}
              accessibilityState={{ busy: items.isFetchingNextPage }}
              onPress={() => void items.fetchNextPage()}
              className="items-center py-3"
            >
              {items.isFetchingNextPage ? (
                <ButtonSpinner />
              ) : (
                <Text className="text-primary text-sm font-semibold">Show more</Text>
              )}
            </Pressable>
          ) : undefined
        }
      />
    </SafeAreaView>
  );
}

function Fact({
  icon,
  label,
  children,
}: {
  icon: IconName;
  label: string;
  children: React.ReactNode;
}) {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <View className="flex-row items-start gap-3">
      <View className="h-9 w-9 items-center justify-center">
        <Ionicons name={icon} size={18} color={String(muted)} />
      </View>
      <View className="min-w-0 flex-1">
        <Text className="text-muted-foreground text-xs">{label}</Text>
        {children}
      </View>
    </View>
  );
}

function TermChip({ text, locale }: { text: string; locale: string }) {
  return (
    <View className="bg-muted flex-row items-center gap-1 rounded-full px-2.5 py-1">
      <Text className="text-muted-foreground font-mono text-[10px] uppercase">{locale}</Text>
      <Text className="text-foreground text-xs">{text}</Text>
    </View>
  );
}

/** One item the operation brought in. A concept expands to its definition and its other languages. */
const Sibling = memo(function Sibling({
  card,
  current,
  index,
}: {
  card: ContextCard;
  current: boolean;
  index: number;
}) {
  const [open, setOpen] = useState(false);
  const approve = useCSSVariable("--color-approve");
  const muted = useCSSVariable("--color-muted-foreground");
  const terms = card.terms ?? [];
  const expandable = terms.length > 1 || !!card.text || !!card.pattern;

  return (
    <Animated.View entering={FadeInDown.delay(Math.min(index, 8) * 35).duration(220)}>
      <Pressable
        testID={current ? "origin-item-current" : "origin-item"}
        accessibilityRole={expandable ? "button" : undefined}
        accessibilityState={expandable ? { expanded: open } : undefined}
        disabled={!expandable}
        onPress={() => setOpen((o) => !o)}
        className={`gap-2 rounded-2xl border px-4 py-3 ${current ? "border-primary bg-card" : "border-border bg-card"}`}
      >
        <View className="flex-row items-center gap-2">
          <View className="min-w-0 flex-1">
            {terms.length > 0 ? (
              <Text className="text-foreground text-base font-semibold" numberOfLines={1}>
                {terms[0].text}
              </Text>
            ) : card.pattern ? (
              <View className="gap-0.5">
                <Text className="text-muted-foreground text-xs">
                  {patternListLabel(card.pattern.list)}
                </Text>
                {card.pattern.description?.trim() || card.pattern.words?.length ? (
                  <Text
                    className="text-foreground text-sm font-medium"
                    numberOfLines={open ? undefined : 2}
                  >
                    {card.pattern.description?.trim() || card.pattern.words?.join(", ")}
                  </Text>
                ) : (
                  <Text className="text-foreground font-mono text-sm" numberOfLines={1}>
                    {card.pattern.regex}
                  </Text>
                )}
              </View>
            ) : (
              <Text className="text-foreground text-sm" numberOfLines={2}>
                {card.text ?? (card.term?.term || card.term?.replacement)}
              </Text>
            )}
          </View>
          {current ? (
            <View className="bg-primary rounded-full px-2 py-0.5">
              <Text className="text-primary-foreground text-[10px] font-semibold uppercase">
                This card
              </Text>
            </View>
          ) : null}
          {card.reviewed ? (
            <Ionicons
              name="checkmark-circle"
              size={18}
              color={String(approve)}
              accessibilityLabel="Reviewed"
            />
          ) : null}
          {expandable ? (
            <Ionicons name={open ? "chevron-up" : "chevron-down"} size={14} color={String(muted)} />
          ) : null}
        </View>
        {open && card.pattern ? <RegexText source={card.pattern.regex} /> : null}
        {terms.length > 1 && !open ? (
          <View className="flex-row flex-wrap gap-1.5">
            {terms.slice(1, 4).map((term, i) => (
              <TermChip
                key={`${term.locale}:${term.text}:${i}`}
                text={term.text}
                locale={term.locale}
              />
            ))}
          </View>
        ) : null}
        {open && terms.length > 0 ? (
          <Animated.View
            entering={FadeIn.duration(160)}
            className="gap-2"
            testID="origin-item-detail"
          >
            {card.text ? (
              <View className="gap-0.5">
                <Text className="text-muted-foreground text-xs">Definition</Text>
                <Text className="text-foreground text-sm">{card.text}</Text>
              </View>
            ) : null}
            {terms.length > 1 ? (
              <View className="gap-1">
                <Text className="text-muted-foreground text-xs">In other languages</Text>
                <View className="flex-row flex-wrap gap-1.5">
                  {terms.slice(1).map((term, i) => (
                    <TermChip
                      key={`${term.locale}:${term.text}:${i}`}
                      text={term.text}
                      locale={term.locale}
                    />
                  ))}
                </View>
              </View>
            ) : null}
          </Animated.View>
        ) : null}
      </Pressable>
    </Animated.View>
  );
});
